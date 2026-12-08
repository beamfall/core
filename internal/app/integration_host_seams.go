package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/jobs"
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

func hasApprovedWorkerGrant(ctx context.Context, st *store.Store, pluginID, kind string) (bool, error) {
	grants, err := st.PluginGrants(ctx, pluginID)
	if err != nil {
		return false, err
	}
	for _, g := range grants {
		if g.Kind == kind && g.Approved {
			return true, nil
		}
	}
	return false, nil
}

func pluginFileMutationJobHandler(st *store.Store, logger *slog.Logger) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		var payload pluginFileMutationPayload
		if err := json.Unmarshal(job.Payload, &payload); err != nil {
			return jobs.Result{}, fmt.Errorf("decode plugin file mutation payload: %w", err)
		}
		if payload.PluginID == "" || payload.TargetMediaID == "" {
			return jobs.Result{}, errors.New("plugin file mutation requires pluginID and targetMediaID")
		}
		active, err := st.PluginActivation(ctx, payload.PluginID)
		if err != nil {
			return jobs.Result{}, err
		}
		if !active {
			return jobs.Result{}, fmt.Errorf("%w: plugin %s deactivated", integrationhost.ErrPluginDeactivated, payload.PluginID)
		}
		granted, err := hasApprovedWorkerGrant(ctx, st, payload.PluginID, integrationhost.PermRequestFileMutation)
		if err != nil {
			return jobs.Result{}, err
		}
		if !granted {
			return jobs.Result{}, fmt.Errorf("%w: %s not approved for %s", integrationhost.ErrPermissionDenied, integrationhost.PermRequestFileMutation, payload.PluginID)
		}
		filter := store.LibraryFilter{AllLibraries: true, Revealed: false}
		media, err := st.Media(ctx, store.MediaID(payload.TargetMediaID), filter)
		if err != nil {
			return jobs.Result{}, fmt.Errorf("%w: media unavailable for file mutation", integrationhost.ErrPermissionDenied)
		}
		mediaFile, err := st.PrimaryMediaFile(ctx, media.ID, filter)
		if err != nil {
			return jobs.Result{}, fmt.Errorf("%w: media file unavailable for file mutation", integrationhost.ErrPermissionDenied)
		}
		switch payload.Op {
		case "rename":
			if _, err := st.RenameManagedPath(ctx, media.LibraryID, mediaFile.Path, payload.Detail, filter); err != nil {
				return jobs.Result{}, err
			}
		case "move":
			if _, err := st.MoveManagedPath(ctx, media.LibraryID, mediaFile.Path, payload.Detail, filter); err != nil {
				return jobs.Result{}, err
			}
		case "tag-sidecar":
			roots, err := st.LibraryRoots(ctx, media.LibraryID)
			if err != nil {
				return jobs.Result{}, err
			}
			ext := strings.TrimSpace(payload.Detail)
			if ext == "" {
				ext = ".meta.json"
			}
			if !strings.HasPrefix(ext, ".") || strings.ContainsAny(ext, `/\`) || strings.Contains(ext, "..") {
				return jobs.Result{}, errors.New("invalid sidecar extension detail")
			}
			target := mediaFile.Path + ext
			underRoot := false
			for _, root := range roots {
				rel, relErr := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
				if relErr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					underRoot = true
					break
				}
			}
			if !underRoot {
				return jobs.Result{}, errors.New("sidecar destination escapes library root")
			}
			if info, statErr := os.Lstat(target); statErr == nil && (info.Mode()&os.ModeSymlink != 0 || info.IsDir()) {
				return jobs.Result{}, errors.New("sidecar destination is not a regular file")
			}
			sidecarMeta, err := json.Marshal(struct {
				PluginID string `json:"pluginID"`
				MediaID  string `json:"mediaID"`
			}{PluginID: payload.PluginID, MediaID: string(media.ID)})
			if err != nil {
				return jobs.Result{}, err
			}
			if err := os.WriteFile(target, sidecarMeta, 0o600); err != nil {
				return jobs.Result{}, err
			}
		default:
			return jobs.Result{}, fmt.Errorf("unsupported file mutation op %q", payload.Op)
		}
		if err := st.AppendActivity(ctx, store.ActivityEntry{
			OccurredAt: time.Now().UTC(),
			Action:     store.ActivityManagedFileMove,
			TargetType: "media",
			TargetID:   string(media.ID),
			LibraryID:  media.LibraryID,
		}); err != nil && logger != nil {
			logger.Warn("failed to append file mutation activity", "error", err)
		}
		return jobs.Result{}, nil
	}
}

func pluginWorkerJobHandler(st *store.Store, runner func() integrationhost.ActionRunner, logger *slog.Logger) jobs.Handler {
	return func(ctx context.Context, job store.Job) (jobs.Result, error) {
		rest, ok := strings.CutPrefix(string(job.Kind), "plugin:")
		if !ok {
			return jobs.Result{}, fmt.Errorf("invalid plugin job kind %q", job.Kind)
		}
		pluginID, kind, ok := strings.Cut(rest, ":")
		if !ok || pluginID == "" || kind == "" {
			return jobs.Result{}, fmt.Errorf("malformed plugin job kind %q", job.Kind)
		}
		active, err := st.PluginActivation(ctx, pluginID)
		if err != nil {
			return jobs.Result{}, err
		}
		if !active {
			return jobs.Result{}, fmt.Errorf("%w: plugin %s deactivated", integrationhost.ErrPluginDeactivated, pluginID)
		}
		granted, err := hasApprovedWorkerGrant(ctx, st, pluginID, integrationhost.PermPluginJob)
		if err != nil {
			return jobs.Result{}, err
		}
		if !granted {
			return jobs.Result{}, fmt.Errorf("%w: %s not approved for %s", integrationhost.ErrPermissionDenied, integrationhost.PermPluginJob, pluginID)
		}
		r := runner()
		if r == nil {
			return jobs.Result{RunAfter: time.Now().UTC().Add(30 * time.Second)}, jobs.ErrYielded
		}
		var runErr error
		if inputRunner, ok := r.(integrationhost.ActionInputRunner); ok {
			inputs := map[string]string{}
			if len(job.Payload) > 0 {
				inputs["payload"] = string(job.Payload)
			}
			runErr = inputRunner.RunActionWithInputs(ctx, pluginID, "job:"+kind, inputs)
		} else {
			runErr = r.RunAction(ctx, pluginID, "job:"+kind)
		}
		if runErr != nil {
			if strings.Contains(runErr.Error(), "worker unavailable") {
				if logger != nil {
					logger.Debug("deferring plugin job while worker starts", "plugin", pluginID, "job_kind", kind)
				}
				return jobs.Result{RunAfter: time.Now().UTC().Add(30 * time.Second)}, jobs.ErrYielded
			}
			return jobs.Result{}, runErr
		}
		return jobs.Result{}, nil
	}
}
