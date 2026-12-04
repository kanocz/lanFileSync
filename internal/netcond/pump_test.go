package netcond

import (
	"context"
	"os"
	"testing"
	"time"
)

// A netlink socket reports a full receive buffer as a read error and
// then works again. The pump must say "something changed" and go on.
func TestPumpSignalsOnReadError(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := pump(ctx, r)
	w.Close() // every Read now fails with EOF
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("a read error stopped the pump without a signal")
	}
}
