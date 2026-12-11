package app

import (
	"log/slog"
	"sync"
	"time"

	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/store"
)

// refusalLogInterval is the least time between two logged admission refusals
// of one job (CORE-4040). A refused job retries every generationRetryDelay, so
// logging each refusal would repeat the same line every 30 s per waiting job.
const refusalLogInterval = 10 * time.Minute

// refusalLog records why the resource governor refused a background job
// admission: the reason, the kinds holding the budget and the waiting order.
// It logs a job's first refusal at once and later ones at most once per
// interval, with how many it held back in between.
type refusalLog struct {
	logger  *slog.Logger
	explain func(kind string) governor.Refusal
	now     func() time.Time
	every   time.Duration

	mu   sync.Mutex
	jobs map[store.JobID]refusalLogMark
}

// refusalLogMark is when a job's refusal was last logged and how many
// refusals were held back since.
type refusalLogMark struct {
	at         time.Time
	suppressed int
}

func newRefusalLog(logger *slog.Logger, explain func(string) governor.Refusal) *refusalLog {
	return &refusalLog{logger: logger, explain: explain, now: time.Now, every: refusalLogInterval, jobs: map[store.JobID]refusalLogMark{}}
}

// refused records one refused admission of job. A nil log does nothing.
func (l *refusalLog) refused(job store.Job) {
	if l == nil || l.logger == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	mark, seen := l.jobs[job.ID]
	if seen && now.Sub(mark.at) < l.every {
		mark.suppressed++
		l.jobs[job.ID] = mark
		l.mu.Unlock()
		return
	}
	// A job not refused for two intervals has run or gone: forget it, so the
	// map holds only jobs that are waiting now.
	for id, m := range l.jobs {
		if now.Sub(m.at) >= 2*l.every {
			delete(l.jobs, id)
		}
	}
	l.jobs[job.ID] = refusalLogMark{at: now}
	l.mu.Unlock()
	r := l.explain(string(job.Kind))
	l.logger.Info("background job refused admission",
		"job", string(job.ID), "kind", string(job.Kind), "reason", string(r.Reason),
		"holders", r.Holders, "waiting", r.Waiting, "position", r.Position,
		"heldBack", mark.suppressed, "retryAfter", generationRetryDelay.String())
}
