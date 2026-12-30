package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/internal/store"
)

type offlinePackBuildView struct {
	ID             string  `json:"id"`
	State          string  `json:"state"`
	Progress       float64 `json:"progress"`
	TranscodeSpeed float64 `json:"transcodeSpeed"`
	FailureReason  string  `json:"failureReason"`
	ItemCount      int     `json:"itemCount"`
	ManifestToken  string  `json:"manifestToken"`
}

func listOfflinePackBuilds(t *testing.T, handler *Handler) []offlinePackBuildView {
	t.Helper()
	data, errs := post(t, handler, `{"query":"query { offlinePacks { id state progress transcodeSpeed failureReason itemCount manifestToken } }"}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("offlinePacks errors = %#v", errs)
	}
	var packs []offlinePackBuildView
	if err := json.Unmarshal(data["offlinePacks"], &packs); err != nil {
		t.Fatalf("decode offlinePacks: %v", err)
	}
	return packs
}

func offlinePackMutation(t *testing.T, handler *Handler, field, body string) (offlinePackBuildView, []graphError) {
	t.Helper()
	data, errs := post(t, handler, body, authorizeViewer)
	var view offlinePackBuildView
	if len(errs) == 0 {
		if err := json.Unmarshal(data[field], &view); err != nil {
			t.Fatalf("decode %s: %v", field, err)
		}
	}
	return view, errs
}

func queueOfflinePackBuildForTest(t *testing.T, handler *Handler) offlinePackBuildView {
	t.Helper()
	view, errs := offlinePackMutation(t, handler, "createOfflinePack",
		`{"query":"mutation { createOfflinePack { id state progress failureReason } }","variables":{"targetKind":"media","targetRef":"media-alpha","quality":"low"}}`)
	if len(errs) != 0 {
		t.Fatalf("createOfflinePack errors = %#v", errs)
	}
	return view
}

func runOfflinePackBuildJob(t *testing.T, handler *Handler) {
	t.Helper()
	if _, err := handler.jobRunner.RunOne(t.Context(), []store.JobClass{store.JobClassBackground}, time.Now().UTC()); err != nil {
		t.Fatalf("RunOne: %v", err)
	}
}

func retryOfflinePackForTest(t *testing.T, handler *Handler, id string) (offlinePackBuildView, []graphError) {
	t.Helper()
	return offlinePackMutation(t, handler, "retryOfflinePack",
		`{"query":"mutation R($id:String!){ retryOfflinePack(id:$id){ id state progress failureReason itemCount manifestToken } }","variables":{"id":"`+id+`"}}`)
}

// TestOfflinePacksListsBuildingThenReady covers CORE-1743's building and ready
// states: a queued background build is listed under its pack ID before it
// seals, and the sealed pack replaces that row once the job finishes.
func TestOfflinePacksListsBuildingThenReady(t *testing.T) {
	t.Parallel()
	handler, _ := newOfflinePackHandler(t)
	created := queueOfflinePackBuildForTest(t, handler)
	if created.State != "building" || created.Progress != 0 || created.FailureReason != "" {
		t.Fatalf("created = %+v, want building at progress 0 with no reason", created)
	}
	packs := listOfflinePackBuilds(t, handler)
	if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "building" || packs[0].ManifestToken != "" {
		t.Fatalf("offlinePacks before the job = %+v, want one building row %q without tokens", packs, created.ID)
	}
	runOfflinePackBuildJob(t, handler)
	packs = listOfflinePackBuilds(t, handler)
	if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "ready" || packs[0].Progress != 1 ||
		packs[0].ItemCount != 1 || packs[0].ManifestToken == "" {
		t.Fatalf("offlinePacks after the job = %+v, want only the ready pack %q", packs, created.ID)
	}
}

// TestOfflinePackFailedBuildRetriesIdempotently covers CORE-1743's failed
// state and retry: a build whose source vanished is listed failed with a
// closed reason code, a retry by pack ID returns it to building exactly once,
// and the retried job seals the pack under the same ID.
func TestOfflinePackFailedBuildRetriesIdempotently(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	created := queueOfflinePackBuildForTest(t, handler)
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	runOfflinePackBuildJob(t, handler)
	packs := listOfflinePackBuilds(t, handler)
	if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "failed" ||
		packs[0].FailureReason != offlinepack.FailureSourceUnavailable {
		t.Fatalf("offlinePacks after a failed job = %+v, want %q failed with %q", packs, created.ID, offlinepack.FailureSourceUnavailable)
	}

	if err := os.WriteFile(file.Path, original, 0o600); err != nil { // #nosec G703 -- test fixture path from the seeded catalog under t.TempDir()
		t.Fatal(err)
	}
	for attempt := range 2 {
		retried, errs := retryOfflinePackForTest(t, handler, created.ID)
		if len(errs) != 0 {
			t.Fatalf("retry %d errors = %#v", attempt, errs)
		}
		if retried.ID != created.ID || retried.State != "building" || retried.Progress != 0 || retried.FailureReason != "" {
			t.Fatalf("retry %d = %+v, want %q building with progress and reason cleared", attempt, retried, created.ID)
		}
	}
	queued, err := st.ListJobs(t.Context(), store.JobStatusQueued)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 {
		t.Fatalf("queued jobs after two retries = %d, want 1", len(queued))
	}
	runOfflinePackBuildJob(t, handler)
	packs = listOfflinePackBuilds(t, handler)
	if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "ready" || packs[0].FailureReason != "" {
		t.Fatalf("offlinePacks after the retried job = %+v, want %q ready", packs, created.ID)
	}
	sealed, errs := retryOfflinePackForTest(t, handler, created.ID)
	if len(errs) != 0 || sealed.State != "ready" || sealed.ID != created.ID {
		t.Fatalf("retry of a sealed pack = %+v / %#v, want the ready pack", sealed, errs)
	}
}

// TestOfflinePackRetryJoinsOperatorJobRetry pins that a pack retry and an
// operator jobRetry of the same failed build share one active job, in either
// order, so two builders never run under one pack ID.
func TestOfflinePackRetryJoinsOperatorJobRetry(t *testing.T) {
	t.Parallel()
	for _, operatorFirst := range []bool{true, false} {
		handler, st := newOfflinePackHandler(t)
		file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
		if err != nil {
			t.Fatal(err)
		}
		original, err := os.ReadFile(file.Path)
		if err != nil {
			t.Fatal(err)
		}
		created := queueOfflinePackBuildForTest(t, handler)
		if err := os.Remove(file.Path); err != nil {
			t.Fatal(err)
		}
		runOfflinePackBuildJob(t, handler)
		failed, err := st.ListJobs(t.Context(), store.JobStatusFailed)
		if err != nil || len(failed) != 1 {
			t.Fatalf("failed jobs = %d / %v, want 1", len(failed), err)
		}
		if err := os.WriteFile(file.Path, original, 0o600); err != nil { // #nosec G703 -- test fixture path from the seeded catalog under t.TempDir()
			t.Fatal(err)
		}
		operatorRetry := func() {
			if _, err := st.RetryJob(t.Context(), failed[0].ID, time.Now().UTC()); err != nil {
				t.Fatalf("RetryJob: %v", err)
			}
		}
		if operatorFirst {
			operatorRetry()
		}
		if _, errs := retryOfflinePackForTest(t, handler, created.ID); len(errs) != 0 {
			t.Fatalf("operatorFirst=%v: retryOfflinePack errors = %#v", operatorFirst, errs)
		}
		if !operatorFirst {
			operatorRetry()
		}
		queued, err := st.ListJobs(t.Context(), store.JobStatusQueued)
		if err != nil {
			t.Fatal(err)
		}
		if len(queued) != 1 {
			t.Fatalf("operatorFirst=%v: queued jobs = %d, want 1", operatorFirst, len(queued))
		}
		runOfflinePackBuildJob(t, handler)
		packs := listOfflinePackBuilds(t, handler)
		if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "ready" {
			t.Fatalf("operatorFirst=%v: offlinePacks = %+v, want %q ready", operatorFirst, packs, created.ID)
		}
	}
}

// TestOfflinePackRetryRefusesToJoinAnotherPacksJob pins that retrying a failed
// pack while a newer pack of the same selection is building does not join
// that pack's job: the retry is refused, the failed pack stays retryable, and
// it rebuilds under its own ID once the newer build finishes.
func TestOfflinePackRetryRefusesToJoinAnotherPacksJob(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	failed := queueOfflinePackBuildForTest(t, handler)
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	runOfflinePackBuildJob(t, handler)
	if err := os.WriteFile(file.Path, original, 0o600); err != nil { // #nosec G703 -- test fixture path from the seeded catalog under t.TempDir()
		t.Fatal(err)
	}
	newer := queueOfflinePackBuildForTest(t, handler)
	if newer.ID == failed.ID {
		t.Fatalf("newer build reused the failed pack ID %q", failed.ID)
	}
	if _, errs := retryOfflinePackForTest(t, handler, failed.ID); len(errs) == 0 {
		t.Fatal("retry while another pack of the same selection is building succeeded")
	}
	states := map[string]string{}
	for _, pack := range listOfflinePackBuilds(t, handler) {
		states[pack.ID] = pack.State
	}
	if states[failed.ID] != "failed" || states[newer.ID] != "building" {
		t.Fatalf("states after the refused retry = %v, want %q failed and %q building", states, failed.ID, newer.ID)
	}
	runOfflinePackBuildJob(t, handler)
	retried, errs := retryOfflinePackForTest(t, handler, failed.ID)
	if len(errs) != 0 || retried.State != "building" {
		t.Fatalf("retry after the newer build = %+v / %#v, want building", retried, errs)
	}
	runOfflinePackBuildJob(t, handler)
	for _, pack := range listOfflinePackBuilds(t, handler) {
		if pack.State != "ready" {
			t.Fatalf("pack %q = %q after both builds, want ready", pack.ID, pack.State)
		}
	}
}

// TestOfflinePackRetryAndRevokeOfUnknownOrBuildingIDs pins the edges: an ID
// with no build cannot be retried, revoking a building build cancels its job
// and removes it from the list, and revoking a failed build dismisses it.
func TestOfflinePackRetryAndRevokeOfUnknownOrBuildingIDs(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	unknown, err := offlinepack.NewPackID()
	if err != nil {
		t.Fatal(err)
	}
	if _, errs := retryOfflinePackForTest(t, handler, string(unknown)); len(errs) == 0 {
		t.Fatal("retry of an unknown pack ID succeeded")
	}
	// Subcase 1: revoking a building pack cancels its queued build job and removes it.
	created := queueOfflinePackBuildForTest(t, handler)
	revokeBody := `{"query":"mutation R($id:String!){ revokeOfflinePack(id:$id){ id state } }","variables":{"id":"` + created.ID + `"}}`
	revokedBuilding, errs := offlinePackMutation(t, handler, "revokeOfflinePack", revokeBody)
	if len(errs) != 0 || revokedBuilding.ID != created.ID || revokedBuilding.State != "revoked" {
		t.Fatalf("revoke of a building pack = %+v / %#v, want it revoked", revokedBuilding, errs)
	}
	if packs := listOfflinePackBuilds(t, handler); len(packs) != 0 {
		t.Fatalf("offlinePacks after cancelling the building pack = %+v, want none", packs)
	}
	liveJobs, err := st.ListJobs(t.Context(), store.JobStatusQueued, store.JobStatusRunning, store.JobStatusYielded)
	if err != nil {
		t.Fatal(err)
	}
	if len(liveJobs) != 0 {
		t.Fatalf("live build jobs after cancelling building pack = %d, want 0", len(liveJobs))
	}

	// Subcase 2: revoking a failed build dismisses it from the list.
	created2 := queueOfflinePackBuildForTest(t, handler)
	revokeBody2 := `{"query":"mutation R($id:String!){ revokeOfflinePack(id:$id){ id state } }","variables":{"id":"` + created2.ID + `"}}`
	file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	runOfflinePackBuildJob(t, handler)
	revoked, errs := offlinePackMutation(t, handler, "revokeOfflinePack", revokeBody2)
	if len(errs) != 0 || revoked.ID != created2.ID || revoked.State != "revoked" {
		t.Fatalf("revoke of a failed build = %+v / %#v, want it revoked", revoked, errs)
	}
	if packs := listOfflinePackBuilds(t, handler); len(packs) != 0 {
		t.Fatalf("offlinePacks after dismissing the failed build = %+v, want none", packs)
	}
}

// failedOfflinePackBuildForTest queues a build, fails it by removing its
// source file, then restores the file so a retry can succeed.
func failedOfflinePackBuildForTest(t *testing.T, handler *Handler, st *store.Store) offlinePackBuildView {
	t.Helper()
	file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	created := queueOfflinePackBuildForTest(t, handler)
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	runOfflinePackBuildJob(t, handler)
	if err := os.WriteFile(file.Path, original, 0o600); err != nil { // #nosec G703 -- test fixture path from the seeded catalog under t.TempDir()
		t.Fatal(err)
	}
	if state := offlinePackBuildState(t, handler, created.ID); state != "failed" {
		t.Fatalf("build %q = %q after its source vanished, want failed", created.ID, state)
	}
	return created
}

func offlinePackBuildState(t *testing.T, handler *Handler, id string) string {
	t.Helper()
	for _, pack := range listOfflinePackBuilds(t, handler) {
		if pack.ID == id {
			return pack.State
		}
	}
	return ""
}

// activeOfflinePackBuildJobs returns the queued, running or yielded build
// jobs whose payload names the pack ID.
func activeOfflinePackBuildJobs(t *testing.T, st *store.Store, id string) []store.Job {
	t.Helper()
	var active []store.Job
	for _, status := range []store.JobStatus{store.JobStatusQueued, store.JobStatusRunning, store.JobStatusYielded} {
		jobs, err := st.ListJobs(t.Context(), status)
		if err != nil {
			t.Fatal(err)
		}
		for _, job := range jobs {
			var payload offlinepack.BuildJobPayload
			if job.Kind == offlinepack.BuildJobKind && json.Unmarshal(job.Payload, &payload) == nil && string(payload.PackID) == id {
				active = append(active, job)
			}
		}
	}
	return active
}

// requireBuildHasWorker fails unless the pack's build row is failed (and so
// retryable) or is building with an active job for its pack ID.
func requireBuildHasWorker(t *testing.T, handler *Handler, st *store.Store, id string) {
	t.Helper()
	switch state := offlinePackBuildState(t, handler, id); state {
	case "failed":
	case "building":
		if jobs := activeOfflinePackBuildJobs(t, st, id); len(jobs) == 0 {
			t.Fatalf("build %q is building with no queued or running job", id)
		}
	default:
		t.Fatalf("build %q = %q, want failed, or building with a job", id, state)
	}
}

// cancelAfterRestartStore cancels the request after RestartOfflinePackBuild
// commits, the window CORE-1867 found stranding a building row.
type cancelAfterRestartStore struct {
	*store.Store
	cancel    context.CancelFunc
	restarted bool
}

func (s *cancelAfterRestartStore) RestartOfflinePackBuild(ctx context.Context, id store.OfflinePackID, profileID store.ProfileID, payload []byte, now time.Time) (bool, error) {
	restarted, err := s.Store.RestartOfflinePackBuild(ctx, id, profileID, payload, now)
	s.restarted = s.restarted || restarted
	if s.cancel != nil {
		s.cancel()
	}
	return restarted, err
}

// TestOfflinePackRetryCancelledAfterRestartKeepsAJob covers CORE-1867: a
// retry request cancelled after its restart commits still ends with a queued
// job for the pack, never a building row with no job.
func TestOfflinePackRetryCancelledAfterRestartKeepsAJob(t *testing.T) {
	t.Parallel()
	var wrapped *cancelAfterRestartStore
	handler, st, _, _ := newOfflinePackHandlerWith(t, func(st *store.Store) offlinepack.Store {
		wrapped = &cancelAfterRestartStore{Store: st}
		return wrapped
	})
	created := failedOfflinePackBuildForTest(t, handler, st)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wrapped.cancel = cancel
	body := `{"query":"mutation R($id:String!){ retryOfflinePack(id:$id){ id state } }","variables":{"id":"` + created.ID + `"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(body))).WithContext(ctx)
	authorizeViewer(req)
	handler.ServeHTTP(httptest.NewRecorder(), req)
	wrapped.cancel = nil
	if !wrapped.restarted {
		t.Fatal("the retry never restarted the failed build")
	}
	requireBuildHasWorker(t, handler, st, created.ID)
	if jobs := activeOfflinePackBuildJobs(t, st, created.ID); len(jobs) != 1 {
		t.Fatalf("active jobs for %q after the cancelled retry = %d, want 1", created.ID, len(jobs))
	}
	runOfflinePackBuildJob(t, handler)
	if state := offlinePackBuildState(t, handler, created.ID); state != "ready" {
		t.Fatalf("build %q after its job = %q, want ready", created.ID, state)
	}
}

func cancelJobAsOperator(t *testing.T, handler *Handler, id store.JobID) {
	t.Helper()
	body := graphPost(t, handler, authorizeManager,
		`{"query":"mutation($id:String!){ jobCancel(id:$id){ id status } }","variables":{"id":"`+string(id)+`"}}`)
	var resp struct {
		Data struct {
			JobCancel JobInfo `json:"jobCancel"`
		} `json:"data"`
		Errors []graphError `json:"errors"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode jobCancel: %v (%s)", err, body)
	}
	if len(resp.Errors) != 0 || resp.Data.JobCancel.Status != string(store.JobStatusCanceled) {
		t.Fatalf("jobCancel = %#v errors=%#v", resp.Data.JobCancel, resp.Errors)
	}
}

// TestOfflinePackOperatorCancelFailsTheBuild covers CORE-1866: an operator
// jobCancel of a queued build job lists the build failed, a retry queues a
// fresh job for it, and once that job is cancelled too the build can be
// dismissed by revoking it.
func TestOfflinePackOperatorCancelFailsTheBuild(t *testing.T) {
	t.Parallel()
	handler, st := newOfflinePackHandler(t)
	openManagerAdminSession(t, st)
	created := queueOfflinePackBuildForTest(t, handler)
	queued := activeOfflinePackBuildJobs(t, st, created.ID)
	if len(queued) != 1 {
		t.Fatalf("active jobs for %q = %d, want 1", created.ID, len(queued))
	}

	cancelJobAsOperator(t, handler, queued[0].ID)
	packs := listOfflinePackBuilds(t, handler)
	if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "failed" || packs[0].FailureReason != offlinepack.FailureBuild {
		t.Fatalf("offlinePacks after jobCancel = %+v, want %q failed with %q", packs, created.ID, offlinepack.FailureBuild)
	}

	retried, errs := retryOfflinePackForTest(t, handler, created.ID)
	if len(errs) != 0 || retried.State != "building" {
		t.Fatalf("retry after jobCancel = %+v / %#v, want building", retried, errs)
	}
	requeued := activeOfflinePackBuildJobs(t, st, created.ID)
	if len(requeued) != 1 || requeued[0].ID == queued[0].ID || requeued[0].Status != store.JobStatusQueued {
		t.Fatalf("active jobs after the retry = %+v, want one new queued job", requeued)
	}

	cancelJobAsOperator(t, handler, requeued[0].ID)
	if state := offlinePackBuildState(t, handler, created.ID); state != "failed" {
		t.Fatalf("build %q after the second jobCancel = %q, want failed", created.ID, state)
	}
	revokeBody := `{"query":"mutation R($id:String!){ revokeOfflinePack(id:$id){ id state } }","variables":{"id":"` + created.ID + `"}}`
	revoked, errs := offlinePackMutation(t, handler, "revokeOfflinePack", revokeBody)
	if len(errs) != 0 || revoked.ID != created.ID || revoked.State != "revoked" {
		t.Fatalf("revoke after jobCancel = %+v / %#v, want it revoked", revoked, errs)
	}
	if packs := listOfflinePackBuilds(t, handler); len(packs) != 0 {
		t.Fatalf("offlinePacks after dismissing = %+v, want none", packs)
	}
}

// TestOfflinePackOperatorCancelOfRunningBuildWaitsForTheWorker covers
// CORE-1866 for a job a worker holds: the build stays building, so a retry
// cannot start a second job on the same pack folder, until that worker stops.
// Only then is the build failed, and a retry queues a job that seals it.
func TestOfflinePackOperatorCancelOfRunningBuildWaitsForTheWorker(t *testing.T) {
	t.Parallel()
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	openManagerAdminSession(t, st)
	created := queueOfflinePackBuildForTest(t, handler)
	cancelledWhileRunning := false
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		if cancelledWhileRunning {
			return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
		}
		cancelledWhileRunning = true
		cancelJobAsOperator(t, handler, job.ID)
		if state := offlinePackBuildState(t, handler, created.ID); state != "building" {
			t.Errorf("build %q while its cancelled worker runs = %q, want building", created.ID, state)
		}
		if retried, errs := retryOfflinePackForTest(t, handler, created.ID); len(errs) != 0 || retried.State != "building" {
			t.Errorf("retry while the cancelled worker runs = %+v / %#v, want building", retried, errs)
		}
		if active := activeOfflinePackBuildJobs(t, st, created.ID); len(active) != 0 {
			t.Errorf("active jobs while the cancelled worker runs = %+v, want none", active)
		}
		// jobCancel stops the running handler at once (CORE-2394), not at the
		// next lease renewal.
		if ctx.Err() == nil {
			t.Error("jobCancel did not cancel the running handler's context")
		}
		return jobs.Result{}, svc.RunBuildJob(ctx, st, job)
	})
	if _, err := handler.jobRunner.RunOne(t.Context(), []store.JobClass{store.JobClassBackground}, time.Now().UTC()); err != nil {
		t.Fatalf("RunOne for the cancelled job = %v, want nil", err)
	}
	if !cancelledWhileRunning {
		t.Fatal("the build job never ran")
	}
	if state := offlinePackBuildState(t, handler, created.ID); state != "failed" {
		t.Fatalf("build %q after its cancelled worker stopped = %q, want failed", created.ID, state)
	}
	retried, errs := retryOfflinePackForTest(t, handler, created.ID)
	if len(errs) != 0 || retried.State != "building" {
		t.Fatalf("retry after the worker stopped = %+v / %#v, want building", retried, errs)
	}
	requireBuildHasWorker(t, handler, st, created.ID)
	runOfflinePackBuildJob(t, handler)
	if state := offlinePackBuildState(t, handler, created.ID); state != "ready" {
		t.Fatalf("build %q after the retried job = %q, want ready", created.ID, state)
	}
}

func TestOfflinePacksExposesLiveTranscodeProgressAndSpeed(t *testing.T) {
	t.Parallel()
	handler, st, _, svc := newOfflinePackHandlerWith(t, nil)
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	media, err := st.Media(t.Context(), "media-alpha", filter)
	if err != nil {
		t.Fatalf("Media: %v", err)
	}
	files, err := st.MediaFilesForMedia(t.Context(), "media-alpha", filter)
	if err != nil || len(files) == 0 {
		t.Fatalf("MediaFilesForMedia: %v", err)
	}
	if _, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: media.LibraryID, Path: files[0].Path, Title: media.Title,
		Container: "mkv", Codec: "hevc", Class: store.MediaClassVideo,
		ContentFingerprint: files[0].ContentFingerprint, DurationSecondsHint: 120,
	}); err != nil {
		t.Fatal(err)
	}

	entered := make(chan struct{})
	release := make(chan struct{})
	svc.SetTranscoder(func(_ context.Context, _ string, dst string, _ string, _ []store.MediaFileStream, onProgress func(offlinepack.TranscodeProgress)) error {
		if onProgress == nil {
			t.Error("expected non-nil onProgress callback")
		} else {
			onProgress(offlinepack.TranscodeProgress{OutTime: 60 * time.Second, Speed: 14.1})
		}
		close(entered)
		<-release
		return os.WriteFile(dst, []byte("transcoded-video-bytes"), 0o600)
	})

	created := queueOfflinePackBuildForTest(t, handler)
	done := make(chan error, 1)
	go func() {
		_, err := handler.jobRunner.RunOne(t.Context(), []store.JobClass{store.JobClassBackground}, time.Now().UTC())
		done <- err
	}()

	// A run that ends before the transcoder is entered reports its own error
	// instead of burning the package timeout waiting on entered.
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("RunOne returned before entering the transcoder: %v", err)
	case <-time.After(30 * time.Second):
		close(release)
		t.Fatal("transcoder was not entered within 30s")
	}
	// Release and join even if the query helper exits via t.Fatal.
	func() {
		defer func() {
			close(release)
			if err := <-done; err != nil {
				t.Errorf("RunOne: %v", err)
			}
		}()
		packs := listOfflinePackBuilds(t, handler)
		if len(packs) != 1 || packs[0].ID != created.ID || packs[0].State != "building" {
			t.Fatalf("offlinePacks while transcoding = %+v, want building %q", packs, created.ID)
		}
		if packs[0].Progress <= 0 || packs[0].Progress >= 1 || packs[0].TranscodeSpeed != 14.1 {
			t.Fatalf("live telemetry = %+v, want 0 < progress < 1 and transcodeSpeed 14.1", packs[0])
		}
	}()

	data, errs := post(t, handler, `{"query":"query { offlinePacks { id state progress transcodeSpeed } }"}`, authorizeViewer)
	if len(errs) != 0 {
		t.Fatalf("offlinePacks errors = %#v", errs)
	}
	if bytes.Contains(data["offlinePacks"], []byte(`"transcodeSpeed"`)) {
		t.Fatalf("sealed pack JSON unexpectedly includes transcodeSpeed: %s", data["offlinePacks"])
	}
	packs := listOfflinePackBuilds(t, handler)
	if len(packs) != 1 || packs[0].State != "ready" || packs[0].Progress != 1 || packs[0].TranscodeSpeed != 0 {
		t.Fatalf("offlinePacks after sealing = %+v, want ready with progress 1 and transcodeSpeed 0", packs)
	}
}

// TestOfflinePackReconcileFailsBuildsWithoutALiveJob covers the restart side of
// CORE-1866: a build left building after its running job was cancelled and the
// process stopped before the worker returned is failed at startup, while a
// build whose job is still queued is left alone.
func TestOfflinePackReconcileFailsBuildsWithoutALiveJob(t *testing.T) {
	t.Parallel()
	handler, st, _, svc := newOfflinePackHandlerWith(t, nil)
	openManagerAdminSession(t, st)
	created := queueOfflinePackBuildForTest(t, handler)
	if failed, err := svc.ReconcileBuilds(t.Context(), st); err != nil || failed != 0 {
		t.Fatalf("ReconcileBuilds with a queued job = %d, %v, want 0, nil", failed, err)
	}
	if state := offlinePackBuildState(t, handler, created.ID); state != "building" {
		t.Fatalf("build %q with a queued job after reconcile = %q, want building", created.ID, state)
	}
	queued := activeOfflinePackBuildJobs(t, st, created.ID)
	if len(queued) != 1 {
		t.Fatalf("active jobs = %+v, want one", queued)
	}
	// The store-level cancel leaves the build row as an interrupted jobCancel
	// of a running job does.
	if err := st.CancelJob(t.Context(), queued[0].ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if failed, err := svc.ReconcileBuilds(t.Context(), st); err != nil || failed != 1 {
		t.Fatalf("ReconcileBuilds with a cancelled job = %d, %v, want 1, nil", failed, err)
	}
	if state := offlinePackBuildState(t, handler, created.ID); state != "failed" {
		t.Fatalf("build %q after reconcile = %q, want failed", created.ID, state)
	}
	retried, errs := retryOfflinePackForTest(t, handler, created.ID)
	if len(errs) != 0 || retried.State != "building" {
		t.Fatalf("retry after reconcile = %+v / %#v, want building", retried, errs)
	}
	requireBuildHasWorker(t, handler, st, created.ID)
}

// TestOfflinePackRetryWhileFailedJobIsFinishing covers CORE-1865: a retry
// made after the build wrote failed but before its job turned terminal must
// not join that dying job. The retry is refused, the row stays failed, and a
// later retry queues a job that seals the pack.
func TestOfflinePackRetryWhileFailedJobIsFinishing(t *testing.T) {
	t.Parallel()
	handler, st, registry, svc := newOfflinePackHandlerWith(t, nil)
	file, err := st.PrimaryMediaFile(t.Context(), "media-alpha", store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	created := queueOfflinePackBuildForTest(t, handler)
	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}
	var windowRetry offlinePackBuildView
	var windowErrs []graphError
	retriedInWindow := false
	registry.Register(offlinepack.BuildJobKind, func(ctx context.Context, job store.Job) (jobs.Result, error) {
		_, err := svc.HandleBuildJob(ctx, job.Payload)
		if err != nil && !retriedInWindow {
			// The build row is failed now; the job is still running.
			retriedInWindow = true
			if writeErr := os.WriteFile(file.Path, original, 0o600); writeErr != nil { // #nosec G703 -- test fixture path from the seeded catalog under t.TempDir()
				t.Error(writeErr)
			}
			windowRetry, windowErrs = retryOfflinePackForTest(t, handler, created.ID)
		}
		return jobs.Result{}, err
	})
	runOfflinePackBuildJob(t, handler)
	if !retriedInWindow {
		t.Fatal("the build job did not fail, so no retry ran in the window")
	}
	if len(windowErrs) == 0 && windowRetry.State == "building" {
		t.Fatalf("retry while the failed job was finishing = %+v, want it refused rather than building", windowRetry)
	}
	requireBuildHasWorker(t, handler, st, created.ID)

	retried, errs := retryOfflinePackForTest(t, handler, created.ID)
	if len(errs) != 0 || retried.State != "building" {
		t.Fatalf("retry after the job ended = %+v / %#v, want building", retried, errs)
	}
	requireBuildHasWorker(t, handler, st, created.ID)
	runOfflinePackBuildJob(t, handler)
	if state := offlinePackBuildState(t, handler, created.ID); state != "ready" {
		t.Fatalf("build %q after the retried job = %q, want ready", created.ID, state)
	}
}

// TestOfflinePackDedupeKeySeparatesManifestParts keeps a legacy client from
// joining a parts-aware build whose manifest it would reject (ADR-0157
// Amendment A), and keeps the legacy key unchanged.
func TestOfflinePackDedupeKeySeparatesManifestParts(t *testing.T) {
	t.Parallel()
	scope := auth.Scope{ProfileID: "profile-default", DeviceID: "device-1"}
	legacy := offlinePackQueueDedupeKey(scope, "media", "media-alpha", "low", nil, false)
	if want := "profile-default\x1fmedia\x1fmedia-alpha\x1fdevice-1\x1flow\x1f"; legacy != want {
		t.Fatalf("legacy dedupe key = %q, want %q", legacy, want)
	}
	if aware := offlinePackQueueDedupeKey(scope, "media", "media-alpha", "low", nil, true); aware == legacy {
		t.Fatal("parts-aware build shares the legacy dedupe key")
	}
}

func TestOfflinePackWrapRecipientKeySeparatesHybridCapability(t *testing.T) {
	t.Parallel()
	legacy := wrapRecipientKey(offlinepack.BuildPackRequest{})
	if legacy != "" {
		t.Fatalf("legacy wrap key = %q, want empty compatibility suffix", legacy)
	}
	first := wrapRecipientKey(offlinepack.BuildPackRequest{
		WrapSuite: offlinepack.HybridWrapSuite, HybridDevicePublicKey: []byte("first"),
	})
	second := wrapRecipientKey(offlinepack.BuildPackRequest{
		WrapSuite: offlinepack.HybridWrapSuite, HybridDevicePublicKey: []byte("second"),
	})
	if first == "" || first == second {
		t.Fatalf("hybrid wrap suffixes not isolated: %q / %q", first, second)
	}
}
