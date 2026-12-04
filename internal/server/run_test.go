package server

import (
	"context"
	"testing"
	"time"
)

func TestServerRunRescans(t *testing.T) {
	e := newEnv(t, true)
	e.cfg.Listen = []string{"127.0.0.1:0"}
	cur := e.index().Seq

	signals := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- e.srv.Run(ctx, func(context.Context, string) (<-chan struct{}, error) {
			return signals, nil
		})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Run did not stop when its context ended")
		}
	}()

	// A long-poll only returns early if the watcher signal led to a rescan.
	woke := make(chan uint64, 1)
	go func() {
		seq, _ := e.wait(cur)
		woke <- seq
	}()
	time.Sleep(100 * time.Millisecond)
	e.put("a.txt", "edited on the server")
	signals <- struct{}{}
	select {
	case seq := <-woke:
		if seq == cur {
			t.Fatal("long-poll returned without a change")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a watcher signal did not wake the long-poll")
	}
}
