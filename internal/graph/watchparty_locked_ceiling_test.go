package graph

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/conductor"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// A locked certification ceiling still lists an over-ceiling title in browse,
// but a watch party plays it for everyone, so host and join must refuse it
// (CORE-4554). feature:watch-party
func TestWatchPartyRefusesOverCeilingTitleInLockedMode(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	h.SetConductor(conductor.NewRegistryWithClock(func() time.Time { return time.Unix(1_700_000_000, 0).UTC() }))
	fx := seedStationRelatedFixture(t, st)
	ctx := context.Background()
	for id, rating := range map[store.MediaID]string{fx.trackA: "low", fx.trackB: "high"} {
		if err := st.SetMediaFields(ctx, id, []store.MediaField{{Name: "certification", Type: store.EntityFieldText, Text: rating}}); err != nil {
			t.Fatal(err)
		}
	}
	constraint := store.CertificationConstraint{PluginID: stationPluginID, Allowed: []string{"low"}, Locked: true}

	locked := defaultScope()
	locked.SessionID, locked.DeviceID = "session-locked", "device-locked"
	locked.Certification = []store.CertificationConstraint{constraint}
	open := defaultScope()
	open.ProfileID, open.SessionID, open.DeviceID = "profile-host", "session-open", "device-open"

	hostReq := func(id store.MediaID) request {
		return request{Variables: map[string]any{"content": string(id)}}
	}

	// Host: the locked session may host the in-ceiling title but not the high one.
	if _, err := h.createWatchParty(ctx, locked, hostReq(fx.trackB)); err == nil || !strings.Contains(err.Error(), "cannot host a party") {
		t.Fatalf("locked host of over-ceiling title err = %v, want refusal", err)
	}
	if _, err := h.createWatchParty(ctx, locked, hostReq(fx.trackA)); err != nil {
		t.Fatalf("locked host of in-ceiling title: %v", err)
	}

	// Join: an unrestricted host starts a party on the high title and issues a
	// code; the locked session is refused.
	info, err := h.createWatchParty(ctx, open, hostReq(fx.trackB))
	if err != nil {
		t.Fatalf("open host: %v", err)
	}
	code, err := h.issueWatchPartyJoinCode(ctx, open, request{Variables: map[string]any{"partyID": info.PartyID}})
	if err != nil {
		t.Fatalf("issue join code: %v", err)
	}
	_, err = h.joinWatchPartyByCode(ctx, locked, request{Variables: map[string]any{"code": code.Code}})
	if err == nil || !strings.Contains(err.Error(), "not visible to your profile") {
		t.Fatalf("locked join of over-ceiling party err = %v, want refusal", err)
	}
}

// Lyrics and transcript text, and share links, are content: a locked ceiling
// refuses them for an over-ceiling item just as it refuses playback (CORE-4554).
func TestLyricsAndShareLinksRefuseOverCeilingItemInLockedMode(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newStationTestHandler(t, st)
	fx := seedStationRelatedFixture(t, st)
	ctx := context.Background()
	for id, rating := range map[store.MediaID]string{fx.trackA: "low", fx.trackB: "high"} {
		if err := st.SetMediaFields(ctx, id, []store.MediaField{{Name: "certification", Type: store.EntityFieldText, Text: rating}}); err != nil {
			t.Fatal(err)
		}
	}
	locked := defaultScope()
	locked.Certification = []store.CertificationConstraint{{PluginID: stationPluginID, Allowed: []string{"low"}, Locked: true}}
	req := func(id store.MediaID) request { return request{Variables: map[string]any{"mediaID": string(id)}} }

	if _, err := h.mediaLyrics(ctx, locked, req(fx.trackA)); err != nil {
		t.Fatalf("in-ceiling lyrics: %v", err)
	}
	if _, err := h.mediaLyrics(ctx, locked, req(fx.trackB)); err == nil {
		t.Fatal("lyrics for an over-ceiling item were served in locked mode")
	}
	if _, err := h.mediaShareLinks(ctx, locked, req(fx.trackA)); err != nil {
		t.Fatalf("in-ceiling share links: %v", err)
	}
	if _, err := h.mediaShareLinks(ctx, locked, req(fx.trackB)); err == nil {
		t.Fatal("share links for an over-ceiling item were served in locked mode")
	}
}
