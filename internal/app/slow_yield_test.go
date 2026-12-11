package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// TestSlowYieldIsWarned pins CORE-2430's diagnostic: a preempted job that
// keeps working past the threshold is named in a warning, and one that
// returns promptly is not.
func TestSlowYieldIsWarned(t *testing.T) {
	prev := slowYieldThreshold
	t.Cleanup(func() { slowYieldThreshold = prev })
	for _, tc := range []struct {
		name      string
		threshold time.Duration
		linger    time.Duration
		wantWarn  bool
	}{
		{"prompt", time.Hour, 0, false},
		{"slow", 10 * time.Millisecond, 60 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slowYieldThreshold = tc.threshold
			g := governor.New()
			var logs bytes.Buffer
			started := make(chan struct{})
			handler := scanYieldsToPlayback(g, slog.New(slog.NewTextHandler(&logs, nil)),
				func(ctx context.Context, _ store.Job) (jobs.Result, error) {
					close(started)
					<-ctx.Done()
					time.Sleep(tc.linger)
					return jobs.Result{}, ctx.Err()
				})
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = handler(context.Background(), store.Job{ID: "scan-1", Kind: "scan"})
			}()
			<-started
			tx := g.BeginTranscode()
			defer tx.Release()
			<-done
			warned := strings.Contains(logs.String(), "background job was slow to yield")
			if warned != tc.wantWarn {
				t.Fatalf("slow-yield warning = %v, want %v: %q", warned, tc.wantWarn, logs.String())
			}
			if tc.wantWarn && !strings.Contains(logs.String(), "job=scan-1") {
				t.Fatalf("warning does not name the job: %q", logs.String())
			}
		})
	}
}
