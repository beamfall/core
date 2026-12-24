package genassets

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestAssetFlightDoesNotShareLeaderCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var flight assetFlight
		leaderCtx, cancel := context.WithCancel(context.Background())
		leader := make(chan error)
		go func() {
			leader <- flight.Do(leaderCtx, "fp", "asset", func() error {
				<-leaderCtx.Done()
				return errors.New("signal: killed")
			})
		}()
		synctest.Wait()
		var ran atomic.Int32
		waiter := make(chan error)
		go func() {
			waiter <- flight.Do(context.Background(), "fp", "asset", func() error {
				ran.Add(1)
				return nil
			})
		}()
		synctest.Wait()
		cancel()
		if err := <-leader; err == nil {
			t.Fatal("leader succeeded")
		}
		if err := <-waiter; err != nil || ran.Load() != 1 {
			t.Fatalf("waiter err = %v, runs = %d; want its own successful run", err, ran.Load())
		}
	})
}

type blockingSprites struct {
	fakeGen
	release chan struct{}
}

func (g *blockingSprites) SpriteSheets(context.Context, string, int, int, int, int, int, string) error {
	g.spriteCalls++
	<-g.release
	return errors.New("undecodable")
}

func TestConcurrentTrickplayGeneratesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gen := &blockingSprites{release: make(chan struct{})}
		s, _, fp := newTestService(t, gen)
		errs := make(chan error)
		for range 2 {
			go func() { errs <- s.GenerateTrickplay(context.Background(), "media-alpha") }()
		}
		// Both callers are blocked: one generating, the other waiting on it.
		synctest.Wait()
		close(gen.release)
		for range 2 {
			if err := <-errs; err == nil {
				t.Fatal("want the generation failure")
			}
		}
		if gen.spriteCalls != 1 {
			t.Fatalf("sprite runs for %s = %d, want 1", fp, gen.spriteCalls)
		}
	})
}
