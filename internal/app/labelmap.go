package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

// LabelMapJobKind runs confined local inference for one Media item and maps
// surviving labels onto the item's active plugin bundle targets.
const LabelMapJobKind store.JobKind = "ai.label_map"

// LabelMapJobPayload configures one governed ai.label_map inference job.
type LabelMapJobPayload struct {
	Version       int           `json:"version"`
	PluginID      string        `json:"plugin_id"`
	MediaID       store.MediaID `json:"media_id"`
	InputRoot     string        `json:"input_root"`
	ModelRoot     string        `json:"model_root"`
	WorkRoot      string        `json:"work_root"`
	Binary        string        `json:"binary"`
	Args          []string      `json:"args,omitempty"`
	FallbackFloor float64       `json:"fallback_floor,omitempty"`
}

// LabelInferenceRunner executes confined local model inference for one Media item.
type LabelInferenceRunner interface {
	Run(ctx context.Context, req integrationhost.LocalInferenceRequest) (integrationhost.MediaLabelResult, error)
}

// NewLabelMapJob constructs a deduped background job for ai.label_map.
func NewLabelMapJob(payload LabelMapJobPayload, createdAt time.Time) (store.Job, error) {
	payload.PluginID = strings.TrimSpace(payload.PluginID)
	payload.MediaID = store.MediaID(strings.TrimSpace(string(payload.MediaID)))
	if payload.PluginID == "" || payload.MediaID == "" {
		return store.Job{}, errors.New("labelmap: plugin_id and media_id are required")
	}
	if strings.TrimSpace(payload.InputRoot) == "" || strings.TrimSpace(payload.ModelRoot) == "" ||
		strings.TrimSpace(payload.WorkRoot) == "" || strings.TrimSpace(payload.Binary) == "" {
		return store.Job{}, errors.New("labelmap: inference roots and binary are required")
	}
	if payload.Version == 0 {
		payload.Version = 1
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return store.Job{}, err
	}
	return store.Job{
		Kind:      LabelMapJobKind,
		Class:     store.JobClassBackground,
		DedupeKey: string(LabelMapJobKind) + ":" + payload.PluginID + ":" + string(payload.MediaID),
		Payload:   raw,
		CreatedAt: createdAt,
	}, nil
}

// LabelMapHandler executes one ai.label_map job fail-closed against active
// plugin bundles and unrevealed library visibility before launching inference.
func LabelMapHandler(st *store.Store, registry *plugin.Registry, runner LabelInferenceRunner) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		if st == nil || runner == nil {
			return jobs.Result{}, errors.New("labelmap: store and inference runner are required")
		}
		var payload LabelMapJobPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return jobs.Result{}, fmt.Errorf("labelmap: decode payload: %w", err)
		}
		if payload.Version != 0 && payload.Version != 1 {
			return jobs.Result{}, fmt.Errorf("labelmap: unsupported payload version %d", payload.Version)
		}
		payload.PluginID = strings.TrimSpace(payload.PluginID)
		payload.MediaID = store.MediaID(strings.TrimSpace(string(payload.MediaID)))
		if payload.PluginID == "" || payload.MediaID == "" {
			return jobs.Result{}, errors.New("labelmap: plugin_id and media_id are required")
		}
		bundle, ok := activeBundle(registry, payload.PluginID)
		if !ok {
			return jobs.Result{}, fmt.Errorf("labelmap: plugin %q is not active", payload.PluginID)
		}
		filter := store.LibraryFilter{AllLibraries: true, Revealed: false}
		if _, err := st.Media(ctx, payload.MediaID, filter); err != nil {
			return jobs.Result{}, err
		}
		res, err := runner.Run(ctx, integrationhost.LocalInferenceRequest{
			MediaID:   string(payload.MediaID),
			InputRoot: payload.InputRoot,
			ModelRoot: payload.ModelRoot,
			WorkRoot:  payload.WorkRoot,
			Binary:    payload.Binary,
			Args:      payload.Args,
		})
		if err != nil {
			return jobs.Result{}, err
		}
		labels := make([]plugin.Label, 0, len(res.Labels))
		for _, item := range res.Labels {
			labels = append(labels, plugin.Label{Name: item.Label, Confidence: item.Confidence})
		}
		if _, err := ApplyLabelMaps(ctx, st, bundle, payload.MediaID, labels, payload.FallbackFloor, filter); err != nil {
			return jobs.Result{}, err
		}
		return jobs.Result{}, nil
	}
}

// ApplyLabelMaps resolves one plugin's AI labels and applies surviving targets
// through the existing store admission seams.
func ApplyLabelMaps(ctx context.Context, st *store.Store, bundle plugin.Bundle, mediaID store.MediaID, labels []plugin.Label, fallbackFloor float64, filter store.LibraryFilter) (plugin.LabelMapResult, error) {
	if _, err := st.Media(ctx, mediaID, filter); err != nil {
		return plugin.LabelMapResult{}, err
	}
	result := plugin.ResolveLabelMaps(bundle, labels, fallbackFloor)
	now := time.Now().UTC()
	run, err := beginLabelMapRun(ctx, st, bundle, result, now)
	if err != nil {
		return result, err
	}
	for _, target := range result.Tags {
		pending := labelMapPendingTag(bundle.ID, mediaID, labelMapTagKind(target), target.Tag, now, run.ID)
		if err := st.ProposePendingAITag(ctx, pending); err != nil {
			return result, err
		}
		if err := st.PromotePendingAITagInRun(ctx, pending.ID, run.ID, filter); err != nil {
			if labelMapPromotionAlreadySettled(err) {
				continue
			}
			return result, err
		}
	}
	for _, target := range result.Entities {
		pending := labelMapPendingTag(bundle.ID, mediaID, "entity:"+target.Kind+":"+target.Relation, labelMapEntityName(target), now, run.ID)
		if err := st.ProposePendingAITag(ctx, pending); err != nil {
			return result, err
		}
	}
	if result.Unmatched > 0 {
		err := st.RecordEnrichmentFailure(ctx, mediaID, labelMapStatusKind(bundle.ID), fmt.Sprintf("unmatched labels: %d", result.Unmatched))
		return result, err
	}
	return result, nil
}

func beginLabelMapRun(ctx context.Context, st *store.Store, bundle plugin.Bundle, result plugin.LabelMapResult, now time.Time) (store.EnrichmentRun, error) {
	if len(result.Tags)+len(result.Entities) == 0 {
		return store.EnrichmentRun{}, nil
	}
	return st.BeginEnrichmentRun(ctx, "labelmap:"+string(bundle.ID), now)
}

func labelMapStatusKind(id plugin.ID) store.EmbeddingKind {
	return store.EmbeddingKind("labelmap:" + string(id))
}

func labelMapPendingTag(bundleID plugin.ID, mediaID store.MediaID, kind, value string, now time.Time, runID string) store.PendingAITag {
	return store.PendingAITag{
		ID:         labelMapProposalID(bundleID, mediaID, kind, value),
		MediaID:    mediaID,
		TagKind:    kind,
		Value:      value,
		ProposedBy: "labelmap:" + string(bundleID),
		ProposedAt: now,
		RunID:      runID,
	}
}

func labelMapTagKind(target plugin.LabelTarget) string {
	return "tag:" + plugin.NormalizeLabelMapLabel(target.Tag)
}

func labelMapEntityName(target plugin.LabelTarget) string {
	if strings.TrimSpace(target.EntityName) != "" {
		return strings.TrimSpace(target.EntityName)
	}
	return plugin.NormalizeLabelMapLabel(target.Label)
}

func labelMapPromotionAlreadySettled(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "pending tag not found") ||
		strings.Contains(msg, "pending tag is not awaiting approval") ||
		strings.Contains(msg, "pending tag belongs to another enrichment run")
}

func labelMapProposalID(bundleID plugin.ID, mediaID store.MediaID, kind, value string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		string(bundleID),
		string(mediaID),
		kind,
		value,
	}, "\x00")))
	return "labelmap-" + hex.EncodeToString(sum[:12])
}
