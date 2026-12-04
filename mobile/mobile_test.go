package mobile

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/server"
	"github.com/kanocz/lanFileSync/internal/tlskey"
)

var testKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))

// srv is a lansync server for the folder "docs" behind a TLS listener.
type srv struct {
	root    string
	addr    string
	conns   atomic.Int64  // TCP connections accepted
	entered chan struct{} // receives once per request while hold is set
	hold    atomic.Pointer[chan struct{}]
}

func startServer(t *testing.T) *srv {
	t.Helper()
	s := &srv{root: t.TempDir(), entered: make(chan struct{}, 16)}
	cfg := &config.Config{
		Device:  "srv",
		Key:     testKey,
		Listen:  []string{"127.0.0.1:1"},
		Folders: []config.Folder{{Name: "docs", Path: s.root}},
	}
	if err := os.WriteFile(filepath.Join(s.root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := server.Init(cfg); err != nil {
		t.Fatal(err)
	}
	sv, err := server.New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	key, _ := cfg.KeyBytes()
	tc, err := tlskey.ServerConfig(key)
	if err != nil {
		t.Fatal(err)
	}
	h := sv.Handler()
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hold := s.hold.Load(); hold != nil {
			s.entered <- struct{}{}
			select {
			case <-*hold:
			case <-r.Context().Done():
				return
			}
		}
		h.ServeHTTP(w, r)
	}))
	ts.TLS = tc
	ts.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelError)
	ts.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			s.conns.Add(1)
		}
	}
	ts.StartTLS()
	t.Cleanup(ts.Close)
	s.addr = ts.Listener.Addr().String()
	return s
}

// block makes every request wait until the returned function is called.
func (s *srv) block(t *testing.T) (release func()) {
	ch := make(chan struct{})
	s.hold.Store(&ch)
	var once sync.Once
	release = func() { once.Do(func() { s.hold.Store(nil); close(ch) }) }
	t.Cleanup(release)
	return release
}

func cfgJSON(t *testing.T, rules []config.Rule, folders ...config.Folder) string {
	t.Helper()
	b, err := json.Marshal(config.Config{Device: "phone", Key: testKey, Servers: rules, Folders: folders})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type rec struct {
	mu    sync.Mutex
	lines []string
}

func (r *rec) OnEvent(line string) {
	r.mu.Lock()
	r.lines = append(r.lines, line)
	r.mu.Unlock()
}

func (r *rec) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.lines)
}

const noNet = `{}`

func TestCheck(t *testing.T) {
	good := cfgJSON(t, []config.Rule{{Addr: "192.168.1.10:7443"}}, config.Folder{Name: "docs", Path: "/sdcard/docs"})
	if err := Check(good); err != nil {
		t.Errorf("good config rejected: %v", err)
	}
	badKey := strings.Replace(good, testKey, "abc", 1)
	if err := Check(badKey); err == nil || !strings.Contains(err.Error(), "key") {
		t.Errorf("short key: err = %v, want one that names the key", err)
	}
	if err := Check(`{"device":"phone","bogus":1}`); err == nil {
		t.Error("unknown field accepted")
	}
	if err := Check("not json"); err == nil {
		t.Error("garbage accepted")
	}
	// What the form sends for a wifi rule whose name was left empty.
	half := strings.Replace(good, `{"addr":`, `{"wifi":"","addr":`, 1)
	if err := Check(half); err == nil || !strings.Contains(err.Error(), "wifi") {
		t.Errorf("empty wifi name: err = %v, want one that names wifi", err)
	}
}

// cancelOnNetwork cancels the pass as soon as the core has named its server.
type cancelOnNetwork struct{ rec }

func (c *cancelOnNetwork) OnEvent(line string) {
	c.rec.OnEvent(line)
	if strings.Contains(line, `"event":"network"`) {
		Cancel()
	}
}

// The app checks the network once more when the core announces its
// server; a cancel from there must stop the pass before it connects.
func TestCancelFromTheNetworkEvent(t *testing.T) {
	s := startServer(t)
	cfg := cfgJSON(t, []config.Rule{{Addr: s.addr}}, config.Folder{Name: "docs", Path: t.TempDir()})
	var l cancelOnNetwork
	ran, err := Sync(cfg, noNet, &l)
	if !ran || !errors.Is(err, context.Canceled) {
		t.Fatalf("Sync = %v, %v; want true, context.Canceled", ran, err)
	}
	if n := s.conns.Load(); n != 0 {
		t.Fatalf("%d connections after a cancel on the network event", n)
	}
	if got := l.got(); len(got) != 1 {
		t.Fatalf("events after the cancel: %q", got)
	}
}

func TestPick(t *testing.T) {
	folder := config.Folder{Name: "docs", Path: "/sdcard/docs"}
	wifi := cfgJSON(t, []config.Rule{{Wifi: "Home", Addr: "192.168.1.10:7443"}}, folder)
	vpn := cfgJSON(t, []config.Rule{{VPN: "10.8.0.0/24", Addr: "10.8.0.1:7443"}}, folder)
	for _, tc := range []struct {
		name, cfg, network, want string
	}{
		{"wifi name matches", wifi, `{"ssid":"Home"}`, "192.168.1.10:7443"},
		{"other wifi", wifi, `{"ssid":"Cafe"}`, ""},
		{"no wifi", wifi, `{}`, ""},
		{"vpn subnet on wifi", vpn, `{"ifaces":[{"name":"wlan0","tunnel":false,"addrs":["10.8.0.5"]}]}`, ""},
		{"vpn subnet on a tunnel", vpn, `{"ifaces":[{"name":"tun0","tunnel":true,"addrs":["10.8.0.5"]}]}`, "10.8.0.1:7443"},
		{"zoned and unparsable addresses", vpn, `{"ifaces":[{"name":"tun0","tunnel":true,"addrs":["fe80::1%tun0","junk","10.8.0.5"]}]}`, "10.8.0.1:7443"},
	} {
		got, err := Pick(tc.cfg, tc.network)
		if err != nil || got != tc.want {
			t.Errorf("%s: Pick = %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
	if _, err := Pick(wifi, "not json"); err == nil {
		t.Error("garbage network accepted")
	}
	if _, err := Pick("{}", "{}"); err == nil {
		t.Error("empty config accepted")
	}
}

func TestSyncRoundTrip(t *testing.T) {
	s := startServer(t)
	dir := t.TempDir()
	var r rec
	ran, err := Sync(cfgJSON(t, []config.Rule{{Addr: s.addr}}, config.Folder{Name: "docs", Path: dir}), noNet, &r)
	if !ran || err != nil {
		t.Fatalf("Sync = %v, %v", ran, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "hello" {
		t.Fatalf("a.txt = %q, want hello", b)
	}
	want := []string{
		`{"event":"network","server":"` + s.addr + `"}`,
		`{"event":"syncing","folder":"docs"}`,
		`{"event":"synced","folder":"docs"}`,
	}
	if got := r.got(); !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

func TestSyncNoMatchingNetwork(t *testing.T) {
	s := startServer(t)
	cfg := cfgJSON(t, []config.Rule{{Wifi: "Home", Addr: s.addr}}, config.Folder{Name: "docs", Path: "/nonexistent/lansync-test"})
	var r rec
	ran, err := Sync(cfg, `{"ssid":"Cafe"}`, &r)
	if !ran || err != nil {
		t.Fatalf("Sync = %v, %v", ran, err)
	}
	if got, want := r.got(), []string{`{"event":"network"}`}; !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
	if n := s.conns.Load(); n != 0 {
		t.Fatalf("%d connections without a matching network", n)
	}
}

// held starts a pass that stays inside the server until release.
func held(t *testing.T, s *srv, r *rec) (done chan error, release func()) {
	t.Helper()
	release = s.block(t)
	cfg := cfgJSON(t, []config.Rule{{Addr: s.addr}}, config.Folder{Name: "docs", Path: t.TempDir()})
	done = make(chan error, 1)
	go func() {
		_, err := Sync(cfg, noNet, r)
		done <- err
	}()
	select {
	case <-s.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the pass never reached the server")
	}
	return done, release
}

func TestSyncBusy(t *testing.T) {
	s := startServer(t)
	done, release := held(t, s, &rec{})

	var second rec
	start := time.Now()
	ran, err := Sync(cfgJSON(t, []config.Rule{{Addr: s.addr}}, config.Folder{Name: "docs", Path: t.TempDir()}), noNet, &second)
	if ran || err != nil {
		t.Fatalf("second Sync = %v, %v; want false, nil", ran, err)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("second Sync took %v", d)
	}
	if got := second.got(); len(got) != 0 {
		t.Fatalf("second Sync sent events: %q", got)
	}
	release()
	if err := <-done; err != nil {
		t.Fatalf("first Sync: %v", err)
	}
}

func TestCancel(t *testing.T) {
	s := startServer(t)
	done, release := held(t, s, &rec{})
	Cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Sync did not return after Cancel")
	}
	release()

	var r rec
	ran, err := Sync(cfgJSON(t, []config.Rule{{Addr: s.addr}}, config.Folder{Name: "docs", Path: t.TempDir()}), noNet, &r)
	if !ran || err != nil {
		t.Fatalf("Sync after Cancel = %v, %v", ran, err)
	}
	Cancel() // with no pass running it does nothing
}

func TestSyncReportsFolderError(t *testing.T) {
	s := startServer(t)
	cfg := cfgJSON(t, []config.Rule{{Addr: s.addr}},
		config.Folder{Name: "gone", Path: t.TempDir()},
		config.Folder{Name: "docs", Path: t.TempDir()})
	var r rec
	ran, err := Sync(cfg, noNet, &r)
	if !ran || err == nil {
		t.Fatalf("Sync = %v, %v; want true and an error", ran, err)
	}
	got := r.got()
	if !slices.Contains(got, `{"event":"synced","folder":"docs"}`) {
		t.Fatalf("docs was not synced after gone failed: %q", got)
	}
	if !slices.ContainsFunc(got, func(l string) bool { return strings.HasPrefix(l, `{"event":"error","folder":"gone"`) }) {
		t.Fatalf("no error event for gone: %q", got)
	}
}

func TestSyncBadConfig(t *testing.T) {
	s := startServer(t)
	var r rec
	ran, err := Sync(`{"device":"phone"}`, noNet, &r)
	if ran || err == nil {
		t.Fatalf("Sync = %v, %v; want false and an error", ran, err)
	}
	if got := r.got(); len(got) != 0 {
		t.Fatalf("events for a bad config: %q", got)
	}
	if n := s.conns.Load(); n != 0 {
		t.Fatalf("%d connections for a bad config", n)
	}
}
