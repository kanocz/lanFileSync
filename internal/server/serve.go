package server

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/kanocz/lanFileSync/internal/tlskey"
	"github.com/kanocz/lanFileSync/internal/watch"
)

// bindRetry is how long Serve waits before trying an address again.
var bindRetry = 10 * time.Second

// Serve listens on every configured address until ctx ends.
//
// An address that cannot be bound is retried instead of ending the
// process: a WireGuard interface may come up after the server starts.
func (s *Server) Serve(ctx context.Context) error {
	key, err := s.cfg.KeyBytes()
	if err != nil {
		return err
	}
	tc, err := tlskey.ServerConfig(key)
	if err != nil {
		return err
	}
	hs := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// Failed handshakes from anyone without the key end up here.
		ErrorLog: slog.NewLogLogger(s.log.Handler(), slog.LevelDebug),
	}
	var wg sync.WaitGroup
	for _, addr := range s.cfg.Listen {
		wg.Go(func() {
			for ctx.Err() == nil {
				ln, err := net.Listen("tcp", addr)
				if err == nil {
					s.log.Info("listening", "addr", ln.Addr().String())
					err = hs.Serve(tls.NewListener(ln, tc))
					if errors.Is(err, http.ErrServerClosed) {
						return
					}
				}
				s.log.Warn("listener failed, will retry", "addr", addr, "err", err)
				select {
				case <-ctx.Done():
				case <-time.After(bindRetry):
				}
			}
		})
	}
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	hs.Shutdown(sctx)
	wg.Wait()
	return nil
}

// Pauses of Run. Variables so that tests can shorten them.
var (
	quietPeriod  = 500 * time.Millisecond // silence required after a file event
	safetyRescan = 10 * time.Minute       // rescan in case an event was lost
)

// Run serves until ctx ends and rescans a folder whenever watch signals
// a change in it, so clients waiting on that folder hear about edits
// made directly on the server.
func (s *Server) Run(ctx context.Context, watch func(ctx context.Context, root string) (<-chan struct{}, error)) error {
	for _, f := range s.folders {
		go s.follow(ctx, f, watch)
	}
	return s.Serve(ctx)
}

func (s *Server) follow(ctx context.Context, f *folder, watchFn func(ctx context.Context, root string) (<-chan struct{}, error)) {
	tick := time.NewTicker(safetyRescan)
	defer tick.Stop()
	var changed <-chan struct{}
	for {
		if changed == nil {
			// Retried on every tick: the folder's disk may be mounted later.
			if ch, err := watchFn(ctx, f.root); err != nil {
				s.log.Warn("folder not watched", "folder", f.name, "err", err)
			} else {
				changed = watch.Debounce(ctx, ch, quietPeriod)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-tick.C:
		}
		if err := s.Rescan(f.name); err != nil {
			s.log.Warn("rescan failed", "folder", f.name, "err", err)
		}
	}
}
