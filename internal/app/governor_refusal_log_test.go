package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// TestRefusalLogIsRateLimitedPerJob covers the CORE-4040 refusal log: a job's
// first refusal is logged with its reason, holders and waiting order; refusals
// within the interval are held back and counted; another job logs on its own.
func TestRefusalLogIsRateLimitedPerJob(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	now := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	explain := func(kind string) governor.Refusal {
		return governor.Refusal{Reason: governor.ReasonBudget, Holders: []string{"asset-catch-up"}, Waiting: []string{kind}, Position: 1}
	}
	log := newRefusalLog(slog.New(slog.NewTextHandler(&buf, nil)), explain)
	log.now = func() time.Time { return now }
	job := store.Job{ID: "job-a", Kind: "artwork-sweep"}
	log.refused(job)
	for range 19 {
		now = now.Add(time.Second)
		log.refused(job)
	}
	if got := strings.Count(buf.String(), "refused admission"); got != 1 {
		t.Fatalf("logged %d refusals within the interval, want 1:\n%s", got, buf.String())
	}
	first := buf.String()
	for _, want := range []string{"job=job-a", "kind=artwork-sweep", "reason=budget", "holders=[asset-catch-up]", "waiting=[artwork-sweep]", "position=1", "heldBack=0"} {
		if !strings.Contains(first, want) {
			t.Fatalf("refusal log %q lacks %q", first, want)
		}
	}
	log.refused(store.Job{ID: "job-b", Kind: "convert"})
	if got := strings.Count(buf.String(), "refused admission"); got != 2 {
		t.Fatalf("second job not logged on its own: %s", buf.String())
	}
	buf.Reset()
	now = now.Add(refusalLogInterval)
	log.refused(job)
	if !strings.Contains(buf.String(), "heldBack=19") {
		t.Fatalf("next refusal log %q does not count the 19 held back", buf.String())
	}
	var nilLog *refusalLog
	nilLog.refused(job) // a handler built without a logger records nothing
}

// TestRefusedAdmissionMarksResultRefused covers the governed wrapper: a
// refused admission returns ErrYielded with Refused set, so the runner tells
// it apart from a mid-run yield, and logs the refusal.
func TestRefusedAdmissionMarksResultRefused(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	g := governor.NewWithOptions(governor.Options{BackgroundCPUBudget: 1})
	ctx := context.Background()
	holder, ok := g.BeginGenerationFor(ctx, "convert")
	if !ok {
		t.Fatal("holder not admitted")
	}
	defer holder.Release()
	handler := governedGeneration(g, slog.New(slog.NewTextHandler(&buf, nil)), func(context.Context, store.Job) (jobs.Result, error) {
		t.Fatal("refused handler ran")
		return jobs.Result{}, nil
	})
	result, err := handler(ctx, store.Job{ID: "job-x", Kind: "copy-peak-scan"})
	if !errors.Is(err, jobs.ErrYielded) || !result.Refused {
		t.Fatalf("result = %+v, err = %v; want refused yield", result, err)
	}
	if !strings.Contains(buf.String(), "reason=budget") || !strings.Contains(buf.String(), "holders=[convert]") {
		t.Fatalf("refusal log = %q", buf.String())
	}
}
