package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/tools/wire-contract/contract"
)

// Playback recovery contract conformance (CORE-1353). The recovery table in
// internal/playback is the source; these tests hold the two published
// fixtures to it and run the fixture cases through a reference state machine,
// the same machine every host implements.

type recoveryFixture struct {
	Version  int    `json:"version"`
	Contract string `json:"contract"`
	Timing   struct {
		BufferingIndicatorMs int  `json:"bufferingIndicatorMs"`
		StartTimeoutSeconds  int  `json:"startTimeoutSeconds"`
		SeekTimeoutSeconds   int  `json:"seekTimeoutSeconds"`
		TimeoutsWhilePaused  bool `json:"timeoutsWhilePaused"`
	} `json:"timing"`
	Limits struct {
		TokenRefreshesPerFailure       int  `json:"tokenRefreshesPerFailure"`
		RetriesPerFailure              int  `json:"retriesPerFailure"`
		TryNextStreamBeforeRenegotiate bool `json:"tryNextStreamBeforeRenegotiate"`
		RenegotiationsPerItem          int  `json:"renegotiationsPerItem"`
		ReacquisitionsPerGeneration    int  `json:"reacquisitionsPerGeneration"`
		ReacquisitionsPerWindow        int  `json:"reacquisitionsPerWindow"`
		ReacquisitionWindowSeconds     int  `json:"reacquisitionWindowSeconds"`
	} `json:"limits"`
	Events  map[string]string `json:"events"`
	Results map[string]string `json:"results"`
	Cases   []recoveryCase    `json:"cases"`
}

type recoveryCase struct {
	Name    string          `json:"name"`
	Streams int             `json:"streams"`
	Events  []recoveryEvent `json:"events"`
	Expect  []string        `json:"expect"`
}

type recoveryEvent struct {
	Type       string `json:"type"`
	Ms         int    `json:"ms"`
	Phase      string `json:"phase"`
	Paused     bool   `json:"paused"`
	Outcome    string `json:"outcome"`
	Generation string `json:"generation"`
	AtSeconds  int    `json:"atSeconds"`
	Count      int    `json:"count"`
}

type reasonKeysFixture struct {
	Version  int    `json:"version"`
	Contract string `json:"contract"`
	Keys     []struct {
		Outcome    string `json:"outcome"`
		MessageKey string `json:"messageKey"`
		En         string `json:"en"`
	} `json:"keys"`
}

func readRecoveryFixture(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "internal", "conformance", name)) // #nosec G304 -- fixed fixture names under the repo root
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		t.Fatalf("decode %s: %v", name, err)
	}
}

func TestPlaybackRecoveryTableIsClosedAndComplete(t *testing.T) {
	actions := playback.RecoveryActions()
	seen := map[playback.Outcome]bool{}
	for _, entry := range playback.RecoveryOutcomes() {
		if entry.Outcome == "" || seen[entry.Outcome] {
			t.Fatalf("outcome %q is empty or listed twice", entry.Outcome)
		}
		seen[entry.Outcome] = true
		if !slices.Contains(actions, entry.Action) {
			t.Errorf("%s: action %q is outside the closed vocabulary", entry.Outcome, entry.Action)
		}
		if entry.MessageKey == "" {
			t.Errorf("%s: no messageKey", entry.Outcome)
		}
		if entry.Retryable == (entry.Action == playback.ActionStop || entry.Action == playback.ActionReauthenticate) {
			t.Errorf("%s: retryable=%v disagrees with action %q", entry.Outcome, entry.Retryable, entry.Action)
		}
		if entry.RetryAfterSeconds > 0 && entry.Action != playback.ActionRetry {
			t.Errorf("%s: retryAfterSeconds set on action %q", entry.Outcome, entry.Action)
		}
		if entry.Action == playback.ActionRetry && entry.RetryAfterSeconds <= 0 {
			t.Errorf("%s: retry without retryAfterSeconds", entry.Outcome)
		}
		if entry.ClientObserved && entry.ByteRouteStatus != 0 {
			t.Errorf("%s: a client-observed outcome has a byte-route status", entry.Outcome)
		}
		if s := entry.ByteRouteStatus; s != 0 && (s < 400 || s > 599) {
			t.Errorf("%s: byteRouteStatus %d is not an error status", entry.Outcome, s)
		}
	}
	if playback.RecoveryOutcomes()[0].Outcome != playback.OutcomeUnknown {
		t.Fatal("unknown must lead the table: RecoveryFor falls back to it")
	}
	if got := playback.RecoveryFor("outcome-from-the-future"); got.Outcome != playback.OutcomeUnknown {
		t.Fatalf("RecoveryFor(unlisted) = %+v, want the unknown row", got)
	}
	// Every 410 and 401 the byte routes send must name a finer outcome.
	for _, status := range []int{401, 410} {
		var outcomes []playback.Outcome
		for _, entry := range playback.RecoveryOutcomes() {
			if entry.ByteRouteStatus == status {
				outcomes = append(outcomes, entry.Outcome)
			}
		}
		if len(outcomes) < 2 {
			t.Errorf("HTTP %d carries %v; the contract splits it into finer outcomes", status, outcomes)
		}
	}
}

func TestPlaybackReasonKeysFixtureMatchesTable(t *testing.T) {
	var doc reasonKeysFixture
	readRecoveryFixture(t, "playback-reason-keys.json", &doc)
	if doc.Version != 1 {
		t.Fatalf("version = %d, want 1", doc.Version)
	}
	table := playback.RecoveryOutcomes()
	if len(doc.Keys) != len(table) {
		t.Fatalf("playback-reason-keys.json has %d rows, the recovery table %d", len(doc.Keys), len(table))
	}
	keys := map[string]bool{}
	for i, row := range doc.Keys {
		want := table[i]
		if row.Outcome != string(want.Outcome) || row.MessageKey != want.MessageKey {
			t.Errorf("row %d = %s/%s, want %s/%s (same order as the table)", i, row.Outcome, row.MessageKey, want.Outcome, want.MessageKey)
		}
		if strings.TrimSpace(row.En) == "" {
			t.Errorf("%s: no English source copy", row.Outcome)
		}
		if keys[row.MessageKey] {
			t.Errorf("messageKey %s is shared by two outcomes", row.MessageKey)
		}
		keys[row.MessageKey] = true
	}
}

func TestPlaybackRecoveryFixturesArePublished(t *testing.T) {
	for _, path := range contract.PlaybackRecoveryFixtures {
		if _, err := os.Stat(filepath.Join(repoRoot(t), filepath.FromSlash(path))); err != nil {
			t.Errorf("published fixture %s: %v", path, err)
		}
	}
}

func TestPlaybackRecoveryFixtureCases(t *testing.T) {
	var doc recoveryFixture
	readRecoveryFixture(t, "playback-recovery-v1.json", &doc)
	if doc.Version != 1 || len(doc.Cases) == 0 {
		t.Fatalf("version %d with %d cases, want version 1 with cases", doc.Version, len(doc.Cases))
	}
	covered := map[string]bool{}
	for _, c := range doc.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if len(c.Events) != len(c.Expect) {
				t.Fatalf("%d events, %d expectations", len(c.Events), len(c.Expect))
			}
			machine := newRecoveryMachine(doc, c.Streams)
			for i, event := range c.Events {
				if _, ok := doc.Events[event.Type]; !ok {
					t.Fatalf("event %d: type %q is not described in events", i, event.Type)
				}
				got := machine.handle(event)
				result, _, _ := strings.Cut(got, ":")
				if _, ok := doc.Results[result]; !ok {
					if _, ok := doc.Results[result+":<seconds>"]; !ok {
						if _, ok := doc.Results[result+":<messageKey>"]; !ok {
							t.Fatalf("event %d: result %q is not described in results", i, got)
						}
					}
				}
				covered[result] = true
				if got != c.Expect[i] {
					t.Errorf("event %d (%s %s): got %q, want %q", i, event.Type, event.Outcome, got, c.Expect[i])
				}
			}
		})
	}
	for _, action := range playback.RecoveryActions() {
		if !covered[string(action)] {
			t.Errorf("no case exercises action %q", action)
		}
	}
	if !covered["next-stream"] {
		t.Error("no case tries the next stream before renegotiating")
	}
}

// recoveryMachine is the reference client recovery state machine the
// fixture cases describe.
type recoveryMachine struct {
	doc            recoveryFixture
	streams, index int
	tokenRefreshes int
	retries        int
	renegotiations int
	generations    map[string]int
	reacquiredAt   []int
}

func newRecoveryMachine(doc recoveryFixture, streams int) *recoveryMachine {
	return &recoveryMachine{doc: doc, streams: streams, generations: map[string]int{}}
}

func (m *recoveryMachine) handle(event recoveryEvent) string {
	switch event.Type {
	case "waiting":
		if event.Ms >= m.doc.Timing.BufferingIndicatorMs {
			return "show-buffering"
		}
		return "none"
	case "timeout":
		limit := m.doc.Timing.StartTimeoutSeconds
		if event.Phase == "seek" {
			limit = m.doc.Timing.SeekTimeoutSeconds
		}
		if (event.Paused && !m.doc.Timing.TimeoutsWhilePaused) || event.Ms < limit*1000 {
			return "none"
		}
		return m.fail(recoveryEvent{Outcome: string(playback.OutcomeStallTimeout)})
	case "failure":
		return m.fail(event)
	case "playing":
		m.tokenRefreshes, m.retries = 0, 0
		return "none"
	case "streams":
		m.streams, m.index = event.Count, 0
		return "none"
	}
	return fmt.Sprintf("unhandled event %q", event.Type)
}

func (m *recoveryMachine) fail(event recoveryEvent) string {
	recovery := playback.RecoveryFor(playback.Outcome(event.Outcome))
	stop := "stop:" + recovery.MessageKey
	limits := m.doc.Limits
	switch recovery.Action {
	case playback.ActionRetry:
		if m.retries >= limits.RetriesPerFailure {
			return stop
		}
		m.retries++
		return fmt.Sprintf("retry:%d", recovery.RetryAfterSeconds)
	case playback.ActionRefreshToken:
		if m.tokenRefreshes >= limits.TokenRefreshesPerFailure {
			return stop
		}
		m.tokenRefreshes++
		return "refresh-token"
	case playback.ActionRenegotiate:
		if limits.TryNextStreamBeforeRenegotiate && m.index+1 < m.streams {
			m.index++
			return "next-stream"
		}
		if m.renegotiations >= limits.RenegotiationsPerItem {
			return stop
		}
		m.renegotiations++
		return "renegotiate"
	case playback.ActionReacquire:
		recent := 0
		for _, at := range m.reacquiredAt {
			if event.AtSeconds-at <= limits.ReacquisitionWindowSeconds {
				recent++
			}
		}
		if m.generations[event.Generation] >= limits.ReacquisitionsPerGeneration || recent >= limits.ReacquisitionsPerWindow {
			return stop
		}
		m.generations[event.Generation]++
		m.reacquiredAt = append(m.reacquiredAt, event.AtSeconds)
		return "reacquire"
	case playback.ActionReauthenticate:
		return "reauthenticate"
	}
	return stop
}

func TestPlaybackRecoveryWireContractPublishesTable(t *testing.T) {
	published := contract.Build("test").PlaybackInfo.Recovery
	if published.OutcomeHeader != playback.OutcomeHeader {
		t.Fatalf("outcomeHeader = %q", published.OutcomeHeader)
	}
	if !slices.Equal(published.Actions, playback.RecoveryActions()) {
		t.Fatalf("actions = %v", published.Actions)
	}
	if len(published.Outcomes) != len(playback.RecoveryOutcomes()) {
		t.Fatalf("published %d outcomes, table has %d", len(published.Outcomes), len(playback.RecoveryOutcomes()))
	}
}
