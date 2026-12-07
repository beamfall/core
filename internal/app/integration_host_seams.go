package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/store"
)

// PluginFileMutationJobKind is the background job kind queued when an
// Integration Worker requests an audited file mutation through Host API.
const PluginFileMutationJobKind store.JobKind = "plugin.file_mutation"

const (
	maxPluginJobPayloadBytes         = 64 * 1024
	maxPluginFileMutationDetailBytes = 1024
)

var pluginJobKindRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type integrationJobEnqueuer struct {
	st *store.Store
}

func (e integrationJobEnqueuer) EnqueuePluginJob(ctx context.Context, pluginID, kind string, payload []byte, runAfter time.Time) (store.JobID, error) {
	if e.st == nil {
		return "", errors.New("integrationhost: job store unavailable")
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return "", errors.New("integrationhost: plugin id required for job")
	}
	if !pluginJobKindRe.MatchString(kind) {
		return "", fmt.Errorf("integrationhost: invalid plugin job kind %q", kind)
	}
	if len(payload) > maxPluginJobPayloadBytes {
		return "", fmt.Errorf("integrationhost: plugin job payload exceeds %d bytes", maxPluginJobPayloadBytes)
	}
	now := time.Now().UTC()
	if runAfter.IsZero() {
		runAfter = now
	}
	created, err := e.st.EnqueueJob(ctx, store.Job{
		Kind:      store.JobKind("plugin:" + pluginID + ":" + kind),
		Class:     store.JobClassBackground,
		Payload:   bytes.Clone(payload),
		CreatedAt: now,
		RunAfter:  runAfter.UTC(),
	})
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

type integrationIngestRequester struct {
	st *store.Store
}

func (r integrationIngestRequester) RequestIngest(ctx context.Context, pluginID string, libraryID store.LibraryID) error {
	if r.st == nil {
		return errors.New("integrationhost: ingest store unavailable")
	}
	if strings.TrimSpace(pluginID) == "" || strings.TrimSpace(string(libraryID)) == "" {
		return errors.New("integrationhost: plugin id and library id required for ingest")
	}
	// Fail closed on missing or restricted Libraries (Revealed stays false).
	visible, err := r.st.Libraries(ctx, store.LibraryFilter{AllowedIDs: []store.LibraryID{libraryID}})
	if err != nil {
		return err
	}
	found := false
	for _, lib := range visible {
		if lib.ID == libraryID {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w: library %q unavailable for ingest", integrationhost.ErrPermissionDenied, libraryID)
	}
	roots, err := r.st.LibraryRoots(ctx, libraryID)
	if err != nil {
		return err
	}
	if len(roots) == 0 {
		return fmt.Errorf("integrationhost: library %q has no roots", libraryID)
	}
	now := time.Now().UTC()
	for _, root := range roots {
		job, err := newScanJob(libraryID, root, now)
		if err != nil {
			return err
		}
		if _, err := r.st.EnqueueJob(ctx, job); err != nil {
			return err
		}
	}
	return nil
}

type integrationFileMutationRequester struct {
	st *store.Store
}

type pluginFileMutationPayload struct {
	PluginID      string `json:"pluginID"`
	Op            string `json:"op"`
	TargetMediaID string `json:"targetMediaID"`
	Detail        string `json:"detail,omitempty"`
}

func (r integrationFileMutationRequester) RequestFileMutation(ctx context.Context, pluginID string, req integrationhost.FileMutationRequest) error {
	if r.st == nil {
		return errors.New("integrationhost: file mutation store unavailable")
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		return errors.New("integrationhost: plugin id required for file mutation")
	}
	switch req.Op {
	case "rename", "move", "tag-sidecar":
	default:
		return fmt.Errorf("integrationhost: unsupported file mutation op %q", req.Op)
	}
	mediaID := store.MediaID(strings.TrimSpace(req.TargetMediaID))
	if mediaID == "" {
		return errors.New("integrationhost: target media id required for file mutation")
	}
	if len(req.Detail) > maxPluginFileMutationDetailBytes ||
		strings.ContainsRune(req.Detail, 0) ||
		strings.Contains(req.Detail, "..") {
		return errors.New("integrationhost: invalid file mutation detail")
	}
	// Verify Media exists and is visible under an unrevealed filter.
	if _, err := r.st.Media(ctx, mediaID, store.LibraryFilter{AllLibraries: true}); err != nil {
		return fmt.Errorf("%w: target media unavailable", integrationhost.ErrPermissionDenied)
	}
	raw, err := json.Marshal(pluginFileMutationPayload{
		PluginID:      pluginID,
		Op:            req.Op,
		TargetMediaID: string(mediaID),
		Detail:        req.Detail,
	})
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	_, err = r.st.EnqueueJob(ctx, store.Job{
		Kind:      PluginFileMutationJobKind,
		Class:     store.JobClassBackground,
		Payload:   raw,
		CreatedAt: now,
		RunAfter:  now,
	})
	return err
}
