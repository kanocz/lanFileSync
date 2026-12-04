// Package mobile is the lansync client as the Android app calls it. It
// is bound with gomobile, which is why it is not under internal/.
//
// Go on Android cannot list network interfaces, so the app describes
// the network and this package only applies the rules to it:
//
//	{"ssid":"HomeNet","ifaces":[{"name":"tun0","tunnel":true,"addrs":["10.8.0.5"]}]}
package mobile

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/netip"
	"os"
	"strings"
	"sync"

	"github.com/kanocz/lanFileSync/internal/client"
	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/netcond"
)

// Listener receives one event per call: a line of the protocol in
// cmd/lansync/testdata/ui-events.jsonl, without the newline. Calls come
// from Go threads.
type Listener interface {
	OnEvent(line string)
}

var (
	pass sync.Mutex // held for the length of a pass

	mu     sync.Mutex
	cancel context.CancelFunc // of the running pass, nil when there is none
)

// Check reports what is wrong with a client config, in words fit to
// show under the form.
func Check(configJSON string) error {
	_, err := parse(configJSON)
	return err
}

// Pick returns the server address the rules select for this network,
// or "" when none matches.
func Pick(configJSON, networkJSON string) (string, error) {
	cfg, err := parse(configJSON)
	if err != nil {
		return "", err
	}
	snap, err := snapshot(networkJSON)
	if err != nil {
		return "", err
	}
	return netcond.Pick(cfg.Servers, snap), nil
}

// Sync runs one pass over every folder and blocks until it ends. When
// no rule matches the network it contacts nothing and reads no folder.
// It returns false without doing anything when another pass is running.
// The error is the first folder that failed, or what Cancel left.
func Sync(configJSON, networkJSON string, l Listener) (bool, error) {
	cfg, err := parse(configJSON)
	if err != nil {
		return false, err
	}
	snap, err := snapshot(networkJSON)
	if err != nil {
		return false, err
	}
	if !pass.TryLock() {
		return false, nil
	}
	defer pass.Unlock()

	// Cancel must work from the first event on: the app checks the
	// network again when it hears which server the core picked.
	ctx, stop := context.WithCancel(context.Background())
	mu.Lock()
	cancel = stop
	mu.Unlock()
	defer func() {
		mu.Lock()
		cancel = nil
		mu.Unlock()
		stop()
	}()

	emit := func(e client.Event) {
		l.OnEvent(strings.TrimSuffix(string(e.Wire().Line()), "\n"))
	}
	addr := netcond.Pick(cfg.Servers, snap)
	emit(client.Event{Kind: "network", Server: addr})
	if addr == "" {
		return true, nil
	}
	// gomobile sends stderr to logcat under the tag GoLog.
	c, err := client.New(cfg, slog.New(slog.NewTextHandler(os.Stderr, nil)), emit)
	if err != nil {
		return true, err
	}
	return true, c.SyncAll(ctx, addr)
}

// Cancel stops the running pass, if there is one. Nothing is lost: a
// file is in place only after its rename.
func Cancel() {
	mu.Lock()
	defer mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func parse(configJSON string) (*config.Config, error) {
	cfg, err := config.Parse([]byte(configJSON))
	if err != nil {
		return nil, err
	}
	return cfg, cfg.ValidateClient()
}

func snapshot(networkJSON string) (netcond.Snapshot, error) {
	var n struct {
		SSID   string `json:"ssid"`
		Ifaces []struct {
			Name   string   `json:"name"`
			Tunnel bool     `json:"tunnel"`
			Addrs  []string `json:"addrs"`
		} `json:"ifaces"`
	}
	if err := json.Unmarshal([]byte(networkJSON), &n); err != nil {
		return netcond.Snapshot{}, err
	}
	s := netcond.Snapshot{SSID: n.SSID}
	for _, i := range n.Ifaces {
		iface := netcond.Iface{Name: i.Name, PointToPoint: i.Tunnel}
		for _, a := range i.Addrs {
			// An address this Go version cannot parse matches no rule.
			if ip, err := netip.ParseAddr(a); err == nil {
				iface.Addrs = append(iface.Addrs, ip)
			}
		}
		s.Ifaces = append(s.Ifaces, iface)
	}
	return s, nil
}
