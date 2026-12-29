package graph

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/conductor"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func issueJoinCodeBody(partyID string, ttlSeconds int) string {
	return fmt.Sprintf(
		`{"query":"mutation I($partyID: String!, $ttlSeconds: Int){ issueWatchPartyJoinCode(partyID:$partyID, ttlSeconds:$ttlSeconds){ partyID code expiresAtMS } }","variables":{"partyID":%q,"ttlSeconds":%d}}`,
		partyID,
		ttlSeconds,
	)
}

func joinByCodeBody(code string) string {
	return fmt.Sprintf(
		`{"query":"mutation J($code: String!, $clockOffsetMS: Int, $renderLatencyMS: Int){ joinWatchPartyByCode(code:$code, clockOffsetMS:$clockOffsetMS, renderLatencyMS:$renderLatencyMS){ partyID item positionMS presentAtMS degraded } }","variables":{"code":%q,"clockOffsetMS":0,"renderLatencyMS":0}}`,
		code,
	)
}

func revokeJoinCodeBody(partyID string) string {
	return fmt.Sprintf(
		`{"query":"mutation R($partyID: String!){ revokeWatchPartyJoinCode(partyID:$partyID){ partyID revoked } }","variables":{"partyID":%q}}`,
		partyID,
	)
}

func TestWatchPartyJoinCodeLifecycleAndRevealGraphQL(t *testing.T) {
	t.Parallel()
	base := time.Unix(1_700_000_000, 0).UTC()
	cur := base
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	h.SetConductor(conductor.NewRegistryWithClock(func() time.Time { return cur }))

	party := createParty(t, h, "media-alpha", false, authorizeViewer)

	// Non-host cannot issue a join code.
	_, errs := post(t, h, issueJoinCodeBody(party.PartyID, 0), authorizeManaged)
	if len(errs) == 0 || !strings.Contains(errs[0].Message, "not the party host") {
		t.Fatalf("non-host issueWatchPartyJoinCode errors = %#v, want host refusal", errs)
	}

	// Host issues a join code with explicit TTL.
	data, errs := post(t, h, issueJoinCodeBody(party.PartyID, 300), authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("issueWatchPartyJoinCode errors = %#v", errs)
	}
	var issued WatchPartyJoinCodeResult
	if err := json.Unmarshal(data["issueWatchPartyJoinCode"], &issued); err != nil {
		t.Fatalf("decode issueWatchPartyJoinCode: %v", err)
	}
	if issued.PartyID != party.PartyID || len(issued.Code) != conductor.JoinCodeLength {
		t.Fatalf("issued = %#v, want party %q and %d-char code", issued, party.PartyID, conductor.JoinCodeLength)
	}
	wantExp := base.Add(300 * time.Second).UnixMilli()
	if issued.ExpiresAtMS != wantExp {
		t.Fatalf("ExpiresAtMS = %d, want %d", issued.ExpiresAtMS, wantExp)
	}

	// Negative TTL is refused.
	_, errs = post(t, h, issueJoinCodeBody(party.PartyID, -10), authorizeViewer)
	if len(errs) == 0 || !strings.Contains(errs[0].Message, "non-negative") {
		t.Fatalf("negative ttl issueWatchPartyJoinCode errors = %#v", errs)
	}

	// Another profile joins with lowercase dashed formatting and triggers a roster broadcast.
	formatted := strings.ToLower(issued.Code[:3] + "-" + issued.Code[3:])
	joinData, errs := post(t, h, joinByCodeBody(formatted), authorizeManaged)
	if len(errs) != 0 {
		t.Fatalf("joinWatchPartyByCode errors = %#v", errs)
	}
	var joined AcceptWatchPartyResult
	if err := json.Unmarshal(joinData["joinWatchPartyByCode"], &joined); err != nil {
		t.Fatalf("decode joinWatchPartyByCode: %v", err)
	}
	if joined.PartyID != party.PartyID || joined.Item != "media-alpha" || joined.PresentAtMS <= 0 {
		t.Fatalf("joined = %#v, want party %q item media-alpha", joined, party.PartyID)
	}
	if rows := partySyncRows(t, st, party.PartyID, 0, store.GroupSignalRoster); len(rows) == 0 {
		t.Fatal("expected roster sync event after joinWatchPartyByCode")
	}

	// Issuing a new code rotates and invalidates the old code.
	data2, errs := post(t, h, issueJoinCodeBody(party.PartyID, 0), authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("rotate issueWatchPartyJoinCode errors = %#v", errs)
	}
	var rotated WatchPartyJoinCodeResult
	if err := json.Unmarshal(data2["issueWatchPartyJoinCode"], &rotated); err != nil {
		t.Fatalf("decode rotated code: %v", err)
	}
	if _, errs := post(t, h, joinByCodeBody(issued.Code), authorizeRevealed); len(errs) == 0 || !strings.Contains(errs[0].Message, "invalid watch party join code") {
		t.Fatalf("old rotated code join errors = %#v, want invalid code error", errs)
	}

	// Non-host cannot revoke the join code; host can.
	if _, errs := post(t, h, revokeJoinCodeBody(party.PartyID), authorizeManaged); len(errs) == 0 || !strings.Contains(errs[0].Message, "not the party host") {
		t.Fatalf("non-host revokeWatchPartyJoinCode errors = %#v, want host refusal", errs)
	}
	revData, errs := post(t, h, revokeJoinCodeBody(party.PartyID), authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("revokeWatchPartyJoinCode errors = %#v", errs)
	}
	var revoked RevokeWatchPartyJoinCodeResult
	if err := json.Unmarshal(revData["revokeWatchPartyJoinCode"], &revoked); err != nil {
		t.Fatalf("decode revokeWatchPartyJoinCode: %v", err)
	}
	if !revoked.Revoked || revoked.PartyID != party.PartyID {
		t.Fatalf("revoked = %#v, want party %q revoked=true", revoked, party.PartyID)
	}
	if _, errs := post(t, h, joinByCodeBody(rotated.Code), authorizeRevealed); len(errs) == 0 || !strings.Contains(errs[0].Message, "invalid watch party join code") {
		t.Fatalf("revoked code join errors = %#v, want invalid code error", errs)
	}

	// Expiry check: issue a short code and advance clock past TTL.
	data3, errs := post(t, h, issueJoinCodeBody(party.PartyID, 60), authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("short ttl issueWatchPartyJoinCode errors = %#v", errs)
	}
	var shortCode WatchPartyJoinCodeResult
	if err := json.Unmarshal(data3["issueWatchPartyJoinCode"], &shortCode); err != nil {
		t.Fatalf("decode shortCode: %v", err)
	}
	cur = cur.Add(61 * time.Second)
	if _, errs := post(t, h, joinByCodeBody(shortCode.Code), authorizeRevealed); len(errs) == 0 || !strings.Contains(errs[0].Message, "expired") {
		t.Fatalf("expired code join errors = %#v, want expired error", errs)
	}
}

func TestWatchPartyJoinByCodeEnforcesRevealIntersection(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0).UTC()
	st := storetest.Open(t)
	h := newConductorHandler(st, now)

	party := createParty(t, h, "media-archive", false, authorizeRevealed)
	data, errs := post(t, h, issueJoinCodeBody(party.PartyID, 0), authorizeRevealed)
	if len(errs) != 0 {
		t.Fatalf("issueWatchPartyJoinCode errors = %#v", errs)
	}
	var issued WatchPartyJoinCodeResult
	if err := json.Unmarshal(data["issueWatchPartyJoinCode"], &issued); err != nil {
		t.Fatalf("decode issueWatchPartyJoinCode: %v", err)
	}

	// Managed profile (no reveal) and unrevealed adult session are both rejected.
	if _, errs := post(t, h, joinByCodeBody(issued.Code), authorizeManaged); len(errs) == 0 || !strings.Contains(errs[0].Message, "not visible to your profile") {
		t.Fatalf("managed joinWatchPartyByCode errors = %#v, want reveal rejection", errs)
	}
	if _, errs := post(t, h, joinByCodeBody(issued.Code), authorizeViewer); len(errs) == 0 || !strings.Contains(errs[0].Message, "not visible to your profile") {
		t.Fatalf("unrevealed joinWatchPartyByCode errors = %#v, want reveal rejection", errs)
	}

	g, err := h.conductor.Party(party.PartyID)
	if err != nil {
		t.Fatalf("Party lookup: %v", err)
	}
	if got := len(g.Members()); got != 1 {
		t.Fatalf("party members = %d, want 1 (only host)", got)
	}
}
