package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/proto"
	"github.com/kanocz/lanFileSync/internal/server"
	"github.com/kanocz/lanFileSync/internal/tlskey"
	"github.com/kanocz/lanFileSync/internal/tree"
)

const oddName = "Документы/отчёт #1 100%.txt"

var (
	testKey  = bytes.Repeat([]byte{7}, 32)
	otherKey = bytes.Repeat([]byte{8}, 32)
	quiet    = slog.New(slog.DiscardHandler)
)

func b64(k []byte) string { return base64.StdEncoding.EncodeToString(k) }

func sum(body string) string {
	h := sha256.Sum256([]byte(body))
	return hex.EncodeToString(h[:])
}

// world is one server behind real TLS, with every request logged.
type world struct {
	t       *testing.T
	root    string // server folder
	srv     *server.Server
	addr    string
	handler http.Handler // what the listener serves; swappable
	ts      *httptest.Server
	conns   atomic.Int64 // TCP connections accepted
	open    atomic.Int64 // of those, the ones still open

	mu     sync.Mutex
	reqs   []string            // "METHOD /path"
	before func(*http.Request) // runs before each request is served
}

// serveTLS starts a TLS listener for the shared key in front of w.
func (w *world) serveTLS() {
	sc, err := tlskey.ServerConfig(testKey)
	if err != nil {
		w.t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.reqs = append(w.reqs, r.Method+" "+r.URL.Path)
		before, h := w.before, w.handler
		w.mu.Unlock()
		if before != nil {
			before(r)
		}
		h.ServeHTTP(rw, r)
	}))
	ts.TLS = sc
	ts.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		switch st {
		case http.StateNew:
			w.conns.Add(1)
			w.open.Add(1)
		case http.StateClosed:
			w.open.Add(-1)
		}
	}
	ts.StartTLS()
	w.t.Cleanup(ts.Close)
	w.ts = ts
	w.addr = ts.Listener.Addr().String()
}

func newWorld(t *testing.T, init bool) *world {
	t.Helper()
	w := &world{t: t, root: t.TempDir()}
	cfg := &config.Config{
		Device:  "srv",
		Key:     b64(testKey),
		Listen:  []string{"127.0.0.1:1"},
		Folders: []config.Folder{{Name: "docs", Path: w.root}},
	}
	if init {
		if err := server.Init(cfg); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := server.New(cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	w.srv, w.handler = srv, srv.Handler()
	w.serveTLS()
	return w
}

// hook runs fn once, before the first request for which match is true.
func (w *world) hook(match func(*http.Request) bool, fn func()) {
	var once sync.Once
	w.mu.Lock()
	w.before = func(r *http.Request) {
		if match(r) {
			once.Do(fn)
		}
	}
	w.mu.Unlock()
}

func (w *world) requests(prefix string) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, r := range w.reqs {
		if strings.HasPrefix(r, prefix) {
			out = append(out, r)
		}
	}
	return out
}

func (w *world) clearRequests() {
	w.mu.Lock()
	w.reqs = nil
	w.mu.Unlock()
}

// peer is one client device with its own copy of the folder.
type peer struct {
	t      *testing.T
	w      *world
	c      *Client
	root   string
	folder config.Folder

	mu     sync.Mutex
	events []Event
}

func (w *world) peerWithKey(device string, key []byte) *peer {
	w.t.Helper()
	p := &peer{t: w.t, w: w, root: w.t.TempDir()}
	p.folder = config.Folder{Name: "docs", Path: p.root}
	cfg := &config.Config{
		Device:  device,
		Key:     b64(key),
		Servers: []config.Rule{{Addr: w.addr}},
		Folders: []config.Folder{p.folder},
	}
	c, err := New(cfg, quiet, func(e Event) {
		p.mu.Lock()
		p.events = append(p.events, e)
		p.mu.Unlock()
	})
	if err != nil {
		w.t.Fatal(err)
	}
	p.c = c
	return p
}

func (w *world) peer(device string) *peer { return w.peerWithKey(device, testKey) }

func (p *peer) trySync() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err := p.c.SyncFolder(ctx, p.w.addr, p.folder)
	return err
}

func (p *peer) sync() {
	p.t.Helper()
	if err := p.trySync(); err != nil {
		p.t.Fatalf("sync: %v", err)
	}
}

func (p *peer) eventsOf(kind string) []Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []Event
	for _, e := range p.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

func write(t *testing.T, root, rel, body string) string {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// content returns the file's content, or "<absent>".
func content(root, rel string) string {
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "<absent>"
	}
	return string(b)
}

func wantContent(t *testing.T, root, rel, want string) {
	t.Helper()
	if got := content(root, rel); got != want {
		t.Errorf("%s = %q, want %q", rel, got, want)
	}
}

// conflicts returns the conflict copies in root as name -> content.
func conflicts(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	idx, err := tree.Scan(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for rel := range idx {
		if strings.Contains(rel, ".conflict-") {
			out[rel] = content(root, rel)
		}
	}
	return out
}

func kept(root, rel string) []string {
	dir := filepath.Join(root, ".lansync", "versions", filepath.FromSlash(rel))
	des, _ := os.ReadDir(dir)
	var out []string
	for _, de := range des {
		b, _ := os.ReadFile(filepath.Join(dir, de.Name()))
		out = append(out, string(b))
	}
	return out
}

func TestUploadDownload(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	p := write(t, a.root, "sub/a.txt", "hello")
	mt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(p, mt, mt)

	a.sync()
	wantContent(t, w.root, "sub/a.txt", "hello")
	b.sync()
	wantContent(t, b.root, "sub/a.txt", "hello")
	fi, err := os.Stat(filepath.Join(b.root, "sub", "a.txt"))
	if err != nil || !fi.ModTime().Equal(mt) {
		t.Errorf("mtime at B = %v, want %v", fi.ModTime(), mt)
	}

	// A second pass on either side has nothing to transfer.
	w.clearRequests()
	a.sync()
	b.sync()
	if r := append(w.requests("PUT"), w.requests("GET /v1/file")...); len(r) != 0 {
		t.Errorf("idle pass transferred files: %v", r)
	}
}

func TestAtomicSave(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "db.kdbx", "v1")
	a.sync()
	b.sync()

	// The way QSaveFile writes: temp file next to the target, then rename.
	tmp := write(t, a.root, "db.kdbx.Ab12Cd", "v2")
	if err := os.Rename(tmp, filepath.Join(a.root, "db.kdbx")); err != nil {
		t.Fatal(err)
	}
	a.sync()
	b.sync()
	wantContent(t, b.root, "db.kdbx", "v2")
	if v := kept(b.root, "db.kdbx"); len(v) != 1 || v[0] != "v1" {
		t.Errorf("versions at B = %v", v)
	}
	if v := kept(w.root, "db.kdbx"); len(v) != 1 || v[0] != "v1" {
		t.Errorf("versions at the server = %v", v)
	}
}

func TestConflict(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "db.kdbx", "base")
	a.sync()
	b.sync()

	write(t, a.root, "db.kdbx", "from A")
	write(t, b.root, "db.kdbx", "from B")
	a.sync()
	b.sync()

	wantContent(t, b.root, "db.kdbx", "from A")
	cb := conflicts(t, b.root)
	if len(cb) != 1 {
		t.Fatalf("conflict copies at B: %v", cb)
	}
	for name, body := range cb {
		if !strings.HasPrefix(name, "db.conflict-B-") || !strings.HasSuffix(name, ".kdbx") || body != "from B" {
			t.Errorf("conflict copy %q = %q", name, body)
		}
	}
	if ev := b.eventsOf("conflict"); len(ev) != 1 || !strings.HasPrefix(ev[0].Path, "db.conflict-B-") || ev[0].Folder != "docs" {
		t.Errorf("conflict events = %+v", ev)
	}

	// The copy travels like any new file, so it can be merged anywhere.
	a.sync()
	wantContent(t, a.root, "db.kdbx", "from A")
	if ca := conflicts(t, a.root); len(ca) != 1 {
		t.Errorf("conflict copies at A: %v", ca)
	}
	if len(a.eventsOf("conflict")) != 0 {
		t.Error("A reported a conflict it did not have")
	}
}

func TestDelete(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "a.txt", "hello")
	a.sync()
	b.sync()

	os.Remove(filepath.Join(a.root, "a.txt"))
	a.sync()
	wantContent(t, w.root, "a.txt", "<absent>")
	b.sync()
	wantContent(t, b.root, "a.txt", "<absent>")
	if v := kept(b.root, "a.txt"); len(v) != 1 || v[0] != "hello" {
		t.Errorf("versions at B = %v", v)
	}
}

func TestEditDuringDownload(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "db.kdbx", "base")
	a.sync()
	b.sync()
	write(t, a.root, "db.kdbx", "from A")
	a.sync()

	// B's copy is saved by its editor while B is fetching A's version.
	w.hook(func(r *http.Request) bool { return r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/file/") },
		func() {
			p := write(t, b.root, "db.kdbx", "from B, saved mid-download")
			later := time.Now().Add(time.Hour)
			os.Chtimes(p, later, later)
		})
	b.sync()

	wantContent(t, b.root, "db.kdbx", "from A")
	cb := conflicts(t, b.root)
	if len(cb) != 1 {
		t.Fatalf("conflict copies at B: %v", cb)
	}
	for _, body := range cb {
		if body != "from B, saved mid-download" {
			t.Errorf("B's edit was lost; conflict copy holds %q", body)
		}
	}
}

func TestPutRace(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "db.kdbx", "base")
	a.sync()

	// The server's copy moves between A reading the index and A's PUT.
	write(t, a.root, "db.kdbx", "from A")
	w.hook(func(r *http.Request) bool { return r.Method == "PUT" }, func() {
		write(t, w.root, "db.kdbx", "from the server")
		if err := w.srv.Rescan("docs"); err != nil {
			t.Error(err)
		}
	})
	a.sync()

	wantContent(t, a.root, "db.kdbx", "from the server")
	wantContent(t, w.root, "db.kdbx", "from the server")
	ca := conflicts(t, a.root)
	if len(ca) != 1 {
		t.Fatalf("conflict copies at A: %v", ca)
	}
	for name, body := range ca {
		if body != "from A" {
			t.Errorf("A's edit was lost; conflict copy holds %q", body)
		}
		wantContent(t, w.root, name, "from A")
	}
}

func TestDeletedLocallyChangedRemotely(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "a.txt", "v1")
	a.sync()
	b.sync()

	os.Remove(filepath.Join(a.root, "a.txt"))
	write(t, b.root, "a.txt", "v2")
	b.sync()
	a.sync()
	wantContent(t, a.root, "a.txt", "v2")
	wantContent(t, w.root, "a.txt", "v2")
}

func TestChangedLocallyDeletedRemotely(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "a.txt", "v1")
	a.sync()
	b.sync()

	os.Remove(filepath.Join(b.root, "a.txt"))
	b.sync()
	write(t, a.root, "a.txt", "v2")
	a.sync()
	wantContent(t, a.root, "a.txt", "v2")
	wantContent(t, w.root, "a.txt", "v2")
}

func TestFirstSyncSameFiles(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, w.root, "a.txt", "hello")
	write(t, a.root, "a.txt", "hello")
	a.sync()
	if r := append(w.requests("PUT"), w.requests("GET /v1/file")...); len(r) != 0 {
		t.Errorf("identical files were transferred: %v", r)
	}
	st, err := LoadState(a.root, "A")
	if err != nil || st.Base["a.txt"] != sum("hello") {
		t.Errorf("base = %v, err = %v", st.Base, err)
	}
}

func TestFirstSyncDifferentFiles(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, w.root, "a.txt", "server side")
	write(t, a.root, "a.txt", "client side")
	a.sync()
	wantContent(t, a.root, "a.txt", "server side")
	wantContent(t, w.root, "a.txt", "server side")
	ca := conflicts(t, a.root)
	if len(ca) != 1 {
		t.Fatalf("conflict copies: %v", ca)
	}
	for name, body := range ca {
		if body != "client side" {
			t.Errorf("conflict copy = %q", body)
		}
		wantContent(t, w.root, name, "client side")
	}
}

func TestNoMarker(t *testing.T) {
	w := newWorld(t, false)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	if err := a.trySync(); err == nil {
		t.Fatal("synced against a folder without a marker")
	}
	wantContent(t, a.root, "a.txt", "hello")
	wantContent(t, w.root, "a.txt", "<absent>")
}

func TestFolderIDChanged(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	a.sync()

	// Another disk mounted at the same path: different marker, no files.
	os.Remove(filepath.Join(w.root, "a.txt"))
	os.WriteFile(filepath.Join(w.root, ".lansync", "id"), []byte("ffffffffffffffffffffffffffffffff"), 0o600)
	w.clearRequests()
	if err := a.trySync(); !errors.Is(err, ErrFolderID) {
		t.Fatalf("err = %v, want ErrFolderID", err)
	}
	wantContent(t, a.root, "a.txt", "hello")
	if r := append(w.requests("PUT"), w.requests("DELETE")...); len(r) != 0 {
		t.Errorf("changing requests after the folder id changed: %v", r)
	}
}

func TestRootMissing(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, a.root, "a.txt", "hello")
	a.sync()

	// The client's disk is not mounted: the folder is simply not there.
	if err := os.RemoveAll(a.root); err != nil {
		t.Fatal(err)
	}
	w.clearRequests()
	if err := a.trySync(); err == nil {
		t.Fatal("sync of a missing folder succeeded")
	}
	if r := w.requests("DELETE"); len(r) != 0 {
		t.Errorf("a missing folder was synced as deletions: %v", r)
	}
	wantContent(t, w.root, "a.txt", "hello")
	if _, err := os.Stat(a.root); err == nil {
		t.Error("the missing folder was created")
	}
}

func TestOddNames(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, oddName, "hello")
	write(t, a.root, "zero", "")
	write(t, a.root, "what?.txt", "q")
	a.sync()
	b.sync()
	wantContent(t, b.root, oddName, "hello")
	wantContent(t, b.root, "zero", "")
	wantContent(t, b.root, "what?.txt", "q")
}

func TestCaseCollision(t *testing.T) {
	// A hand-made server: no real filesystem holds both names on macOS.
	w := &world{t: t}
	files := map[string]string{"A.txt": "upper", "a.txt": "lower"}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/index", func(rw http.ResponseWriter, r *http.Request) {
		ir := proto.IndexResponse{FolderID: "id", Seq: 1, Files: tree.Index{}}
		for name, body := range files {
			ir.Files[name] = tree.Entry{Hash: sum(body), Size: int64(len(body)), Mtime: 1}
		}
		json.NewEncoder(rw).Encode(ir)
	})
	mux.HandleFunc("GET /v1/file/docs/{path...}", func(rw http.ResponseWriter, r *http.Request) {
		body := files[r.PathValue("path")]
		rw.Header().Set("ETag", proto.ETag(sum(body)))
		rw.Header().Set(proto.HeaderMtime, "1000000000")
		rw.Write([]byte(body))
	})
	w.handler = mux
	w.serveTLS()

	a := w.peer("A")
	a.sync()
	wantContent(t, a.root, "A.txt", "upper")
	ev := a.eventsOf("error")
	if len(ev) != 1 || ev[0].Path != "a.txt" {
		t.Errorf("error events = %+v", ev)
	}
	if r := append(w.requests("PUT"), w.requests("DELETE")...); len(r) != 0 {
		t.Errorf("colliding names caused changes on the server: %v", r)
	}
	// And again, now that A.txt is in the base.
	a.sync()
	if r := append(w.requests("PUT"), w.requests("DELETE")...); len(r) != 0 {
		t.Errorf("second pass changed the server: %v", r)
	}
}

func TestWrongKey(t *testing.T) {
	w := newWorld(t, true)
	a := w.peerWithKey("A", otherKey)
	write(t, a.root, "a.txt", "hello")
	if err := a.trySync(); err == nil {
		t.Fatal("client with a different key synced")
	}
	if r := w.requests(""); len(r) != 0 {
		t.Errorf("server handled requests from a client with a different key: %v", r)
	}
}

func TestWait(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	seq, err := a.c.SyncFolder(ctx, w.addr, a.folder)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		write(t, w.root, "a.txt", "hello")
		w.srv.Rescan("docs")
	}()
	got, err := a.c.Wait(ctx, w.addr, "docs", seq)
	if err != nil || got == seq {
		t.Fatalf("Wait = %d, %v (was %d)", got, err, seq)
	}
}

func TestSymlinkedClientFolder(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	real := a.root
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	a.root, a.folder.Path = link, link
	a.c.cfg.Folders[0].Path = link

	write(t, w.root, "db.kdbx", "on the server")
	a.sync()
	wantContent(t, real, "db.kdbx", "on the server")
	w.clearRequests()
	a.sync()
	if r := w.requests("DELETE"); len(r) != 0 {
		t.Fatalf("a symlinked folder was synced as deletions: %v", r)
	}
	wantContent(t, w.root, "db.kdbx", "on the server")
}

func TestConflictKeepsMainName(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "db.kdbx", "base")
	a.sync()
	b.sync()
	write(t, a.root, "db.kdbx", "from A")
	write(t, b.root, "db.kdbx", "from B")
	a.sync()

	// While B fetches A's version its own file must still be there:
	// KeePassXC treats a vanished database file as an unsaved change.
	seen := ""
	w.hook(func(r *http.Request) bool { return r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/file/") },
		func() { seen = content(b.root, "db.kdbx") })
	b.sync()
	if seen != "from B" {
		t.Errorf("during the conflict download the main file was %q", seen)
	}
	wantContent(t, b.root, "db.kdbx", "from A")
	if cb := conflicts(t, b.root); len(cb) != 1 {
		t.Errorf("conflict copies at B: %v", cb)
	}
}

func TestConflictDownloadFails(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "db.kdbx", "base")
	a.sync()
	b.sync()
	write(t, a.root, "db.kdbx", "from A")
	write(t, b.root, "db.kdbx", "from B")
	a.sync()

	// The connection dies while B fetches A's version.
	real := w.handler
	w.mu.Lock()
	w.handler = http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/file/") {
			panic(http.ErrAbortHandler)
		}
		real.ServeHTTP(rw, r)
	})
	w.mu.Unlock()
	if err := b.trySync(); err == nil {
		t.Fatal("sync succeeded although the download was cut off")
	}
	wantContent(t, b.root, "db.kdbx", "from B")
	if cb := conflicts(t, b.root); len(cb) != 0 {
		t.Errorf("a failed conflict download left copies behind: %v", cb)
	}

	w.mu.Lock()
	w.handler = real
	w.mu.Unlock()
	b.sync()
	wantContent(t, b.root, "db.kdbx", "from A")
	if cb := conflicts(t, b.root); len(cb) != 1 {
		t.Errorf("conflict copies at B after the retry: %v", cb)
	}
}

func TestDirReplacedByFile(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "notes/a.txt", "inside")
	a.sync()
	b.sync()

	os.RemoveAll(filepath.Join(a.root, "notes"))
	write(t, a.root, "notes", "now a file")
	a.sync()
	wantContent(t, w.root, "notes", "now a file")
	b.sync()
	wantContent(t, b.root, "notes", "now a file")

	// And back again.
	os.Remove(filepath.Join(b.root, "notes"))
	write(t, b.root, "notes/a.txt", "a directory again")
	b.sync()
	a.sync()
	wantContent(t, a.root, "notes/a.txt", "a directory again")
}

func TestBlockedPathDoesNotStopOthers(t *testing.T) {
	w := newWorld(t, true)
	a := w.peer("A")
	write(t, w.root, "notes/a.txt", "on the server")
	write(t, a.root, "notes", "a file where the server has a directory")
	write(t, a.root, "zzz.txt", "unrelated")
	a.sync()
	wantContent(t, w.root, "zzz.txt", "unrelated")
	wantContent(t, w.root, "notes/a.txt", "on the server")
	wantContent(t, a.root, "notes", "a file where the server has a directory")
	if len(a.eventsOf("error")) == 0 {
		t.Error("the path that could not be synced was not reported")
	}

	// The mirror image: the server has the file, the client the directory.
	w2 := newWorld(t, true)
	c := w2.peer("C")
	write(t, w2.root, "notes", "a file where the client has a directory")
	write(t, c.root, "notes/a.txt", "on the client")
	write(t, c.root, "zzz.txt", "unrelated")
	c.sync()
	wantContent(t, w2.root, "zzz.txt", "unrelated")
	wantContent(t, c.root, "notes/a.txt", "on the client")
	wantContent(t, w2.root, "notes", "a file where the client has a directory")
}

// The list of conflict copies comes from the scan, so it is the same
// after a restart as right after the conflict.
func TestSyncedListsConflicts(t *testing.T) {
	w := newWorld(t, true)
	a, b := w.peer("A"), w.peer("B")
	write(t, a.root, "db.kdbx", "base")
	a.sync()
	b.sync()
	write(t, a.root, "db.kdbx", "from A")
	write(t, b.root, "db.kdbx", "from B")
	a.sync()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for round := range 2 {
		_, got, err := b.c.syncFolder(ctx, w.addr, b.folder)
		if err != nil {
			t.Fatal(err)
		}
		ev := b.eventsOf("conflict")
		if len(ev) != 1 {
			t.Fatalf("conflict events = %+v", ev)
		}
		if len(got) != 1 || got[0] != ev[0].Path {
			t.Errorf("round %d: conflicts = %v, want [%s]", round, got, ev[0].Path)
		}
	}
	list := func(p *peer) []string {
		t.Helper()
		_, got, err := p.c.syncFolder(ctx, w.addr, p.folder)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := list(a)
	if len(got) != 1 {
		t.Fatalf("A, which received the copy, lists %v", got)
	}

	// Merged and deleted on A: gone from both lists.
	os.Remove(filepath.Join(a.root, got[0]))
	if got := list(a); len(got) != 0 {
		t.Errorf("A still lists %v after deleting the copy", got)
	}
	if got := list(b); len(got) != 0 {
		t.Errorf("B still lists %v after the deletion arrived", got)
	}
}

// twoFolders is a client that syncs "docs", which the server has, and
// "gone", which it does not.
func twoFolders(t *testing.T, w *world) (*peer, string) {
	t.Helper()
	p := w.peer("A")
	gone := t.TempDir()
	cfg := &config.Config{
		Device:  "A",
		Key:     b64(testKey),
		Servers: []config.Rule{{Addr: w.addr}},
		Folders: []config.Folder{p.folder, {Name: "gone", Path: gone}},
	}
	c, err := New(cfg, quiet, func(e Event) {
		p.mu.Lock()
		p.events = append(p.events, e)
		p.mu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	p.c = c
	return p, gone
}

func TestSyncAllReportsEachFolder(t *testing.T) {
	w := newWorld(t, true)
	write(t, w.root, "a.txt", "hello")
	if err := w.srv.Rescan("docs"); err != nil {
		t.Fatal(err)
	}
	p, _ := twoFolders(t, w)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := p.c.SyncAll(ctx, w.addr)
	if err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("err = %v, want one that names the folder gone", err)
	}
	wantContent(t, p.root, "a.txt", "hello")

	var got []string
	p.mu.Lock()
	for _, e := range p.events {
		got = append(got, e.Kind+":"+e.Folder+":"+e.Path)
	}
	p.mu.Unlock()
	want := []string{"syncing:docs:", "synced:docs:", "syncing:gone:", "error:gone:"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestSyncAllStopsWhenCancelled(t *testing.T) {
	w := newWorld(t, true)
	p, _ := twoFolders(t, w)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.c.SyncAll(ctx, w.addr); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if ev := p.eventsOf("error"); len(ev) != 0 {
		t.Fatalf("a cancelled pass reported errors: %v", ev)
	}
	if n := len(w.requests("")); n != 0 {
		t.Fatalf("a cancelled pass made %d requests", n)
	}
}

// A lansync service and the tray app may run on the same folder. They
// share its state file, so a pass waits while the other one works.
func TestPassWaitsForAnotherProcess(t *testing.T) {
	w := newWorld(t, true)
	p := w.peer("laptop")
	write(t, p.root, "a.txt", "one")
	other, err := os.Open(p.root)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	w.clearRequests()

	var log bytes.Buffer
	p.c.log = slog.New(slog.NewTextHandler(&log, nil))
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err = p.c.SyncFolder(ctx, w.addr, p.folder)
	p.c.log = quiet
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v while another process holds the folder, want deadline exceeded", err)
	}
	if got := w.requests(""); len(got) != 0 {
		t.Errorf("requests during another process's pass: %v", got)
	}
	if n := strings.Count(log.String(), "waiting for it"); n != 1 {
		t.Errorf("the log mentions the wait %d times, want once:\n%s", n, &log)
	}

	time.AfterFunc(100*time.Millisecond, func() { other.Close() })
	p.sync()
	wantContent(t, w.root, "a.txt", "one")

	// And the other way round: a pass at work holds the folder.
	write(t, p.root, "b.txt", "two")
	held := false
	w.hook(func(r *http.Request) bool { return r.Method == http.MethodPut }, func() {
		d, err := os.Open(p.root)
		if err != nil {
			return
		}
		defer d.Close()
		held = errors.Is(syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK)
	})
	p.sync()
	if !held {
		t.Error("the folder was free for another process during an upload")
	}
}
