package client

import (
	"context"
	"reflect"
	"sync"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/netcond"
	"github.com/kanocz/lanFileSync/internal/watch"
)

// WatchFunc signals on the returned channel whenever something changes
// under root.
type WatchFunc func(ctx context.Context, root string) (<-chan struct{}, error)

// RunDeps is what Run needs from the platform.
type RunDeps struct {
	Probe     func() netcond.Snapshot
	NetEvents <-chan struct{} // signals that the network may have changed
	Watch     WatchFunc
}

// Pauses of Run. Variables so that tests can shorten them.
var (
	quietPeriod  = 500 * time.Millisecond // silence required after a file event
	retryMin     = 5 * time.Second        // first pause after a failed pass
	retryMax     = 60 * time.Second       // the pause doubles up to this
	safetyRescan = 10 * time.Minute       // full pass in case an event was lost
	netSettle    = time.Second            // let a network change finish before probing
)

// Run keeps every folder in sync until ctx ends.
//
// While no network rule matches, Run opens no connection and only waits
// for the network to change.
func (c *Client) Run(ctx context.Context, d RunDeps) error {
	defer c.hc.CloseIdleConnections()
	// Watchers outlive network changes: a file saved while offline leaves
	// a pending signal, and the first pass after reconnecting scans anyway.
	local := map[string]<-chan struct{}{}
	for _, f := range c.cfg.Folders {
		ch, err := d.Watch(ctx, f.Path)
		if err != nil {
			// A nil channel never fires; the folder still gets the safety rescan.
			c.log.Warn("folder not watched", "folder", f.Name, "err", err)
			continue
		}
		local[f.Name] = watch.Debounce(ctx, ch, quietPeriod)
	}

	for {
		snap := d.Probe()
		addr := netcond.Pick(c.cfg.Servers, snap)

		c.notify(Event{Kind: "network", Server: addr})

		connCtx, drop := context.WithCancel(ctx)
		var wg sync.WaitGroup
		if addr == "" {
			c.log.Info("no matching network; not contacting any server")
		} else {
			c.log.Info("network matched", "server", addr)
			for _, f := range c.cfg.Folders {
				wg.Go(func() { c.keepSynced(connCtx, addr, f, local[f.Name]) })
			}
		}

		// Stay here until the network really changes. The routing socket
		// also reports changes that leave the picture as it was.
		for changed := false; !changed; {
			select {
			case <-ctx.Done():
				drop()
				wg.Wait()
				return ctx.Err()
			case <-d.NetEvents:
				// First stop talking, then let the network settle. A
				// tunnel that just went down leaves its address routed
				// through whatever network is underneath.
				leave := func() {
					if addr != "" && !changed && netcond.Pick(c.cfg.Servers, d.Probe()) != addr {
						drop()
						c.hc.CloseIdleConnections()
						changed = true
					}
				}
				leave()
				// Keep listening while it settles: the Wi-Fi name may
				// arrive after the event that announced the change.
				settle := time.NewTimer(netSettle)
				for settling := true; settling; {
					select {
					case <-ctx.Done():
						settling = false
					case <-settle.C:
						settling = false
					case <-d.NetEvents:
						leave()
					}
				}
				settle.Stop()
				changed = changed || !reflect.DeepEqual(d.Probe(), snap)
			}
		}
		drop()
		wg.Wait()
		c.hc.CloseIdleConnections()
	}
}

// SyncNow makes every folder that is waiting run a pass at once. It
// does nothing while no network rule matches: no folder is waiting then.
func (c *Client) SyncNow() {
	c.kickMu.Lock()
	close(c.kick)
	c.kick = make(chan struct{})
	c.kickMu.Unlock()
}

func (c *Client) kicked() <-chan struct{} {
	c.kickMu.Lock()
	defer c.kickMu.Unlock()
	return c.kick
}

// keepSynced syncs one folder against addr until ctx ends: once now,
// then after every local change, every change on the server, every
// SyncNow, and every safetyRescan.
func (c *Client) keepSynced(ctx context.Context, addr string, f config.Folder, local <-chan struct{}) {
	retry := retryMin
	for ctx.Err() == nil {
		kick := c.kicked() // taken before the pass, so a request made during it is not lost
		c.notify(Event{Kind: "syncing", Folder: f.Name})
		seq, conflicts, err := c.syncFolder(ctx, addr, f)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log.Warn("sync failed, will retry", "folder", f.Name, "in", retry, "err", err)
			c.notify(Event{Kind: "error", Folder: f.Name, Err: err})
			pause := time.NewTimer(retry)
			select {
			case <-ctx.Done():
			case <-kick:
			case <-pause.C:
			}
			pause.Stop()
			retry = min(retry*2, retryMax)
			continue
		}
		retry = retryMin
		c.notify(Event{Kind: "synced", Folder: f.Name, Conflicts: conflicts})

		waitCtx, stopWait := context.WithCancel(ctx)
		remote := make(chan struct{})
		go func() {
			defer close(remote)
			for {
				got, err := c.Wait(waitCtx, addr, f.Name, seq)
				if err != nil || got != seq {
					return // a change, or a broken connection: either way, sync again
				}
				// The server's hold time ran out with nothing new; ask again.
			}
		}()
		rescan := time.NewTimer(safetyRescan)
		select {
		case <-ctx.Done():
		case <-local:
		case <-remote:
		case <-kick:
		case <-rescan.C:
		}
		rescan.Stop()
		stopWait()
		<-remote
	}
}
