package watch

import (
	"context"
	"testing"
	"time"
)

func TestDebounce(t *testing.T) {
	in := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := Debounce(ctx, in, 100*time.Millisecond)

	var last time.Time
	for range 5 {
		in <- struct{}{}
		last = time.Now()
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-out:
		if quiet := time.Since(last); quiet < 100*time.Millisecond {
			t.Fatalf("fired after %v of quiet, want at least 100ms", quiet)
		}
	case <-time.After(time.Second):
		t.Fatal("never fired")
	}
	select {
	case <-out:
		t.Fatal("fired twice for one burst")
	case <-time.After(300 * time.Millisecond):
	}

	in <- struct{}{}
	select {
	case <-out:
	case <-time.After(time.Second):
		t.Fatal("did not fire for a second burst")
	}
}
