package skipdetect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// SweepJobKind is the durable skip-segment detection job (ENR-7 / ADR-0048
// Decision 6). Like the asset sweep it is the lowest job class — the
// composition root gates it behind the resource governor so realtime transcode
// PREEMPTS detection — and is enqueued post-scan (debounced) by the
// same scan-completion hook that arms the asset sweep. The dedupe key keeps at
// most one detection sweep queued/running/yielded; re-arming while one is active
// is a no-op.
const SweepJobKind store.JobKind = "skip-detect-sweep"

type sweepPayload struct {
	Version int `json:"version"`
}

type sweepCheckpoint struct {
	Version   int            `json:"version"`
	LastID    string         `json:"last_id,omitempty"`
	Detected  int            `json:"detected"`
	Failed    int            `json:"failed"`
	RetryID   string         `json:"retry_id,omitempty"`
	Recovered int            `json:"recovered,omitempty"`
	Skipped   int            `json:"skipped,omitempty"`
	Unmarked  int            `json:"unmarked,omitempty"`
	Stages    map[string]int `json:"stages,omitempty"`
}

// Only expose fixed categories. Legacy failures predate stage recording.
func (c sweepCheckpoint) message() string {
	stages := c.Stages
	legacy := c.Failed - stages["lookup"] - stages["chapters"] - stages["fingerprint"] - stages["plugin"]
	return fmt.Sprintf("Detecting skip-segments · skipped %d · unmarked %d · recovered %d · failed %d "+
		"(legacy %d, lookup %d, chapters %d, fingerprint %d, plugin %d)",
		c.Skipped, c.Unmarked, c.Recovered, c.Failed, legacy, stages["lookup"], stages["chapters"], stages["fingerprint"], stages["plugin"])
}

func (s *Service) sweepItem(ctx context.Context, id store.MediaID) (ran, marked bool, err error) {
	ran, err = s.detectForMedia(ctx, id)
	if !ran || err != nil {
		return ran, false, err
	}
	markers, err := s.store.MarkersForMedia(ctx, id, serverFilter)
	if err != nil {
		return true, false, err
	}
	for _, m := range markers {
		if m.SegmentKind != "" {
			return true, true, nil
		}
	}
	return true, false, nil
}

// sweepJobBatchSize bounds expensive analyses per claim so a preempting transcode
// never waits long (ADR-0013 checkpoints). Detection is heavier per item than
// asset generation (it fingerprints siblings), so the batch is smaller.
const sweepJobBatchSize = 3

// Do not spend an entire scheduling turn on three ineligible entries in a
// mixed library. Still cap lookups, and check for preemption on every item.
const sweepLookupLimit = 96

// NewSweepJob builds the deduped background detection job. The dedupe key keeps
// a single sweep in flight; the post-scan hook re-arms it and the dedupe
// collapses repeated arms into one run.
func NewSweepJob(createdAt time.Time) (store.Job, error) {
	payload, err := json.Marshal(sweepPayload{Version: 1})
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      SweepJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(SweepJobKind),
		Payload:   payload,
		CreatedAt: createdAt,
	}, nil
}

// SweepHandler returns the job handler that runs skip-segment detection across
// every Media, checkpointing by Media ID so a preempted sweep resumes where it
// stopped. DetectForMedia no-ops on non-video Media and on any Library that has
// not opted into detection (default off), so a sweep over a server with no
// opted-in Library is cheap — it walks IDs and skips them all. Each write is
// idempotent and manual/suppression-respecting, so reruns over unchanged Media
// neither duplicate nor clobber.
func SweepHandler(source *Service) jobs.Handler {
	// Share decoder results across yielded claims, not with interactive calls.
	service := *source
	service.initSweepCaches()
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var checkpoint sweepCheckpoint
		if len(job.Checkpoint) > 0 {
			if err := json.Unmarshal(job.Checkpoint, &checkpoint); err != nil {
				return jobs.Result{}, err
			}
		}
		// A retry owns the first slot. Resume after that ID, even if it
		// disappeared between claims. Never charge an interrupted attempt.
		after, limit := checkpoint.LastID, sweepLookupLimit
		if checkpoint.RetryID != "" {
			after = checkpoint.RetryID
			limit--
		}
		ids, err := service.store.MediaIDsAfter(ctx, store.MediaID(after), limit)
		if err != nil {
			return jobs.Result{}, err
		}
		if checkpoint.RetryID != "" {
			ids = append([]store.MediaID{store.MediaID(after)}, ids...)
		}
		analyses := 0
		for _, id := range ids {
			if ctx.Err() != nil {
				break
			}
			ran, marked, err := service.sweepItem(ctx, id)
			if ctx.Err() != nil {
				break
			}
			if err != nil {
				if checkpoint.RetryID == "" {
					checkpoint.RetryID = string(id)
					break
				}
				checkpoint.Failed++
				if checkpoint.Stages == nil {
					checkpoint.Stages = make(map[string]int)
				}
				stage := "lookup"
				var failure *stageError
				if errors.As(err, &failure) {
					stage = failure.stage
				}
				checkpoint.Stages[stage]++
			} else {
				checkpoint.Detected++
				if !ran {
					checkpoint.Skipped++
				} else {
					if !marked {
						checkpoint.Unmarked++
					}
					if checkpoint.RetryID != "" {
						checkpoint.Recovered++
					}
				}
			}
			checkpoint.RetryID = ""
			checkpoint.LastID = string(id)
			if ran || err != nil {
				analyses++
				if analyses == sweepJobBatchSize {
					break
				}
			}
		}
		checkpoint.Version = 1
		data, err := json.Marshal(checkpoint)
		if err != nil {
			return jobs.Result{}, err
		}
		progress := store.JobProgress{
			Current: int64(checkpoint.Detected + checkpoint.Failed),
			Unit:    "items",
			Message: checkpoint.message(),
		}
		if err := service.store.UpdateJobCheckpoint(context.WithoutCancel(ctx), job.ID, job.LeaseOwner, data, progress, time.Now().UTC()); err != nil {
			return jobs.Result{Checkpoint: data}, err
		}
		if checkpoint.RetryID != "" || len(ids) == sweepLookupLimit || analyses == sweepJobBatchSize || ctx.Err() != nil {
			return jobs.Result{Checkpoint: data}, jobs.ErrYielded
		}
		service.spectralCache.clear()
		service.loudnessCache.clear()
		return jobs.Result{Checkpoint: data}, nil
	}
}
