package server

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/config"
	"github.com/kanocz/lanFileSync/internal/proto"
)

const (
	helloHash = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" // sha256("hello")
	worldHash = "486ea46224d1bb4fb680f34f7c9ad96a8f24ec88be73ea8e5a6c65260e9cb8a7" // sha256("world")
	emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	oddName   = "Документы/отчёт #1 100%.txt"
)

type env struct {
	t    *testing.T
	root string
	cfg  *config.Config
	srv  *Server
	url  string
}

func testConfig(root string) *config.Config {
	return &config.Config{
		Device:  "srv",
		Key:     base64.StdEncoding.EncodeToString(make([]byte, 32)),
		Listen:  []string{"127.0.0.1:7443"},
		Folders: []config.Folder{{Name: "docs", Path: root}},
	}
}

// newEnv starts a server over one folder. With init false the folder has no marker.
func newEnv(t *testing.T, init bool) *env {
	t.Helper()
	root := t.TempDir()
	cfg := testConfig(root)
	if init {
		if err := Init(cfg); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &env{t: t, root: root, cfg: cfg, srv: srv, url: ts.URL}
}

func (e *env) put(rel, body string) string {
	e.t.Helper()
	p := filepath.Join(e.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) read(rel string) string {
	e.t.Helper()
	b, err := os.ReadFile(filepath.Join(e.root, filepath.FromSlash(rel)))
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// fileURL builds the URL of rel with every path segment escaped.
func (e *env) fileURL(rel string) string {
	return e.url + (&url.URL{Path: "/v1/file/docs/" + rel}).EscapedPath()
}

func (e *env) do(method, u string, hdr map[string]string, body io.Reader) (*http.Response, string) {
	e.t.Helper()
	req, err := http.NewRequest(method, u, body)
	if err != nil {
		e.t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func (e *env) index() proto.IndexResponse {
	e.t.Helper()
	resp, body := e.do("GET", e.url+"/v1/index?folder=docs", nil, nil)
	if resp.StatusCode != 200 {
		e.t.Fatalf("index: %d %s", resp.StatusCode, body)
	}
	var ir proto.IndexResponse
	if err := json.Unmarshal([]byte(body), &ir); err != nil {
		e.t.Fatal(err)
	}
	return ir
}

func TestInit(t *testing.T) {
	root := t.TempDir()
	cfg := testConfig(root)
	if err := Init(cfg); err != nil {
		t.Fatal(err)
	}
	id, err := os.ReadFile(filepath.Join(root, ".lansync", "id"))
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).Match(id) {
		t.Fatalf("id = %q", id)
	}
	if err := Init(cfg); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(filepath.Join(root, ".lansync", "id"))
	if string(again) != string(id) {
		t.Fatal("second Init changed the id")
	}
}

func TestInitMissingRoot(t *testing.T) {
	cfg := testConfig(filepath.Join(t.TempDir(), "not-mounted"))
	if err := Init(cfg); err == nil {
		t.Fatal("Init created a folder that does not exist")
	}
}

func TestNoMarker(t *testing.T) {
	e := newEnv(t, false)
	e.put("a.txt", "hello")
	if resp, _ := e.do("GET", e.url+"/v1/index?folder=docs", nil, nil); resp.StatusCode != 503 {
		t.Fatalf("index without marker: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", e.fileURL("a.txt"), nil, nil); resp.StatusCode != 503 {
		t.Fatalf("file without marker: %d", resp.StatusCode)
	}
}

func TestIndex(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	e.put("sub/b.txt", "world")
	ir := e.index()
	id, _ := os.ReadFile(filepath.Join(e.root, ".lansync", "id"))
	if ir.FolderID != string(id) {
		t.Errorf("folder_id = %q, want %q", ir.FolderID, id)
	}
	if len(ir.Files) != 2 || ir.Files["a.txt"].Hash != helloHash || ir.Files["sub/b.txt"].Hash != worldHash {
		t.Errorf("files = %v", ir.Files)
	}
}

func TestGetFile(t *testing.T) {
	e := newEnv(t, true)
	p := e.put("a.txt", "hello")
	mt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(p, mt, mt)
	resp, body := e.do("GET", e.fileURL("a.txt"), nil, nil)
	if resp.StatusCode != 200 || body != "hello" {
		t.Fatalf("%d %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("ETag"); got != `"`+helloHash+`"` {
		t.Errorf("ETag = %s", got)
	}
	if got := resp.Header.Get(proto.HeaderMtime); got != strconv.FormatInt(mt.UnixNano(), 10) {
		t.Errorf("mtime header = %s", got)
	}
}

func TestGetMissing(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.do("GET", e.fileURL("nope.txt"), nil, nil); resp.StatusCode != 404 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	e.put("dir/x.txt", "x")
	if resp, _ := e.do("GET", e.fileURL("dir"), nil, nil); resp.StatusCode != 404 {
		t.Fatalf("directory: status = %d", resp.StatusCode)
	}
}

func TestUnknownFolder(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.do("GET", e.url+"/v1/index?folder=other", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("index: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", e.url+"/v1/file/other/a.txt", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("file: %d", resp.StatusCode)
	}
}

func TestBadPath(t *testing.T) {
	e := newEnv(t, true)
	// A file next to the folder that a traversal would reach.
	secret := filepath.Join(filepath.Dir(e.root), "secret")
	os.WriteFile(secret, []byte("s"), 0o600)
	t.Cleanup(func() { os.Remove(secret) })

	for _, raw := range []string{
		"/v1/file/docs/..%2Fsecret",
		"/v1/file/docs/.lansync/id",
		"/v1/file/docs/a%5Cb",
		"/v1/file/docs/sub%2F..%2F..%2Fsecret",
	} {
		resp, body := e.do("GET", e.url+raw, nil, nil)
		if resp.StatusCode != 400 {
			t.Errorf("%s: status = %d", raw, resp.StatusCode)
		}
		if strings.Contains(body, "s\n") || body == "s" {
			t.Errorf("%s: leaked a file outside the folder", raw)
		}
	}
}

func TestOddNames(t *testing.T) {
	e := newEnv(t, true)
	e.put(oddName, "hello")
	e.put("zero", "")
	if resp, body := e.do("GET", e.fileURL(oddName), nil, nil); resp.StatusCode != 200 || body != "hello" {
		t.Fatalf("odd name: %d %q", resp.StatusCode, body)
	}
	resp, body := e.do("GET", e.fileURL("zero"), nil, nil)
	if resp.StatusCode != 200 || body != "" || resp.Header.Get("ETag") != `"`+emptyHash+`"` {
		t.Fatalf("empty file: %d %q %s", resp.StatusCode, body, resp.Header.Get("ETag"))
	}
	if _, ok := e.index().Files[oddName]; !ok {
		t.Fatal("odd name missing from the index")
	}
}

func TestRescan(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	if err := e.srv.Rescan("docs"); err != nil {
		t.Fatal(err)
	}
	before := e.index()

	e.put("a.txt", "world")
	if err := e.srv.Rescan("docs"); err != nil {
		t.Fatal(err)
	}
	after := e.index()
	if after.Seq == before.Seq {
		t.Error("seq did not change after an edit")
	}
	if after.Files["a.txt"].Hash != worldHash {
		t.Errorf("hash = %s", after.Files["a.txt"].Hash)
	}

	if err := e.srv.Rescan("docs"); err != nil {
		t.Fatal(err)
	}
	if e.index().Seq != after.Seq {
		t.Error("seq changed without an edit")
	}
	if err := e.srv.Rescan("other"); err == nil {
		t.Error("Rescan of an unknown folder succeeded")
	}
}

func TestIndexSeesLocalEdit(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	before := e.index()
	e.put("a.txt", "world")
	after := e.index()
	if after.Files["a.txt"].Hash != worldHash || after.Seq == before.Seq {
		t.Fatalf("index did not pick up a local edit: %v seq %d -> %d", after.Files, before.Seq, after.Seq)
	}
}

func TestGetAfterLocalEdit(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	e.index()
	e.put("a.txt", "world")
	resp, body := e.do("GET", e.fileURL("a.txt"), nil, nil)
	if body != "world" || resp.Header.Get("ETag") != `"`+worldHash+`"` {
		t.Fatalf("body %q with ETag %s", body, resp.Header.Get("ETag"))
	}
}

func TestIndexCachePersisted(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	e.index()
	if _, err := os.Stat(filepath.Join(e.root, ".lansync", "index.json")); err != nil {
		t.Fatalf("index cache not written: %v", err)
	}
}

func TestMarkerRemovedLater(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	e.index()
	os.Remove(filepath.Join(e.root, ".lansync", "id"))
	if resp, _ := e.do("GET", e.url+"/v1/index?folder=docs", nil, nil); resp.StatusCode != 503 {
		t.Fatalf("index after the marker went away: %d", resp.StatusCode)
	}
}

func TestSymlinkedRoot(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(link)
	if err := Init(cfg); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(real, "a.txt"), []byte("hello"), 0o644)
	srv, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	e := &env{t: t, root: link, cfg: cfg, srv: srv, url: ts.URL}
	if files := e.index().Files; files["a.txt"].Hash != helloHash {
		t.Fatalf("a folder reached through a symlink was indexed as %v", files)
	}
}
