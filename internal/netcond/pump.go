package netcond

import (
	"context"
	"os"
)

// pump turns every message read from a kernel notification socket into
// a signal. The content is ignored; the receiver calls Probe again.
func pump(ctx context.Context, f *os.File) <-chan struct{} {
	out := make(chan struct{}, 1)
	go func() {
		<-ctx.Done()
		f.Close() // unblocks the Read below
	}()
	go func() {
		buf := make([]byte, 1<<16)
		for {
			if _, err := f.Read(buf); err != nil {
				return
			}
			select {
			case out <- struct{}{}:
			default:
			}
		}
	}()
	return out
}
