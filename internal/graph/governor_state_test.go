package graph

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// kindStateGovernor is a GovernorStatusProvider that also reports per-kind
// admission state.
type kindStateGovernor struct {
	recordingGovernor
	states []governor.KindState
}

func (g kindStateGovernor) KindStates() []governor.KindState { return g.states }

const governorStateQuery = `{"query":"query { governorState { available kinds { kind state holding yields waitingPosition waitingSince reason } } }"}`

func decodeGovernorState(t *testing.T, body []byte) (GovernorStateInfo, []graphError) {
	t.Helper()
	var resp struct {
		Data struct {
			GovernorState GovernorStateInfo `json:"governorState"`
		} `json:"data"`
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	return resp.Data.GovernorState, resp.Errors
}

// TestGovernorStateOverGraphQL covers the CORE-4040 read-only field: an admin
// reads each kind's running/waiting state, yield count, waiting position,
// since-time and reason.
func TestGovernorStateOverGraphQL(t *testing.T) {
	t.Parallel()
	// feature:resource-governor
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	since := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	handler.SetGovernor(kindStateGovernor{states: []governor.KindState{
		{Kind: "artwork-sweep", WaitingSince: since, Yields: 4, Position: 1, Reason: governor.ReasonBudget},
		{Kind: "asset-catch-up", Holding: 1, Yields: 2},
		{Kind: "convert"},
	}})
	openManagerAdminSession(t, st)
	got, errs := decodeGovernorState(t, graphPost(t, handler, authorizeManager, governorStateQuery))
	if len(errs) != 0 {
		t.Fatalf("errors = %#v", errs)
	}
	if !got.Available || len(got.Kinds) != 3 {
		t.Fatalf("governorState = %#v", got)
	}
	waiting, running, idle := got.Kinds[0], got.Kinds[1], got.Kinds[2]
	if waiting.State != "waiting" || waiting.Yields != 4 || waiting.WaitingPosition != 1 ||
		waiting.WaitingSince == nil || *waiting.WaitingSince != "2026-12-11T09:00:00Z" || waiting.Reason == nil || *waiting.Reason != "budget" {
		t.Fatalf("waiting kind = %#v", waiting)
	}
	if running.State != "running" || running.Holding != 1 || running.WaitingSince != nil || running.Reason != nil {
		t.Fatalf("running kind = %#v", running)
	}
	if idle.State != "idle" || idle.WaitingPosition != 0 {
		t.Fatalf("idle kind = %#v", idle)
	}
}

// TestGovernorStateRequiresAdmin covers the admin gate: a non-admin session
// is refused, and a server without a per-kind governor reports unavailable.
func TestGovernorStateRequiresAdmin(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	handler.SetGovernor(kindStateGovernor{})
	_, errs := decodeGovernorState(t, graphPost(t, handler, authorizeManager, governorStateQuery))
	if len(errs) != 1 || errs[0].Message != "admin session required" {
		t.Fatalf("non-admin errors = %#v, want admin session required", errs)
	}
	plain := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	got, errs := decodeGovernorState(t, graphPost(t, plain, authorizeManager, governorStateQuery))
	if len(errs) != 0 || got.Available || got.Kinds == nil || len(got.Kinds) != 0 {
		t.Fatalf("no-governor state = %#v errors = %#v", got, errs)
	}
}

// TestJobAttemptsExcludeYields covers the CORE-4040 attempt count: a job
// refused once and claimed again shows one attempt, not two.
func TestJobAttemptsExcludeYields(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	ctx := context.Background()
	now := time.Unix(100, 0).UTC()
	if _, err := st.EnqueueJob(ctx, store.Job{ID: "job-yield", Kind: "artwork-sweep", Class: store.JobClassBackground, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	claimed, err := st.ClaimNextJob(ctx, "worker", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.YieldJob(ctx, claimed.ID, claimed.LeaseOwner, nil, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimNextJob(ctx, "worker", nil, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Data struct {
			Job JobInfo `json:"job"`
		} `json:"data"`
	}
	body := graphPost(t, handler, authorizeManager, `{"query":"query Job($id: String!) { job(id: $id) { id attempts } }","variables":{"id":"job-yield"}}`)
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	if resp.Data.Job.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (yield excluded): %s", resp.Data.Job.Attempts, body)
	}
}
