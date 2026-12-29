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
	t.Parallel()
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

func TestSearchPerPlaneBudgetPreservesIndexedRecall(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		perPlane, planes int
		want             int
	}{
		{name: "two ordinary planes", perPlane: 256, planes: 2, want: 512},
		{name: "nineteen ordinary planes", perPlane: 256, planes: 19, want: 4864},
		{name: "global cap", perPlane: 256, planes: 20, want: fuzzySearchScanLimit},
		{name: "overflow-safe", perPlane: int(^uint(0) >> 1), planes: 2, want: fuzzySearchScanLimit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := searchPerPlaneBudget(test.perPlane, test.planes); got != test.want {
				t.Fatalf("searchPerPlaneBudget(%d, %d) = %d, want %d", test.perPlane, test.planes, got, test.want)
			}
		})
	}
}

func TestIndexedFanoutKeepsLaterHighQualityCandidateFromEveryPlane(t *testing.T) {
	t.Parallel()
	const (
		planes   = 2
		window   = 256
		bestSlot = 200
	)
	queries := make([]searchPlaneQuery[int], planes)
	for plane := range queries {
		plane := plane
		queries[plane] = func(_ context.Context, offset, limit int) (searchPlanePage[int], error) {
			remaining := window - offset
			if remaining <= 0 {
				return searchPlanePage[int]{}, nil
			}
			count := min(limit, remaining)
			rows := make([]int, count)
			for i := range rows {
				rows[i] = plane*1000 + offset + i
			}
			return searchPlanePage[int]{Rows: rows, Scanned: count}, nil
		}
	}

	byPlane, err := adaptiveSearchFanout(t.Context(), searchPerPlaneBudget(window, planes), queries, nil)
	if err != nil {
		t.Fatal(err)
	}
	for plane, rows := range byPlane {
		want := plane*1000 + bestSlot
		if len(rows) != window || rows[bestSlot] != want {
			t.Fatalf("plane %d retained %d rows and slot %d = %d, want %d rows and %d", plane, len(rows), bestSlot, rows[bestSlot], window, want)
		}
	}
}
