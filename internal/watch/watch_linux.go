package watch

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/fsnotify/fsnotify"
)

// Watch signals on the returned channel whenever something changes
// under root, until ctx ends.
//
// inotify is not recursive: there is one watch per directory, and new
// directories are added as they appear.
func Watch(ctx context.Context, root string) (<-chan struct{}, error) {
	// WalkDir would visit a symlinked root as a single non-directory and
	// add no watch at all.
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err := addTree(w, root); err != nil {
		w.Close()
		return nil, err
	}
	out := make(chan struct{}, 1)
	go func() {
		defer w.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-w.Events:
				if !ok {
					return
				}
				if internal(ev.Name) {
					continue
				}
				if ev.Has(fsnotify.Create) {
					if fi, err := os.Lstat(ev.Name); err == nil && fi.IsDir() {
						// Files written before the watch lands are found by
						// the scan this signal triggers.
						addTree(w, ev.Name)
					}
				}
				notify(out)
			case _, ok := <-w.Errors:
				if !ok {
					return
				}
				notify(out) // typically a queue overflow: events were lost, so rescan
			}
		}
	}()
	return out, nil
}

func addTree(w *fsnotify.Watcher, dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil // a subdirectory vanished or is unreadable; the scan reports it
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == ".lansync" {
			return fs.SkipDir
		}
		return w.Add(p)
	})
}
