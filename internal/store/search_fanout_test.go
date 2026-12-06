package store

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestAdaptiveSearchFanoutReclaimsQuotaAndBoundsConcurrency(t *testing.T) {
	const planes = 101
	var running, peak atomic.Int32
	queries := make([]searchPlaneQuery[int], planes)
	for plane := range queries {
		plane := plane
		queries[plane] = func(ctx context.Context, offset, limit int) (searchPlanePage[int], error) {
			current := running.Add(1)
			defer running.Add(-1)
			for prior := peak.Load(); current > prior && !peak.CompareAndSwap(prior, current); prior = peak.Load() {
			}
			select {
			case <-ctx.Done():
				return searchPlanePage[int]{}, ctx.Err()
			case <-time.After(time.Millisecond):
			}
			if plane != planes-1 || offset >= 100 {
				return searchPlanePage[int]{}, nil
			}
			count := min(limit, 100-offset)
			rows := make([]int, count)
			for i := range rows {
				rows[i] = offset + i
			}
			return searchPlanePage[int]{Rows: rows, Scanned: len(rows)}, nil
		}
	}

	rows, err := adaptiveSearchFanout(t.Context(), fuzzySearchScanLimit, queries, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows[planes-1]) != 100 {
		t.Fatalf("dense plane rows = %d, want 100", len(rows[planes-1]))
	}
	if got := peak.Load(); got <= 1 || got > searchFanoutConcurrency {
		t.Fatalf("peak query concurrency = %d, want 2..%d", got, searchFanoutConcurrency)
	}
}

func TestAdaptiveSearchFanoutCancelsPeersOnFailure(t *testing.T) {
	want := errors.New("query failed")
	peerStarted := make(chan struct{})
	peerCanceled := make(chan struct{})
	queries := []searchPlaneQuery[int]{
		func(context.Context, int, int) (searchPlanePage[int], error) {
			<-peerStarted
			return searchPlanePage[int]{}, want
		},
		func(ctx context.Context, _, _ int) (searchPlanePage[int], error) {
			close(peerStarted)
			<-ctx.Done()
			close(peerCanceled)
			return searchPlanePage[int]{}, ctx.Err()
		},
	}
	if _, err := adaptiveSearchFanout(t.Context(), 10, queries, nil); !errors.Is(err, want) {
		t.Fatalf("fanout error = %v, want %v", err, want)
	}
	select {
	case <-peerCanceled:
	case <-time.After(time.Second):
		t.Fatal("peer query was not canceled")
	}
}

func TestAdaptiveSearchFanoutNeverAdmitsBeyondGlobalBudget(t *testing.T) {
	queries := make([]searchPlaneQuery[int], 17)
	for plane := range queries {
		queries[plane] = func(_ context.Context, offset, limit int) (searchPlanePage[int], error) {
			rows := make([]int, limit)
			for i := range rows {
				rows[i] = offset + i
			}
			return searchPlanePage[int]{Rows: rows, Scanned: len(rows)}, nil
		}
	}
	rows, err := adaptiveSearchFanout(t.Context(), fuzzySearchScanLimit, queries, nil)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, plane := range rows {
		total += len(plane)
	}
	if total != fuzzySearchScanLimit {
		t.Fatalf("admitted candidates = %d, want %d", total, fuzzySearchScanLimit)
	}
}
