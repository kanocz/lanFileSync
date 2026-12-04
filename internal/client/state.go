package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/kanocz/lanFileSync/internal/tree"
)

// State is what a client remembers about one folder between passes.
type State struct {
	Device   string            `json:"device"`
	FolderID string            `json:"folder_id"` // the server folder this state belongs to
	Base     map[string]string `json:"base"`      // path -> hash both sides last agreed on
	Cache    tree.Index        `json:"cache"`     // hash cache for the local scan
}

func statePath(root string) string { return filepath.Join(root, ".lansync", "state.json") }

func emptyState(device string) *State {
	return &State{Device: device, Base: map[string]string{}, Cache: tree.Index{}}
}

// LoadState reads the state of the folder at root. A missing file, or
// one written by another device, yields an empty state. With an empty
// base nothing can be deleted or overwritten, so that is always safe.
func LoadState(root, device string) (*State, error) {
	b, err := os.ReadFile(statePath(root))
	if errors.Is(err, fs.ErrNotExist) {
		return emptyState(device), nil
	}
	if err != nil {
		return nil, err
	}
	s := emptyState(device)
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: %w (delete the file to start from an empty state)", statePath(root), err)
	}
	if s.Device != device {
		return emptyState(device), nil
	}
	if s.Base == nil {
		s.Base = map[string]string{}
	}
	if s.Cache == nil {
		s.Cache = tree.Index{}
	}
	return s, nil
}

func (s *State) Save(root string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	p := statePath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(p+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync() // a half-written state after a power cut would stop the folder
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(p+".new", p)
}
