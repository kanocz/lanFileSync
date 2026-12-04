package tree

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// tmpWith creates a temp file in root holding body and returns its path.
func tmpWith(t *testing.T, root, body string) string {
	t.Helper()
	f, err := TempFile(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func stat(t *testing.T, p string) *Entry {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	e := EntryOf(fi)
	return &e
}

// versions returns the contents of the kept versions of rel, oldest first.
func versions(t *testing.T, root, rel string) []string {
	t.Helper()
	dir := filepath.Join(root, ".lansync", "versions", filepath.FromSlash(rel))
	des, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		out = append(out, read(t, filepath.Join(dir, de.Name())))
	}
	return out
}

var mtime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).UnixNano()

func TestTempFileLocation(t *testing.T) {
	root := t.TempDir()
	p := tmpWith(t, root, "x")
	if filepath.Dir(p) != filepath.Join(root, ".lansync", "tmp") {
		t.Fatalf("temp file at %s", p)
	}
}

func TestReplaceNew(t *testing.T) {
	root := t.TempDir()
	if err := Replace(root, "sub/dir/a.txt", tmpWith(t, root, "new"), mtime, nil); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "sub", "dir", "a.txt")
	if got := read(t, p); got != "new" {
		t.Fatalf("content = %q", got)
	}
	if got := stat(t, p).Mtime; got != mtime {
		t.Fatalf("mtime = %d, want %d", got, mtime)
	}
	if v := versions(t, root, "sub/dir/a.txt"); v != nil {
		t.Fatalf("versions of a new file: %v", v)
	}
}

func TestReplaceExisting(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "old")
	if err := Replace(root, "a.txt", tmpWith(t, root, "new"), mtime, stat(t, p)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != "new" {
		t.Fatalf("content = %q", got)
	}
	if v := versions(t, root, "a.txt"); len(v) != 1 || v[0] != "old" {
		t.Fatalf("versions = %v", v)
	}
}

func TestReplaceStale(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "old")
	stale := stat(t, p)
	stale.Mtime++
	tmp := tmpWith(t, root, "new")
	if err := Replace(root, "a.txt", tmp, mtime, stale); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
	if got := read(t, p); got != "old" {
		t.Fatalf("file was replaced: %q", got)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("temp file should be left for the caller: %v", err)
	}
}

func TestReplaceUnexpectedFile(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "old")
	if err := Replace(root, "a.txt", tmpWith(t, root, "new"), mtime, nil); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
	if got := read(t, p); got != "old" {
		t.Fatalf("file was replaced: %q", got)
	}
}

func TestReplaceExpectedButGone(t *testing.T) {
	root := t.TempDir()
	if err := Replace(root, "a.txt", tmpWith(t, root, "new"), mtime, &Entry{Size: 3, Mtime: 1}); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
}

func TestVersionsPruned(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "v0")
	for i := 1; i <= 12; i++ {
		if err := Replace(root, "a.txt", tmpWith(t, root, fmt.Sprintf("v%d", i)), mtime+int64(i), stat(t, p)); err != nil {
			t.Fatal(err)
		}
	}
	v := versions(t, root, "a.txt")
	if len(v) != 10 {
		t.Fatalf("kept %d versions: %v", len(v), v)
	}
	if v[0] != "v2" || v[9] != "v11" {
		t.Fatalf("kept %v, want v2..v11", v)
	}
}

func TestReplaceNeverMissing(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "v0")
	var missing atomic.Int64
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
				missing.Add(1)
			}
		}
	}()
	for i := 1; i <= 200; i++ {
		if err := Replace(root, "a.txt", tmpWith(t, root, "v"), mtime+int64(i), stat(t, p)); err != nil {
			t.Fatal(err)
		}
	}
	close(done)
	<-stopped
	if n := missing.Load(); n != 0 {
		t.Fatalf("the file was missing %d times during replaces", n)
	}
}

func TestRemove(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "sub/a.txt", "old")
	if err := Remove(root, "sub/a.txt", stat(t, p)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file still there: %v", err)
	}
	if v := versions(t, root, "sub/a.txt"); len(v) != 1 || v[0] != "old" {
		t.Fatalf("versions = %v", v)
	}
}

func TestRemoveStale(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "old")
	stale := stat(t, p)
	stale.Size++
	if err := Remove(root, "a.txt", stale); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
	if got := read(t, p); got != "old" {
		t.Fatal("file was removed")
	}
}

func TestKeep(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "mine")
	if err := Keep(root, "a.txt", "sub/a.conflict.txt", stat(t, p)); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, "sub", "a.conflict.txt")); got != "mine" {
		t.Fatalf("copy = %q", got)
	}
	if got := read(t, p); got != "mine" {
		t.Fatalf("the original must stay in place, got %q", got)
	}
}

func TestKeepTargetExists(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "mine")
	q := put(t, root, "b.txt", "other")
	if err := Keep(root, "a.txt", "b.txt", stat(t, p)); err == nil {
		t.Fatal("Keep over an existing file succeeded")
	}
	if read(t, p) != "mine" || read(t, q) != "other" {
		t.Fatal("files changed")
	}
}

func TestKeepStale(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "mine")
	stale := stat(t, p)
	stale.Mtime++
	if err := Keep(root, "a.txt", "c.txt", stale); !errors.Is(err, ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
	if _, err := os.Stat(filepath.Join(root, "c.txt")); err == nil {
		t.Fatal("copy made from a file that had changed")
	}
}

// Deleting every file of a directory leaves the empty directory behind.
// A file of the same name must still be able to arrive.
func TestReplaceOverEmptyDir(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "notes"), 0o755)
	if err := Replace(root, "notes", tmpWith(t, root, "now a file"), mtime, nil); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, "notes")); got != "now a file" {
		t.Fatalf("content = %q", got)
	}
}

func TestReplaceOverNonEmptyDir(t *testing.T) {
	root := t.TempDir()
	put(t, root, "notes/keep.txt", "x")
	err := Replace(root, "notes", tmpWith(t, root, "now a file"), mtime, nil)
	if !errors.Is(err, ErrDirInWay) {
		t.Fatalf("err = %v, want ErrDirInWay", err)
	}
	if errors.Is(err, ErrChanged) {
		t.Fatal("a directory in the way must not look like a retryable change")
	}
	if read(t, filepath.Join(root, "notes", "keep.txt")) != "x" {
		t.Fatal("directory content touched")
	}
}

func TestRemoveCleansEmptyParents(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a/b/c.txt", "x")
	put(t, root, "a/other.txt", "y")
	if err := Remove(root, "a/b/c.txt", stat(t, p)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "a", "b")); !errors.Is(err, os.ErrNotExist) {
		t.Error("emptied directory a/b left behind")
	}
	if _, err := os.Stat(filepath.Join(root, "a", "other.txt")); err != nil {
		t.Error("directory a, which still has a file, was removed")
	}
	q := filepath.Join(root, "a", "other.txt")
	if err := Remove(root, "a/other.txt", stat(t, q)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatal("the folder root itself was removed")
	}
}
