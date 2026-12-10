package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
)

// copyPeakScanJobKind measures one file's copy-video HLS segment peak
// (CORE-3878, #220). It is enqueued by playbackInfo when a copy decision lacks
// evidence and is never run on the playback path.
const copyPeakScanJobKind store.JobKind = "copy-peak-scan"

var copyPeakServerFilter = store.LibraryFilter{Revealed: true, AllLibraries: true}

type copyPeakScanPayload struct {
	MediaID     store.MediaID `json:"mediaId"`
	Fingerprint string        `json:"fingerprint"`
}

type copyPeakProber interface {
	ProbeCopyPeak(ctx context.Context, src string) (ffmpeg.CopyPeak, error)
}

type copyPeakStore interface {
	MediaFilesForMedia(ctx context.Context, id store.MediaID, filter store.LibraryFilter) ([]store.MediaFile, error)
	CopyPeakFactFor(ctx context.Context, fingerprint string, algorithm int) (store.CopyPeakFact, bool, error)
	PutCopyPeakFact(ctx context.Context, fact store.CopyPeakFact) error
}

// copyPeakScanHandler scans the file named by the payload. A fact is written
// only after the whole file analyzed successfully, so cancellation, malformed
// packets or a NAS read error leave nothing behind. A file replaced since the
// request (fingerprint no longer present) is a no-op: the new content gets its
// own request on its next playbackInfo.
func copyPeakScanHandler(st copyPeakStore, probe copyPeakProber, now func() time.Time) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var payload copyPeakScanPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil || payload.MediaID == "" || payload.Fingerprint == "" {
			return jobs.Result{}, errors.New("copy peak scan: invalid payload")
		}
		if _, ok, err := st.CopyPeakFactFor(ctx, payload.Fingerprint, ffmpeg.CopyPeakAlgorithmVersion); err != nil || ok {
			return jobs.Result{}, err
		}
		files, err := st.MediaFilesForMedia(ctx, payload.MediaID, copyPeakServerFilter)
		if err != nil {
			return jobs.Result{}, err
		}
		for _, file := range files {
			if file.ContentFingerprint != payload.Fingerprint {
				continue
			}
			peak, err := probe.ProbeCopyPeak(ctx, file.Path)
			if err != nil {
				return jobs.Result{}, err
			}
			return jobs.Result{}, st.PutCopyPeakFact(ctx, store.CopyPeakFact{
				ContentFingerprint: payload.Fingerprint,
				Algorithm:          peak.Algorithm,
				PeakBitsPerSecond:  peak.PeakBitsPerSecond,
				AverageBitsPerSec:  peak.AverageBitsPerSecond,
				Segments:           peak.Segments,
				Duration:           peak.Duration,
				MeasuredAt:         now(),
			})
		}
		return jobs.Result{}, nil
	}
}

// copyPeakScanRequester returns the playback hook that queues a scan. It is
// best effort: a failed enqueue only means this request keeps transcoding.
func copyPeakScanRequester(st *store.Store, wake *jobWake, logger *slog.Logger) func(context.Context, store.MediaID, string) {
	return func(ctx context.Context, mediaID store.MediaID, fingerprint string) {
		payload, err := json.Marshal(copyPeakScanPayload{MediaID: mediaID, Fingerprint: fingerprint})
		if err != nil {
			return
		}
		_, err = enqueueAndWake(ctx, st, wake, store.Job{
			Kind: copyPeakScanJobKind, Class: store.JobClassBackground, Payload: payload,
			DedupeKey: string(copyPeakScanJobKind) + ":" + strconv.Itoa(ffmpeg.CopyPeakAlgorithmVersion) + ":" + fingerprint,
		})
		if err != nil {
			logger.Warn("copy peak scan not queued", "error", err)
		}
	}
}
