package watch

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// start watches a fresh folder that already holds one file and one
// subdirectory, and lets any start-up events settle.
func start(t *testing.T) (root string, ch <-chan struct{}) {
	t.Helper()
	root = t.TempDir()
	// macOS reports real paths; t.TempDir() goes through a symlink.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Join(root, "sub"), 0o755)
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("v1"), 0o644)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ch, err = Watch(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	drain(ch)
	return root, ch
}

func drain(ch <-chan struct{}) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func got(ch <-chan struct{}, within time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-time.After(within):
		return false
	}
}

func TestCreate(t *testing.T) {
	root, ch := start(t)
	os.WriteFile(filepath.Join(root, "new.txt"), []byte("x"), 0o644)
	if !got(ch, 2*time.Second) {
		t.Fatal("no event for a new file")
	}
}

func TestWriteInExistingSubdir(t *testing.T) {
	root, ch := start(t)
	os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("x"), 0o644)
	if !got(ch, 2*time.Second) {
		t.Fatal("no event for a file in a subdirectory")
	}
}

func TestNewSubdir(t *testing.T) {
	root, ch := start(t)
	os.MkdirAll(filepath.Join(root, "later", "deep"), 0o755)
	time.Sleep(700 * time.Millisecond)
	drain(ch)
	os.WriteFile(filepath.Join(root, "later", "deep", "c.txt"), []byte("x"), 0o644)
	if !got(ch, 2*time.Second) {
		t.Fatal("no event for a file in a directory created after the watch started")
	}
}

func TestRenameReplace(t *testing.T) {
	root, ch := start(t)
	tmp := filepath.Join(root, "a.txt.Ab12Cd")
	os.WriteFile(tmp, []byte("v2"), 0o644)
	time.Sleep(700 * time.Millisecond)
	drain(ch)
	if err := os.Rename(tmp, filepath.Join(root, "a.txt")); err != nil {
		t.Fatal(err)
	}
	if !got(ch, 2*time.Second) {
		t.Fatal("no event for a rename over an existing file")
	}
}

func TestDelete(t *testing.T) {
	root, ch := start(t)
	os.Remove(filepath.Join(root, "a.txt"))
	if !got(ch, 2*time.Second) {
		t.Fatal("no event for a deleted file")
	}
}

func TestInternalIgnored(t *testing.T) {
	root, ch := start(t)
	dir := filepath.Join(root, ".lansync", "tmp")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "x"), []byte("x"), 0o600)
	os.WriteFile(filepath.Join(root, ".lansync", "state.json"), []byte("{}"), 0o600)
	if got(ch, time.Second) {
		t.Fatal("event for a write inside .lansync")
	}
}

func TestStopsWithContext(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := Watch(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(300 * time.Millisecond)
	drain(ch)
	os.WriteFile(filepath.Join(root, "late.txt"), []byte("x"), 0o644)
	if got(ch, 700*time.Millisecond) {
		t.Fatal("event after the context was cancelled")
	}
}

func TestMissingRoot(t *testing.T) {
	if _, err := Watch(context.Background(), filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("watching a missing folder succeeded")
	}
}

func TestSymlinkRoot(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch, err := Watch(ctx, link)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	drain(ch)
	os.WriteFile(filepath.Join(real, "new.txt"), []byte("x"), 0o644)
	if !got(ch, 2*time.Second) {
		t.Fatal("no event for a folder watched through a symlink")
	}
}
