package app

import (
	"context"
	"testing"
	"time"
)

func TestRunWatchlistArrivalsTicksUntilCancelled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	passes := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runWatchlistArrivals(ctx, time.Millisecond, func(context.Context) { passes <- struct{}{} })
	}()
	for range 2 {
		select {
		case <-passes:
		case <-time.After(5 * time.Second):
			t.Fatal("watchlist arrival pass did not run")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watchlist arrival loop outlived its context")
	}
}
