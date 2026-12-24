package client

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// lockRetry is the pause between attempts while another process works on
// the folder.
const lockRetry = 200 * time.Millisecond

// lockFolder makes processes that sync the same folder take turns, for
// example a lansync service and the tray app: they share one state file.
// It locks the folder's directory itself, so nothing is created in it.
func lockFolder(ctx context.Context, root string) (unlock func(), err error) {
	d, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	for {
		err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			// Locked, or a filesystem that has no locks. There the
			// folder is synced without one.
			return func() { d.Close() }, nil
		}
		select {
		case <-ctx.Done():
			d.Close()
			return nil, ctx.Err()
		case <-time.After(lockRetry):
		}
	}
}
