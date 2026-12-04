package netcond

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
)

// Events signals whenever the routing socket reports a change: an
// interface going up or down, an address added or removed.
func Events(ctx context.Context) (<-chan struct{}, error) {
	fd, err := unix.Socket(unix.AF_ROUTE, unix.SOCK_RAW, unix.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	unix.CloseOnExec(fd)
	if err := unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	return pump(ctx, os.NewFile(uintptr(fd), "route")), nil
}
