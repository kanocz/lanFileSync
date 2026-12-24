package client

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/netcond"
	"github.com/kanocz/lanFileSync/internal/server"
)

var (
	home = netcond.Snapshot{SSID: "Home"}
	cafe = netcond.Snapshot{SSID: "Cafe"}
)

// fastTimings shrinks the pauses of Run for the duration of a test.
func fastTimings(t *testing.T) {
	q, r, n := quietPeriod, retryMin, netSettle
	quietPeriod, retryMin, netSettle = 50*time.Millisecond, 200*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { quietPeriod, retryMin, netSettle = q, r, n })
}

// runner is a client running Run with a scripted network and watcher.
type runner struct {
	p    *peer
	snap atomic.Pointer[netcond.Snapshot]
	net  chan struct{} // network change signals
	fs   chan struct{} // file watcher signals
}

// startRun runs p against addr, allowed only on the Wi-Fi network "Home".
func startRun(t *testing.T, p *peer, addr string, snap netcond.Snapshot) *runner {
	t.Helper()
	return startRunWith(t, p, addr, snap, func() {})
}

// startRunWith is startRun with a chance to change the pauses before Run
// starts reading them.
func startRunWith(t *testing.T, p *peer, addr string, snap netcond.Snapshot, tune func()) *runner {
	t.Helper()
	fastTimings(t)
	tune()
	p.c.cfg.Servers = []config.Rule{{Wifi: "Home", Addr: addr}}
	r := &runner{p: p, net: make(chan struct{}, 1), fs: make(chan struct{}, 1)}
	r.snap.Store(&snap)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.c.Run(ctx, RunDeps{
			Probe:     func() netcond.Snapshot { return *r.snap.Load() },
			NetEvents: r.net,
			Watch: func(context.Context, string) (<-chan struct{}, error) {
				return r.fs, nil
			},
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("Run did not stop when its context ended")
		}
	})
	return r
}

func (r *runner) network(s netcond.Snapshot) {
	r.snap.Store(&s)
	r.net <- struct{}{}
}

// eventually polls cond for up to 3 seconds.
func eventually(cond func() bool) bool {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return cond()
}

func has(root, rel, body string) func() bool {
	return func() bool { return content(root, rel) == body }
}

func TestNoNetworkNoConnections(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	startRun(t, a, w.addr, cafe)
	time.Sleep(300 * time.Millisecond)
	if n := w.conns.Load(); n != 0 {
		t.Fatalf("%d connections opened on a network no rule allows", n)
	}
}

func TestNetworkAppears(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	r := startRun(t, a, w.addr, cafe)
	time.Sleep(100 * time.Millisecond)
	r.network(home)
	if !eventually(has(w.root, "a.txt", "hello")) {
		t.Fatal("no sync after the allowed network appeared")
	}
}

func TestLocalEvent(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	r := startRun(t, a, w.addr, home)
	if !eventually(has(w.root, "a.txt", "hello")) {
		t.Fatal("no initial sync")
	}
	// After its own upload the client makes one more pass, then goes idle.
	time.Sleep(300 * time.Millisecond)
	w.clearRequests()
	write(t, a.root, "b.txt", "later")
	time.Sleep(300 * time.Millisecond)
	if r := w.requests("GET /v1/index"); len(r) != 0 {
		t.Fatalf("an idle client kept running passes: %v", r)
	}
	if content(w.root, "b.txt") != "<absent>" {
		t.Fatal("file synced without a watcher signal; the test proves nothing")
	}
	r.fs <- struct{}{}
	if !eventually(has(w.root, "b.txt", "later")) {
		t.Fatal("no upload after a watcher signal")
	}
}

func TestRemoteChange(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	startRun(t, a, w.addr, home)
	if !eventually(has(w.root, "a.txt", "hello")) {
		t.Fatal("no initial sync")
	}
	time.Sleep(200 * time.Millisecond) // let the client settle into its long-poll
	write(t, w.root, "remote.txt", "from the server")
	w.srv.Rescan("docs")
	if !eventually(has(a.root, "remote.txt", "from the server")) {
		t.Fatal("a change on the server did not reach the client")
	}
}

func TestNetworkGone(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	r := startRun(t, a, w.addr, home)
	if !eventually(has(w.root, "a.txt", "hello")) {
		t.Fatal("no initial sync")
	}
	r.network(cafe)
	time.Sleep(200 * time.Millisecond)
	before := w.conns.Load()
	w.clearRequests()

	write(t, a.root, "b.txt", "written away from home")
	r.fs <- struct{}{}
	time.Sleep(500 * time.Millisecond)
	if n := w.conns.Load() - before; n != 0 {
		t.Errorf("%d new connections after leaving the allowed network", n)
	}
	if reqs := w.requests(""); len(reqs) != 0 {
		t.Errorf("requests after leaving the allowed network: %v", reqs)
	}

	// Back home, the file written meanwhile goes out.
	r.network(home)
	if !eventually(has(w.root, "b.txt", "written away from home")) {
		t.Fatal("no sync after returning to the allowed network")
	}
}

func TestBackoff(t *testing.T) {
	// Something answers on the port but is not a lansync server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var attempts atomic.Int64
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			attempts.Add(1)
			c.Close()
		}
	}()

	w := newWorld(t, true)
	a := w.peer("A")
	startRun(t, a, ln.Addr().String(), home)
	time.Sleep(500 * time.Millisecond)
	if n := attempts.Load(); n < 1 || n > 3 {
		t.Fatalf("%d connection attempts in 500ms with a 200ms first retry pause, want 1 to 3", n)
	}
}

func TestServerRestart(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	startRun(t, a, w.addr, home)
	if !eventually(has(w.root, "a.txt", "hello")) {
		t.Fatal("no initial sync")
	}
	time.Sleep(200 * time.Millisecond)

	// A new server process over the same folder: connections drop and
	// seq starts over.
	cfg := &config.Config{Key: b64(testKey), Folders: []config.Folder{{Name: "docs", Path: w.root}}}
	srv2, err := server.New(cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.handler = srv2.Handler()
	w.mu.Unlock()
	w.ts.CloseClientConnections()

	write(t, w.root, "after.txt", "after the restart")
	srv2.Rescan("docs")
	if !eventually(has(a.root, "after.txt", "after the restart")) {
		t.Fatal("client did not pick up changes after a server restart")
	}
}

func TestRunStopsWithMissingFolder(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	os.RemoveAll(a.root)
	startRun(t, a, w.addr, home)
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(a.root, ".lansync")); err == nil {
		t.Fatal("Run created state inside a folder that does not exist")
	}
}

// Leaving the allowed network must stop traffic at once, not after the
// pause that lets the new network settle.
func TestNetworkGoneWithinSettle(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	r := startRun(t, a, w.addr, home)
	netSettle = time.Second // restored by startRun's cleanup
	if !eventually(has(w.root, "a.txt", "hello")) {
		t.Fatal("no initial sync")
	}
	time.Sleep(200 * time.Millisecond)
	w.clearRequests()

	r.network(cafe)
	time.Sleep(50 * time.Millisecond)
	write(t, a.root, "b.txt", "written away from home")
	r.fs <- struct{}{}
	time.Sleep(500 * time.Millisecond)
	if reqs := w.requests(""); len(reqs) != 0 {
		t.Fatalf("requests sent after leaving the allowed network: %v", reqs)
	}
}

// kinds returns what the client reported, as "kind:detail" strings.
func (p *peer) kinds() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, e := range p.events {
		switch e.Kind {
		case "network":
			out = append(out, "network:"+e.Server)
		default:
			out = append(out, e.Kind+":"+e.Folder)
		}
	}
	return out
}

func TestRunReportsState(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	r := startRun(t, a, w.addr, home)
	want := []string{"network:" + w.addr, "syncing:docs", "synced:docs"}
	if !eventually(func() bool { return len(a.kinds()) >= len(want) }) {
		t.Fatalf("events = %v, want %v", a.kinds(), want)
	}
	if got := a.kinds()[:len(want)]; !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	if ev := a.eventsOf("synced"); len(ev[0].Conflicts) != 0 {
		t.Errorf("conflicts in an empty folder: %v", ev[0].Conflicts)
	}

	r.network(netcond.Snapshot{})
	if !eventually(func() bool { k := a.kinds(); return k[len(k)-1] == "network:" }) {
		t.Fatalf("no network event after the network went away: %v", a.kinds())
	}
}

func TestSyncNow(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	startRun(t, a, w.addr, home)
	if !eventually(func() bool { return len(a.eventsOf("synced")) > 0 }) {
		t.Fatal("no initial sync")
	}
	time.Sleep(300 * time.Millisecond)
	w.clearRequests()
	a.c.SyncNow()
	if !eventually(func() bool { return len(w.requests("GET /v1/index")) > 0 }) {
		t.Fatal("no pass after SyncNow")
	}
}

// "Sync Now" must not wait out the pause that follows a failed pass.
func TestSyncNowDuringBackoff(t *testing.T) {
	w := newWorld(t, false) // no marker: every pass fails
	a := w.peer("A")
	startRunWith(t, a, w.addr, home, func() { retryMin = time.Hour })
	if !eventually(func() bool { return len(a.eventsOf("error")) > 0 }) {
		t.Fatal("the first pass did not fail")
	}
	time.Sleep(300 * time.Millisecond)
	if r := w.requests("GET /v1/index"); len(r) != 1 {
		t.Fatalf("%d passes while pausing for an hour, want 1", len(r))
	}
	a.c.SyncNow()
	if !eventually(func() bool { return len(w.requests("GET /v1/index")) == 2 }) {
		t.Fatalf("no retry after SyncNow: %v", w.requests("GET /v1/index"))
	}
}

func TestSyncNowWithoutNetwork(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	startRun(t, a, w.addr, cafe)
	time.Sleep(100 * time.Millisecond)
	a.c.SyncNow()
	time.Sleep(200 * time.Millisecond)
	if n := w.conns.Load(); n != 0 {
		t.Fatalf("%d connections after SyncNow on a network no rule allows", n)
	}
}

// In -ui mode the kernel's routing event and the shell's Wi-Fi name are
// two signals. When the routing event comes first, the name that arrives
// during the settle pause must still stop the traffic at once.
func TestNameChangeDuringSettle(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	r := startRunWith(t, a, w.addr, home, func() { netSettle = time.Second })
	if !eventually(func() bool { return len(a.eventsOf("synced")) > 0 }) {
		t.Fatal("no initial sync")
	}
	time.Sleep(300 * time.Millisecond)

	r.net <- struct{}{} // something changed, but the name still says Home
	time.Sleep(50 * time.Millisecond)
	r.network(cafe) // now the name arrives
	time.Sleep(50 * time.Millisecond)
	w.clearRequests()
	write(t, a.root, "b.txt", "saved after leaving")
	r.fs <- struct{}{}
	time.Sleep(300 * time.Millisecond) // still inside the settle pause
	if got := w.requests(""); len(got) != 0 {
		t.Fatalf("requests after the network stopped matching: %v", got)
	}
}

// The tray ends Run to load another config and goes on living, so Run
// must not leave a connection behind.
func TestRunClosesConnections(t *testing.T) {
	w := newWorld(t, true)
	p := w.peer("laptop")
	p.c.cfg.Folders[0].Name = "unknown" // refused: the connection is idle until the retry
	t.Run("run", func(t *testing.T) {
		startRun(t, p, w.addr, home)
		if !eventually(func() bool { return len(p.eventsOf("error")) > 0 }) {
			t.Fatal("no error for a folder the server does not have")
		}
	})
	if !eventually(func() bool { return w.open.Load() == 0 }) {
		t.Errorf("%d connections open after Run ended", w.open.Load())
	}
}
