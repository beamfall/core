package conductor

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func TestNormalizeJoinCode(t *testing.T) {
	t.Parallel()

	got, err := NormalizeJoinCode(" ab2-cd9 ")
	if err != nil || got != "AB2CD9" {
		t.Fatalf("NormalizeJoinCode(valid) = %q, %v; want AB2CD9, nil", got, err)
	}
	for _, bad := range []string{"", "AB2CD", "AB2CD9E", "AB0CD9", "ABOCD9", "AB1CD9", "ABICD9", "AB2CD$"} {
		if _, err := NormalizeJoinCode(bad); !errors.Is(err, ErrInvalidJoinCode) {
			t.Fatalf("NormalizeJoinCode(%q) error = %v, want ErrInvalidJoinCode", bad, err)
		}
	}
}

func TestWatchPartyJoinCodeLifecycleAndReveal(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	now := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}

	r := NewRegistryWithClock(clock)
	g := r.FormParty("profile-host", "host-sess", "media-alpha", false)
	if err := r.Invite(g.ID, "host-sess", "profile-host"); err != nil {
		t.Fatalf("self-invite host: %v", err)
	}
	if err := r.Accept(g.ID, "profile-host", Member{SessionID: "host-sess"}); err != nil {
		t.Fatalf("accept host: %v", err)
	}

	// Non-host and Ambient Group cannot issue join codes.
	if _, err := r.IssueJoinCode(g.ID, "guest-sess", 0); !errors.Is(err, ErrNotHost) {
		t.Fatalf("non-host IssueJoinCode err = %v, want ErrNotHost", err)
	}
	ag := r.Form("profile-ambient")
	if _, err := r.IssueJoinCode(ag.ID, "any", 0); !errors.Is(err, ErrNotParty) {
		t.Fatalf("ambient IssueJoinCode err = %v, want ErrNotParty", err)
	}

	// TTL <= 0 uses default; TTL > Max is clamped to MaxJoinCodeTTL.
	code1, err := r.IssueJoinCode(g.ID, "host-sess", 2*time.Hour)
	if err != nil {
		t.Fatalf("IssueJoinCode(1): %v", err)
	}
	if len(code1.Code) != JoinCodeLength {
		t.Fatalf("len(code1) = %d, want %d", len(code1.Code), JoinCodeLength)
	}
	if !code1.ExpiresAt.Equal(now.Add(MaxJoinCodeTTL)) {
		t.Fatalf("ExpiresAt = %v, want %v (clamped)", code1.ExpiresAt, now.Add(MaxJoinCodeTTL))
	}

	// Reveal rule must deny unpermitted sessions without consuming or revoking the code.
	if _, err := r.JoinByCode(code1.Code, "profile-guest", Member{SessionID: "guest-sess"}, func(store.MediaID) bool {
		return false
	}); !errors.Is(err, ErrRevealDenied) {
		t.Fatalf("Reveal denied err = %v, want ErrRevealDenied", err)
	}

	// Permitted session joins cleanly with formatted lowercase hyphenated input.
	dashed := fmt.Sprintf(" %s-%s ", code1.Code[:3], code1.Code[3:])
	joinedID, err := r.JoinByCode(dashed, "profile-guest", Member{SessionID: "guest-sess"}, func(id store.MediaID) bool {
		return id == "media-alpha"
	})
	if err != nil || joinedID != g.ID {
		t.Fatalf("JoinByCode = %q, %v; want %q, nil", joinedID, err, g.ID)
	}
	if !r.SessionInWatchPartyForMedia("guest-sess", "media-alpha") {
		t.Fatal("guest-sess not admitted to watch party after JoinByCode")
	}

	// Rotating code invalidates code1 immediately.
	code2, err := r.IssueJoinCode(g.ID, "host-sess", 10*time.Minute)
	if err != nil {
		t.Fatalf("IssueJoinCode(2): %v", err)
	}
	if _, _, err := r.LookupJoinCode(code1.Code); !errors.Is(err, ErrInvalidJoinCode) {
		t.Fatalf("old rotated code lookup = %v, want ErrInvalidJoinCode", err)
	}
	if gotID, mediaID, err := r.LookupJoinCode(code2.Code); err != nil || gotID != g.ID || mediaID != "media-alpha" {
		t.Fatalf("LookupJoinCode(code2) = %q, %q, %v; want %q, media-alpha, nil", gotID, mediaID, err, g.ID)
	}

	// Expiry rejects and clears code2.
	mu.Lock()
	now = now.Add(11 * time.Minute)
	mu.Unlock()
	if _, err := r.JoinByCode(code2.Code, "profile-guest-2", Member{SessionID: "guest-2"}, nil); !errors.Is(err, ErrJoinCodeExpired) {
		t.Fatalf("expired JoinByCode err = %v, want ErrJoinCodeExpired", err)
	}
	if _, _, err := r.LookupJoinCode(code2.Code); !errors.Is(err, ErrInvalidJoinCode) {
		t.Fatalf("post-expiry lookup = %v, want ErrInvalidJoinCode", err)
	}

	// Issue code3, then revoke explicitly.
	code3, err := r.IssueJoinCode(g.ID, "host-sess", 0)
	if err != nil {
		t.Fatalf("IssueJoinCode(3): %v", err)
	}
	if err := r.RevokeJoinCode(g.ID, "guest-sess"); !errors.Is(err, ErrNotHost) {
		t.Fatalf("non-host RevokeJoinCode err = %v, want ErrNotHost", err)
	}
	if err := r.RevokeJoinCode(g.ID, "host-sess"); err != nil {
		t.Fatalf("RevokeJoinCode: %v", err)
	}
	if _, _, err := r.LookupJoinCode(code3.Code); !errors.Is(err, ErrInvalidJoinCode) {
		t.Fatalf("revoked code lookup = %v, want ErrInvalidJoinCode", err)
	}
}

func TestWatchPartyJoinCodeCleanupAndConcurrency(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	r := NewRegistryWithClock(clock)

	// EndParty purges active code.
	g1 := r.FormParty("profile-host", "host-1", "media-alpha", false)
	if err := r.Invite(g1.ID, "host-1", "profile-host"); err != nil {
		t.Fatal(err)
	}
	if err := r.Accept(g1.ID, "profile-host", Member{SessionID: "host-1"}); err != nil {
		t.Fatal(err)
	}
	code1, err := r.IssueJoinCode(g1.ID, "host-1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.EndParty(g1.ID, "host-1"); err != nil {
		t.Fatalf("EndParty: %v", err)
	}
	if _, _, err := r.LookupJoinCode(code1.Code); !errors.Is(err, ErrInvalidJoinCode) {
		t.Fatalf("post-EndParty lookup = %v, want ErrInvalidJoinCode", err)
	}

	// LeaveParty dissolution purges active code.
	g2 := r.FormParty("profile-host", "host-2", "media-alpha", false)
	if err := r.Invite(g2.ID, "host-2", "profile-host"); err != nil {
		t.Fatal(err)
	}
	if err := r.Accept(g2.ID, "profile-host", Member{SessionID: "host-2"}); err != nil {
		t.Fatal(err)
	}
	code2, err := r.IssueJoinCode(g2.ID, "host-2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.LeaveParty(g2.ID, "host-2"); err != nil {
		t.Fatalf("LeaveParty: %v", err)
	}
	if _, _, err := r.LookupJoinCode(code2.Code); !errors.Is(err, ErrInvalidJoinCode) {
		t.Fatalf("post-LeaveParty lookup = %v, want ErrInvalidJoinCode", err)
	}

	// Abandoned party reaper purges active code.
	g3 := r.FormParty("profile-host", "host-3", "media-alpha", false)
	code3, err := r.IssueJoinCode(g3.ID, "host-3", 0)
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	now = now.Add(groupFormTTL + time.Minute)
	mu.Unlock()
	r.reapAbandoned(clock())
	if _, _, err := r.LookupJoinCode(code3.Code); !errors.Is(err, ErrInvalidJoinCode) {
		t.Fatalf("post-reapAbandoned lookup = %v, want ErrInvalidJoinCode", err)
	}

	// Concurrent -race stress: issue, rotate, lookup, join, and end.
	gRace := r.FormParty("profile-host", "host-race", "media-alpha", false)
	if err := r.Invite(gRace.ID, "host-race", "profile-host"); err != nil {
		t.Fatal(err)
	}
	if err := r.Accept(gRace.ID, "profile-host", Member{SessionID: "host-race"}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var latestMu sync.Mutex
	latest := ""
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%3 == 0 {
				if jc, err := r.IssueJoinCode(gRace.ID, "host-race", 0); err == nil {
					latestMu.Lock()
					latest = jc.Code
					latestMu.Unlock()
				}
				return
			}
			latestMu.Lock()
			c := latest
			latestMu.Unlock()
			if c != "" {
				_, _, _ = r.LookupJoinCode(c)
				_, _ = r.JoinByCode(c, store.ProfileID(fmt.Sprintf("p-%d", idx)), Member{SessionID: store.SessionID(fmt.Sprintf("s-%d", idx))}, nil)
			}
		}(i)
	}
	wg.Wait()
	_, _ = r.EndParty(gRace.ID, "host-race")
}
