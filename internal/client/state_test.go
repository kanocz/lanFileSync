package client

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/kanocz/lanFileSync/internal/tree"
)

func TestStateMissing(t *testing.T) {
	s, err := LoadState(t.TempDir(), "mac")
	if err != nil {
		t.Fatal(err)
	}
	if s.Device != "mac" || s.FolderID != "" || len(s.Base) != 0 || s.Base == nil || s.Cache == nil {
		t.Fatalf("state = %+v", s)
	}
}

func TestStateRoundTrip(t *testing.T) {
	root := t.TempDir()
	s, _ := LoadState(root, "mac")
	s.FolderID = "abc"
	s.Base["a.txt"] = "h1"
	s.Cache["a.txt"] = tree.Entry{Hash: "h1", Size: 5, Mtime: 7}
	if err := s.Save(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".lansync", "state.json")); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(root, "mac")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, s) {
		t.Fatalf("got %+v, want %+v", got, s)
	}
}

func TestStateForeignDevice(t *testing.T) {
	root := t.TempDir()
	s, _ := LoadState(root, "other")
	s.FolderID = "abc"
	s.Base["a.txt"] = "h1"
	if err := s.Save(root); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(root, "mac")
	if err != nil {
		t.Fatal(err)
	}
	if got.Device != "mac" || got.FolderID != "" || len(got.Base) != 0 {
		t.Fatalf("state copied from another device was accepted: %+v", got)
	}
}

func TestStateCorrupt(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".lansync"), 0o700)
	os.WriteFile(filepath.Join(root, ".lansync", "state.json"), []byte("{not json"), 0o600)
	if _, err := LoadState(root, "mac"); err == nil {
		t.Fatal("corrupt state loaded without an error")
	}
}
