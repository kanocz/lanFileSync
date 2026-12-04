package tree

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

func put(t *testing.T, root, rel, body string) string {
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

func TestIgnored(t *testing.T) {
	yes := []string{
		".lansync/state.json", "a/.DS_Store", "~$doc.docx", ".~lock.x.ods#",
		"x.tmp", "x.part", ".x.swp", ".stfolder", ".stversions/a", ".stignore",
		".syncthing.a.tmp", "sub/.lansync",
	}
	no := []string{"passwords.kdbx", "passwords.kdbx.Ab12Cd", "a/b.txt", "lansync/x"}
	for _, p := range yes {
		if !Ignored(p) {
			t.Errorf("Ignored(%q) = false", p)
		}
	}
	for _, p := range no {
		if Ignored(p) {
			t.Errorf("Ignored(%q) = true", p)
		}
	}
}

func TestSafeRel(t *testing.T) {
	yes := []string{"a/b.txt", "Документы/отчёт #1 100%.txt", "x"}
	no := []string{
		"", ".", "/etc/passwd", "../x", "..", "a/../../x", "a/./b", "a//b",
		`a\b`, ".lansync/id", "a\x00b", "a/", "a/../b",
	}
	for _, p := range yes {
		if !SafeRel(p) {
			t.Errorf("SafeRel(%q) = false", p)
		}
	}
	for _, p := range no {
		if SafeRel(p) {
			t.Errorf("SafeRel(%q) = true", p)
		}
	}
}

func TestScan(t *testing.T) {
	root := t.TempDir()
	put(t, root, "a.txt", "hello")
	put(t, root, "sub/deep/b.txt", "world")
	put(t, root, "empty", "")
	put(t, root, ".lansync/state.json", "{}")
	put(t, root, "sub/.DS_Store", "x")
	if err := os.Symlink(filepath.Join(root, "a.txt"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	idx, err := Scan(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != 3 {
		t.Fatalf("got %d entries: %v", len(idx), idx)
	}
	// sha256("hello")
	if got := idx["a.txt"].Hash; got != "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Errorf("a.txt hash = %s", got)
	}
	if idx["a.txt"].Size != 5 {
		t.Errorf("a.txt size = %d", idx["a.txt"].Size)
	}
	if _, ok := idx["sub/deep/b.txt"]; !ok {
		t.Error("nested file missing or key not slash-separated")
	}
	if got := idx["empty"].Hash; got != emptyHash {
		t.Errorf("empty file hash = %s", got)
	}
}

func TestScanUsesCache(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "hello")
	// Old enough that a second write inside the same timestamp is ruled out.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	idx, err := Scan(root, nil)
	if err != nil {
		t.Fatal(err)
	}

	cache := Index{"a.txt": {Hash: "cached", Size: idx["a.txt"].Size, Mtime: idx["a.txt"].Mtime}}
	again, err := Scan(root, cache)
	if err != nil {
		t.Fatal(err)
	}
	if again["a.txt"].Hash != "cached" {
		t.Fatal("file with unchanged size and mtime was hashed again")
	}

	later := time.Unix(0, idx["a.txt"].Mtime).Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
	fresh, err := Scan(root, cache)
	if err != nil {
		t.Fatal(err)
	}
	if fresh["a.txt"].Hash != idx["a.txt"].Hash {
		t.Fatalf("after mtime change hash = %s", fresh["a.txt"].Hash)
	}
}

func TestScanMissingRoot(t *testing.T) {
	if _, err := Scan(filepath.Join(t.TempDir(), "nope"), nil); err == nil {
		t.Fatal("missing root scanned as an empty folder")
	}
}

func TestScanUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	put(t, root, "ok.txt", "x")
	p := put(t, root, "secret.txt", "y")
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	if _, err := Scan(root, nil); err == nil {
		t.Fatal("unreadable file was skipped; it would look deleted")
	}
}

func TestScanUnreadableDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	root := t.TempDir()
	put(t, root, "d/x.txt", "x")
	d := filepath.Join(root, "d")
	if err := os.Chmod(d, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(d, 0o755) })
	if _, err := Scan(root, nil); err == nil {
		t.Fatal("unreadable directory was skipped; its files would look deleted")
	}
}

// A second save of the same size inside one timestamp tick (one second on
// HFS+, two on FAT) leaves size and mtime as they were.
func TestScanRehashesFreshFiles(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "a.txt", "edit-1")
	first, err := Scan(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	mt := time.Unix(0, first["a.txt"].Mtime)
	put(t, root, "a.txt", "edit-2")
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
	second, err := Scan(root, first)
	if err != nil {
		t.Fatal(err)
	}
	if second["a.txt"].Hash == first["a.txt"].Hash {
		t.Fatal("a same-size edit within the same timestamp was served from the cache")
	}
}

func TestScanSymlinkRoot(t *testing.T) {
	real := t.TempDir()
	put(t, real, "a.txt", "hello")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	idx, err := Scan(link, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := idx["a.txt"]; !ok || len(idx) != 1 {
		t.Fatalf("a folder reached through a symlink scanned as %v", idx)
	}
}

func TestScanRootNotDirectory(t *testing.T) {
	root := t.TempDir()
	p := put(t, root, "file", "x")
	if _, err := Scan(p, nil); err == nil {
		t.Fatal("a file scanned as an empty folder")
	}
	dangling := filepath.Join(root, "dangling")
	os.Symlink(filepath.Join(root, "nowhere"), dangling)
	if _, err := Scan(dangling, nil); err == nil {
		t.Fatal("a dangling symlink scanned as an empty folder")
	}
}
