// Package jobs runs durable Beamfall background work on top of events storage.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/beamfall/core/internal/redact"
	"github.com/beamfall/core/internal/store"
)

// redactLogError returns a copy of err.Error() with every known secret class
// replaced by [REDACTED] (see redact.Secrets). It is applied before logging and
// before storing job failure text so Console reads never receive a
// handler-embedded secret.
func redactLogError(err error) string {
	return redact.Secrets(err.Error())
}

var (
	ErrYielded    = errors.New("job yielded")
	ErrNoHandler  = errors.New("job handler not registered")
	ErrNoRunnable = store.ErrNoRunnableJob
)

type Store interface {
	ClaimNextJob(context.Context, string, []store.JobClass, time.Time) (store.Job, error)
	CompleteJob(context.Context, store.JobID, string, time.Time) error
	FailJob(context.Context, store.JobID, string, string, time.Time) error
	YieldJob(context.Context, store.JobID, string, []byte, time.Time, time.Time) error
	ResumeInterruptedJobs(context.Context, time.Time) (int, error)
	RecoverExpiredJobLeases(context.Context, time.Time) (int, error)
}

type Handler func(context.Context, store.Job) (Result, error)

type prefixHandler struct {
	prefix  string
	handler Handler
}

type Result struct {
	Checkpoint []byte
	RunAfter   time.Time
	// WaitReason, on a yield, says the job is waiting for governor admission
	// and why ("playback", "scan" or "background"); empty for a yield that is
	// not a wait, such as a batch checkpoint (CORE-4040).
	WaitReason string
	// WaitingSince is when that wait began; zero means now. A job refused
	// again carries its earlier start forward, while one preempted mid-run
	// starts a new wait.
	WaitingSince time.Time
}

// waitYielder is the optional store method that records why a yielded job is
// waiting. A Store without it yields through YieldJob and keeps no reason.
type waitYielder interface {
	YieldJobWaiting(context.Context, store.JobID, string, []byte, time.Time, time.Time, string, time.Time) error
}

type Registry struct {
	store          Store
	workerID       string
	handlers       map[store.JobKind]Handler
	prefixHandlers []prefixHandler
	logger         *slog.Logger
	// renewInterval is how often a running job's lease is renewed, and leaseTTL
	// is how long one renewal buys. They mirror the store's own lease policy;
	// tests narrow them to keep a renewal round observable.
	renewInterval time.Duration
	leaseTTL      time.Duration
	// clock measures how long a handler ran, so the writes after it carry the
	// time the work actually ended rather than the claim time. Tests replace it.
	clock func() time.Time
	// running maps each job whose handler is running in this process to its
	// stop handle, so CancelRunning can reach the handler directly.
	runningMu sync.Mutex
	running   map[store.JobID]*leaseGuard
}

func NewRegistry(st Store, workerID string) *Registry {
	return &Registry{
		store:         st,
		workerID:      workerID,
		handlers:      map[store.JobKind]Handler{},
		logger:        slog.Default(),
		renewInterval: store.JobLeaseRenewInterval,
		leaseTTL:      store.JobLeaseTTL,
		clock:         time.Now,
	}
}

// SetLogger overrides the default logger; nil restores slog.Default().
func (r *Registry) SetLogger(logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	r.logger = logger
}

func (r *Registry) Register(kind store.JobKind, handler Handler) {
	if kind == "" || handler == nil {
		return
	}
	r.handlers[kind] = handler
}

// RegisterPrefix registers a fallback handler for any job kind starting with
// prefix when no exact handler matches. Longer prefixes win.
func (r *Registry) RegisterPrefix(prefix string, handler Handler) {
	if prefix == "" || handler == nil {
		return
	}
	for i := range r.prefixHandlers {
		if r.prefixHandlers[i].prefix == prefix {
			r.prefixHandlers[i].handler = handler
			return
		}
	}
	r.prefixHandlers = append(r.prefixHandlers, prefixHandler{prefix: prefix, handler: handler})
}

func (r *Registry) lookupHandler(kind store.JobKind) Handler {
	if handler := r.handlers[kind]; handler != nil {
		return handler
	}
	var bestLen int
	var best Handler
	s := string(kind)
	for _, entry := range r.prefixHandlers {
		if strings.HasPrefix(s, entry.prefix) && len(entry.prefix) > bestLen {
			bestLen = len(entry.prefix)
			best = entry.handler
		}
	}
	return best
}

func (r *Registry) Resume(ctx context.Context, now time.Time) (int, error) {
	count, err := r.store.ResumeInterruptedJobs(ctx, now)
	if err == nil && count > 0 {
		r.logger.InfoContext(ctx, "jobs resumed after interruption", "count", count)
	}
	return count, err
}

// RecoverExpiredLeases requeues running jobs whose lease has lapsed.
func (r *Registry) RecoverExpiredLeases(ctx context.Context, now time.Time) (int, error) {
	count, err := r.store.RecoverExpiredJobLeases(ctx, now)
	if err == nil && count > 0 {
		r.logger.WarnContext(ctx, "expired job leases recovered", "count", count)
	}
	return count, err
}

// RunOne claims one runnable job at now, runs its handler and records the
// outcome. The outcome (yield, failure or completion) is stamped with now
// advanced by the time elapsed since the claim, so a handler that ran for hours
// does not leave a finished or yielded event dated at its claim (CORE-2341).
func (r *Registry) RunOne(ctx context.Context, classes []store.JobClass, now time.Time) (store.Job, error) {
	claimedAt := r.clock()
	job, err := r.store.ClaimNextJob(ctx, r.workerID, classes, now)
	if err != nil {
		return store.Job{}, err
	}
	r.logger.DebugContext(ctx, "job claimed", "id", job.ID, "kind", job.Kind)
	// Bookkeeping writes must land even when ctx is canceled mid-handler;
	// otherwise the job sits "running" until its lease expires.
	bookCtx := context.WithoutCancel(ctx)
	handler := r.lookupHandler(job.Kind)
	if handler == nil {
		r.logger.WarnContext(ctx, "job failed", "id", job.ID, "kind", job.Kind, "reason", "no handler")
		failErr := r.store.FailJob(bookCtx, job.ID, job.LeaseOwner, ErrNoHandler.Error(), r.since(now, claimedAt))
		return job, errors.Join(ErrNoHandler, failErr)
	}
	// The lease is renewed for as long as the handler runs, and the handler runs
	// under a context the renewal loop cancels the moment the lease is lost.
	leaseCtx, lease := r.startLeaseRenewal(ctx, job)
	defer lease.stop()
	untrack := r.trackRunning(job.ID, lease)
	result, err := r.runHandler(leaseCtx, handler, job)
	untrack()
	// Join the renewal goroutine before reading its verdict, so the lease state
	// this decision rests on is final rather than one tick behind.
	lease.stop()
	if lease.cancelRequested() {
		// The store already holds the job as cancelled; a yield, failure or
		// completion written now would be refused or would undo the cancel.
		r.logger.InfoContext(ctx, "job stopped after cancel", "id", job.ID, "kind", job.Kind)
		return job, nil
	}
	if lease.leaseLost() {
		r.logger.WarnContext(ctx, "job abandoned after lease loss", "id", job.ID, "kind", job.Kind)
		return job, ErrLeaseLost
	}
	finishedAt := r.since(now, claimedAt)
	// A durable job interrupted by its own context being cancelled — shutdown or
	// governor preemption arriving mid-handler — yields and resumes from its
	// checkpoint rather than being recorded as failed. The guard is
	// narrow: only a cancellation error raised while the outer ctx is itself
	// cancelled counts, so a handler's unrelated error keeps its failure semantics.
	interrupted := ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded))
	if errors.Is(err, ErrYielded) || interrupted {
		runAfter := result.RunAfter
		if runAfter.IsZero() {
			runAfter = now
		}
		if result.WaitReason != "" {
			// A refused admission repeats every retry delay; the governed
			// wrapper logs the refusal itself, rate-limited (CORE-4040).
			r.logger.DebugContext(ctx, "job waiting", "id", job.ID, "kind", job.Kind, "reason", result.WaitReason)
		} else {
			r.logger.InfoContext(ctx, "job yielded", "id", job.ID, "kind", job.Kind)
		}
		if waiting, ok := r.store.(waitYielder); ok {
			return job, waiting.YieldJobWaiting(bookCtx, job.ID, job.LeaseOwner, result.Checkpoint, runAfter, finishedAt, result.WaitReason, result.WaitingSince)
		}
		return job, r.store.YieldJob(bookCtx, job.ID, job.LeaseOwner, result.Checkpoint, runAfter, finishedAt)
	}
	if err != nil {
		redactedErr := redactLogError(err)
		r.logger.WarnContext(ctx, "job failed", "id", job.ID, "kind", job.Kind)
		r.logger.DebugContext(ctx, "job failure detail", "id", job.ID, "error", redactedErr)
		return job, r.store.FailJob(bookCtx, job.ID, job.LeaseOwner, redactedErr, finishedAt)
	}
	r.logger.InfoContext(ctx, "job completed", "id", job.ID, "kind", job.Kind)
	return job, r.store.CompleteJob(bookCtx, job.ID, job.LeaseOwner, finishedAt)
}

// since returns now advanced by the time the registry clock has moved since
// start. Callers pass the wall clock as now, so in production this is the time
// the handler finished; a caller driving a fixed now (tests, tooling) keeps its
// own timeline. A clock that steps backwards never moves the result before now.
func (r *Registry) since(now, start time.Time) time.Time {
	elapsed := r.clock().Sub(start)
	if elapsed <= 0 {
		return now
	}
	return now.Add(elapsed)
}

// runHandler converts a handler panic into a failed-job error instead of
// killing the process.
func (r *Registry) runHandler(ctx context.Context, handler Handler, job store.Job) (result Result, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("job handler panic: %v", recovered)
		}
	}()
	return handler(ctx, job)
}
