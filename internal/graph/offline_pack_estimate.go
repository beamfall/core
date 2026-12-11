package graph

import (
	"context"
	"errors"
	"math"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/offlinepack"
)

// OfflinePackEstimateInfo answers offlinePackEstimate (CORE-4173): the size a
// download of a target would have at each offered quality, the number of
// Media a build would pack and their total duration, for the client's
// pre-download estimate sheet. It reads only; nothing is queued or written.
type OfflinePackEstimateInfo struct {
	TargetKind      string                           `json:"targetKind"`
	TargetRef       string                           `json:"targetRef"`
	ItemCount       int                              `json:"itemCount"`
	DurationSeconds int                              `json:"durationSeconds"`
	Qualities       []OfflinePackQualityEstimateInfo `json:"qualities"`
}

// OfflinePackQualityEstimateInfo is one quality's estimate. Bytes is the
// estimated pack size, Kbps the average rate over the pack's duration (0 when
// no item records a duration), and WillTranscode whether any item would be
// transcoded at this quality. VideoKbps and AudioKbps are the quality's
// transcode preset (the video ceiling and the audio rate), 0 for Original.
// Original is the summed source sizes and never transcodes.
type OfflinePackQualityEstimateInfo struct {
	Quality       string `json:"quality"`
	Bytes         int64  `json:"bytes"`
	Kbps          int    `json:"kbps"`
	VideoKbps     int    `json:"videoKbps"`
	AudioKbps     int    `json:"audioKbps"`
	WillTranscode bool   `json:"willTranscode"`
}

// offlinePackEstimate resolves (targetKind, targetRef) exactly as
// createOfflinePack would, under the caller's Library filter, and estimates
// its size per quality. Hidden or sealed Media are left out as a build leaves
// them out; a target with no visible Media and an unknown kind are refused.
func (h *Handler) offlinePackEstimate(ctx context.Context, scope auth.Scope, req request) (OfflinePackEstimateInfo, error) {
	if h.offlinePacks == nil {
		return OfflinePackEstimateInfo{}, clientError("offline packs unavailable")
	}
	kind := trimmedVariable(req, "targetKind")
	if kind == "" {
		return OfflinePackEstimateInfo{}, clientError("targetKind is required")
	}
	ref := stringVar(req, "targetRef")
	estimate, err := h.offlinePacks.Estimate(ctx, scope, offlinepack.BuildPackRequest{
		TargetKind:       kind,
		TargetRef:        ref,
		SelectedVersions: selectedVersionsFromVariables(req),
	})
	switch {
	case errors.Is(err, offlinepack.ErrUnknownTargetKind):
		return OfflinePackEstimateInfo{}, clientError("unknown offline pack target kind")
	case errors.Is(err, offlinepack.ErrEmptyTarget):
		return OfflinePackEstimateInfo{}, clientError("offline pack target has no available media")
	case err != nil:
		return OfflinePackEstimateInfo{}, err
	}
	out := OfflinePackEstimateInfo{
		TargetKind: kind, TargetRef: ref, ItemCount: estimate.ItemCount, DurationSeconds: estimate.DurationSeconds,
		Qualities: make([]OfflinePackQualityEstimateInfo, 0, len(estimate.Qualities)),
	}
	for _, quality := range estimate.Qualities {
		if quality.Bytes > math.MaxInt64 {
			return OfflinePackEstimateInfo{}, errors.New("offline pack estimate overflows")
		}
		out.Qualities = append(out.Qualities, OfflinePackQualityEstimateInfo{
			Quality: quality.Quality, Bytes: int64(quality.Bytes), Kbps: quality.Kbps,
			VideoKbps: quality.VideoKbps, AudioKbps: quality.AudioKbps, WillTranscode: quality.WillTranscode,
		})
	}
	return out, nil
}
