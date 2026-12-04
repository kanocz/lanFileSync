package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kanocz/lanFileSync/internal/proto"
)

var putMtime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixNano()

func sum(body string) string {
	h := sha256.Sum256([]byte(body))
	return hex.EncodeToString(h[:])
}

// upload PUTs body with correct hash and mtime headers plus cond.
func (e *env) upload(rel, body string, cond map[string]string) (*http.Response, string) {
	e.t.Helper()
	hdr := map[string]string{
		proto.HeaderHash:  sum(body),
		proto.HeaderMtime: strconv.FormatInt(putMtime, 10),
	}
	for k, v := range cond {
		hdr[k] = v
	}
	return e.do("PUT", e.fileURL(rel), hdr, strings.NewReader(body))
}

func ifMatch(hash string) map[string]string {
	return map[string]string{"If-Match": proto.ETag(hash)}
}

var ifNew = map[string]string{"If-None-Match": "*"}

func (e *env) tmpEmpty() bool {
	des, err := os.ReadDir(filepath.Join(e.root, ".lansync", "tmp"))
	return errors.Is(err, os.ErrNotExist) || (err == nil && len(des) == 0)
}

func (e *env) versions(rel string) []string {
	dir := filepath.Join(e.root, ".lansync", "versions", filepath.FromSlash(rel))
	des, _ := os.ReadDir(dir)
	var out []string
	for _, de := range des {
		b, _ := os.ReadFile(filepath.Join(dir, de.Name()))
		out = append(out, string(b))
	}
	return out
}

func TestPutNew(t *testing.T) {
	e := newEnv(t, true)
	before := e.index().Seq
	resp, body := e.upload("sub/a.txt", "hello", ifNew)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if got := e.read("sub/a.txt"); got != "hello" {
		t.Fatalf("content = %q", got)
	}
	fi, _ := os.Stat(filepath.Join(e.root, "sub", "a.txt"))
	if fi.ModTime().UnixNano() != putMtime {
		t.Errorf("mtime = %d", fi.ModTime().UnixNano())
	}
	after := e.index()
	if after.Seq != before+1 {
		t.Errorf("seq %d -> %d, want +1", before, after.Seq)
	}
	if after.Files["sub/a.txt"].Hash != helloHash {
		t.Errorf("index = %v", after.Files)
	}
	if !e.tmpEmpty() {
		t.Error("temp file left behind")
	}
}

func TestPutNewExists(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	if resp, _ := e.upload("a.txt", "world", ifNew); resp.StatusCode != 412 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if e.read("a.txt") != "hello" {
		t.Fatal("file was overwritten")
	}
}

func TestPutReplace(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	if resp, body := e.upload("a.txt", "world", ifMatch(helloHash)); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if e.read("a.txt") != "world" {
		t.Fatal("file not replaced")
	}
	if v := e.versions("a.txt"); len(v) != 1 || v[0] != "hello" {
		t.Fatalf("versions = %v", v)
	}
}

func TestPutStale(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	resp, _ := e.upload("a.txt", "mine", ifMatch(worldHash))
	if resp.StatusCode != 412 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if got := resp.Header.Get("ETag"); got != proto.ETag(helloHash) {
		t.Errorf("412 ETag = %s, want the current version", got)
	}
	if e.read("a.txt") != "hello" || !e.tmpEmpty() {
		t.Fatal("file changed or temp file left")
	}
}

func TestPutIfMatchOnMissing(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.upload("a.txt", "mine", ifMatch(helloHash)); resp.StatusCode != 412 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestPutNoPrecondition(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.upload("a.txt", "hello", nil); resp.StatusCode != 428 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	both := map[string]string{"If-None-Match": "*", "If-Match": proto.ETag(helloHash)}
	if resp, _ := e.upload("a.txt", "hello", both); resp.StatusCode != 400 {
		t.Fatalf("both preconditions: status = %d", resp.StatusCode)
	}
}

func TestPutHashMismatch(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	hdr := map[string]string{
		"If-Match":        proto.ETag(helloHash),
		proto.HeaderHash:  worldHash,
		proto.HeaderMtime: "1",
	}
	if resp, _ := e.do("PUT", e.fileURL("a.txt"), hdr, strings.NewReader("torn")); resp.StatusCode != 400 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if e.read("a.txt") != "hello" || !e.tmpEmpty() {
		t.Fatal("file changed or temp file left")
	}
}

func TestPutMissingHeaders(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.do("PUT", e.fileURL("a.txt"), ifNew, strings.NewReader("x")); resp.StatusCode != 400 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func TestPutAborted(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	pr, pw := io.Pipe()
	go func() {
		pw.Write([]byte("half of the bo"))
		pw.CloseWithError(errors.New("connection lost"))
	}()
	req, _ := http.NewRequest("PUT", e.fileURL("a.txt"), pr)
	req.Header.Set("If-Match", proto.ETag(helloHash))
	req.Header.Set(proto.HeaderHash, worldHash)
	req.Header.Set(proto.HeaderMtime, "1")
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
	}
	deadline := time.Now().Add(2 * time.Second)
	for !e.tmpEmpty() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !e.tmpEmpty() {
		t.Fatal("temp file left after an aborted upload")
	}
	if e.read("a.txt") != "hello" {
		t.Fatal("file changed by an aborted upload")
	}
}

func TestPutAfterLocalEdit(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	e.index()
	e.put("a.txt", "edited on the server")
	if resp, _ := e.upload("a.txt", "mine", ifMatch(helloHash)); resp.StatusCode != 412 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if e.read("a.txt") != "edited on the server" {
		t.Fatal("a local edit on the server was overwritten")
	}
}

func TestPutOddName(t *testing.T) {
	e := newEnv(t, true)
	if resp, body := e.upload(oddName, "hello", ifNew); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if resp, body := e.do("GET", e.fileURL(oddName), nil, nil); resp.StatusCode != 200 || body != "hello" {
		t.Fatalf("read back: %d %q", resp.StatusCode, body)
	}
	if resp, _ := e.upload("zero", "", ifNew); resp.StatusCode != 200 {
		t.Fatalf("empty file: %d", resp.StatusCode)
	}
}

func TestPutBadPath(t *testing.T) {
	e := newEnv(t, true)
	req, _ := http.NewRequest("PUT", e.url+"/v1/file/docs/..%2Fescaped", strings.NewReader("x"))
	req.Header.Set("If-None-Match", "*")
	req.Header.Set(proto.HeaderHash, sum("x"))
	req.Header.Set(proto.HeaderMtime, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.root), "escaped")); err == nil {
		t.Fatal("wrote outside the folder")
	}
}

func TestPutNoMarker(t *testing.T) {
	e := newEnv(t, false)
	if resp, _ := e.upload("a.txt", "hello", ifNew); resp.StatusCode != 503 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(filepath.Join(e.root, "a.txt")); err == nil {
		t.Fatal("wrote into a folder without a marker")
	}
}

func TestDelete(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	before := e.index().Seq
	if resp, body := e.do("DELETE", e.fileURL("a.txt"), ifMatch(helloHash), nil); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if _, err := os.Stat(filepath.Join(e.root, "a.txt")); err == nil {
		t.Fatal("file still there")
	}
	if v := e.versions("a.txt"); len(v) != 1 || v[0] != "hello" {
		t.Fatalf("versions = %v", v)
	}
	if after := e.index(); after.Seq == before || len(after.Files) != 0 {
		t.Fatalf("index after delete: seq %d -> %d, files %v", before, after.Seq, after.Files)
	}
}

func TestDeleteStale(t *testing.T) {
	e := newEnv(t, true)
	e.put("a.txt", "hello")
	if resp, _ := e.do("DELETE", e.fileURL("a.txt"), ifMatch(worldHash), nil); resp.StatusCode != 412 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if e.read("a.txt") != "hello" {
		t.Fatal("file deleted")
	}
	if resp, _ := e.do("DELETE", e.fileURL("a.txt"), nil, nil); resp.StatusCode != 428 {
		t.Fatalf("no precondition: status = %d", resp.StatusCode)
	}
}

func TestDeleteMissing(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.do("DELETE", e.fileURL("a.txt"), ifMatch(helloHash), nil); resp.StatusCode != 404 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

func (e *env) wait(seq uint64) (uint64, time.Duration) {
	e.t.Helper()
	start := time.Now()
	resp, body := e.do("GET", fmt.Sprintf("%s/v1/wait?folder=docs&seq=%d", e.url, seq), nil, nil)
	if resp.StatusCode != 200 {
		e.t.Fatalf("wait: %d %s", resp.StatusCode, body)
	}
	var wr proto.WaitResponse
	if err := json.Unmarshal([]byte(body), &wr); err != nil {
		e.t.Fatal(err)
	}
	return wr.Seq, time.Since(start)
}

func TestWaitImmediate(t *testing.T) {
	e := newEnv(t, true)
	cur := e.index().Seq
	for _, seq := range []uint64{cur - 1, cur + 100, 0} {
		got, took := e.wait(seq)
		if got != cur || took > time.Second {
			t.Errorf("wait(%d) = %d after %v, want %d at once", seq, got, took, cur)
		}
	}
}

func TestWaitWakes(t *testing.T) {
	e := newEnv(t, true)
	cur := e.index().Seq
	go func() {
		time.Sleep(200 * time.Millisecond)
		e.upload("a.txt", "hello", ifNew)
	}()
	got, took := e.wait(cur)
	if got == cur || took < 150*time.Millisecond || took > 2*time.Second {
		t.Fatalf("wait returned %d (was %d) after %v", got, cur, took)
	}
}

func TestWaitTimeout(t *testing.T) {
	e := newEnv(t, true)
	e.srv.WaitTimeout = 100 * time.Millisecond
	cur := e.index().Seq
	got, took := e.wait(cur)
	if got != cur || took < 100*time.Millisecond || took > time.Second {
		t.Fatalf("wait returned %d (was %d) after %v", got, cur, took)
	}
}

func TestWaitBadRequest(t *testing.T) {
	e := newEnv(t, true)
	if resp, _ := e.do("GET", e.url+"/v1/wait?folder=other&seq=1", nil, nil); resp.StatusCode != 404 {
		t.Fatalf("unknown folder: %d", resp.StatusCode)
	}
	if resp, _ := e.do("GET", e.url+"/v1/wait?folder=docs&seq=abc", nil, nil); resp.StatusCode != 400 {
		t.Fatalf("bad seq: %d", resp.StatusCode)
	}
}

// A local save of the same size inside one timestamp tick must not be
// mistaken for the version the client based its upload on.
func TestPutAfterSameTickEdit(t *testing.T) {
	e := newEnv(t, true)
	p := e.put("a.txt", "hello")
	e.index()
	fi, _ := os.Stat(p)
	e.put("a.txt", "world")
	os.Chtimes(p, fi.ModTime(), fi.ModTime())
	if resp, _ := e.upload("a.txt", "mine!", ifMatch(helloHash)); resp.StatusCode != 412 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if e.read("a.txt") != "world" {
		t.Fatal("a local edit on the server was overwritten")
	}
}

func TestPutOverDirectory(t *testing.T) {
	e := newEnv(t, true)
	os.MkdirAll(filepath.Join(e.root, "empty"), 0o755)
	if resp, body := e.upload("empty", "now a file", ifNew); resp.StatusCode != 200 {
		t.Fatalf("over an empty directory: %d %s", resp.StatusCode, body)
	}
	e.put("full/x.txt", "x")
	if resp, _ := e.upload("full", "now a file", ifNew); resp.StatusCode != 409 {
		t.Fatalf("over a directory with files: status = %d, want 409", resp.StatusCode)
	}
	e.put("plain", "a file")
	if resp, _ := e.upload("plain/below.txt", "x", ifNew); resp.StatusCode != 409 {
		t.Fatalf("below a regular file: status = %d, want 409", resp.StatusCode)
	}
}
