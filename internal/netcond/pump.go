package netcond

import (
	"context"
	"log/slog"
	"os"
	"time"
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
			_, err := f.Read(buf)
			if ctx.Err() != nil {
				return
			}
			// A read error is not the end: netlink reports a full receive
			// buffer that way and then carries on. Messages were lost, so
			// the network may have changed; say so and keep listening.
			select {
			case out <- struct{}{}:
			default:
			}
			if err != nil {
				slog.Warn("network event socket", "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}
	}()
	return out
}
