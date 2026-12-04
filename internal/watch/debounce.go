// Package watch reports that something changed inside a folder.
//
// The signal carries no detail. A watcher only wakes the scanner, which
// stays the single source of truth about what is on disk.
package watch

import (
	"context"
	"path/filepath"
	"strings"
	"time"
)

// Debounce forwards a signal once in has been quiet for d. A burst of
// signals, such as an editor writing a temp file and renaming it, comes
// out as one.
func Debounce(ctx context.Context, in <-chan struct{}, d time.Duration) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		var quiet <-chan time.Time
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-in:
				if !ok {
					return
				}
				quiet = time.After(d)
			case <-quiet:
				quiet = nil
				notify(out)
			}
		}
	}()
	return out
}

// notify sends without blocking; a pending signal already says "rescan".
func notify(ch chan<- struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// internal reports whether p lies in a .lansync directory, where the
// program keeps its own files.
func internal(p string) bool {
	return strings.Contains("/"+filepath.ToSlash(p)+"/", "/.lansync/")
}
