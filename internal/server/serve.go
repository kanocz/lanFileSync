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
