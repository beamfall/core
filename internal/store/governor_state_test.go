package store

import (
	"testing"
	"time"
)

func TestGovernorKindStatesReplaceRoundTrip(t *testing.T) {
	t.Parallel()
	s := openSeeded(t)
	ctx := t.Context()
	if got, err := s.GovernorKindStates(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty store: %+v err=%v", got, err)
	}
	waiting := time.UnixMilli(1_765_000_000_000).UTC()
	now := waiting.Add(time.Minute)
	if err := s.ReplaceGovernorKindStates(ctx, []GovernorKindState{
		{Kind: "asset-catch-up", Holding: 1, Yields: 3},
		{Kind: "artwork-sweep", WaitingSince: waiting, Yields: 7},
	}, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.GovernorKindStates(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("states = %+v err=%v", got, err)
	}
	if got[0].Kind != "artwork-sweep" || !got[0].WaitingSince.Equal(waiting) || got[0].Yields != 7 || got[0].Holding != 0 {
		t.Fatalf("waiter row = %+v", got[0])
	}
	if got[1].Kind != "asset-catch-up" || !got[1].WaitingSince.IsZero() || got[1].Holding != 1 || got[1].Yields != 3 {
		t.Fatalf("holder row = %+v", got[1])
	}
	if err := s.ReplaceGovernorKindStates(ctx, []GovernorKindState{{Kind: "convert", Yields: 1}}, now); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GovernorKindStates(ctx); err != nil || len(got) != 1 || got[0].Kind != "convert" {
		t.Fatalf("replace kept stale rows: %+v err=%v", got, err)
	}
	for _, bad := range []GovernorKindState{{Kind: ""}, {Kind: "x", Holding: -1}, {Kind: "x", Yields: -1}, {Kind: "x", WaitingSince: time.UnixMilli(-5)}} {
		if err := s.ReplaceGovernorKindStates(ctx, []GovernorKindState{{Kind: "kept"}, bad}, now); err == nil {
			t.Fatalf("accepted invalid state %+v", bad)
		}
	}
	if got, _ := s.GovernorKindStates(ctx); len(got) != 1 || got[0].Kind != "convert" {
		t.Fatalf("refused replace wrote rows: %+v", got)
	}
}
