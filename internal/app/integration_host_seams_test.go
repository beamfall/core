package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/causation"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestIntegrationHostPromotedMutationSeams(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	const pluginID = "ext-worker"

	deps := IntegrationHostDeps(st, secretFiles{dir: t.TempDir()}, integrationLifecycle(st))
	activeBinding := strings.Repeat("a", 64)
	grants := integrationGrantStore{
		st:              st,
		manifestBinding: activeBinding,
		declaredPermissions: []string{
			integrationhost.PermPluginJob,
			integrationhost.PermRequestIngest,
			integrationhost.PermRequestFileMutation,
		},
	}
	for _, kind := range []string{
		integrationhost.PermPluginJob,
		integrationhost.PermRequestIngest,
		integrationhost.PermRequestFileMutation,
	} {
		if err := grants.SetGrant(ctx, integrationhost.Grant{
			PluginID: pluginID, Kind: kind, Approved: true, AllLibraries: true,
		}, time.Now()); err != nil {
			t.Fatalf("set grant %s: %v", kind, err)
		}
		if integrationhost.IsHighRisk(kind) {
			if err := grants.SetGrantApprovalBinding(ctx, pluginID, kind, activeBinding); err != nil {
				t.Fatalf("set grant approval binding %s: %v", kind, err)
			}
		}
	}
	host := integrationhost.NewHost(pluginID, deps, grants, nil)

	token, err := deps.Causation.TokenFor("test-chain", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	tctx := causation.WithToken(ctx, token)

	// 1. EnqueueJob: happy path + invalid kind + oversized payload.
	jobID, err := host.EnqueueJob(tctx, "sync-metadata", []byte(`{"item":"1"}`), time.Time{})
	if err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
	storedJob, err := st.Job(ctx, jobID)
	if err != nil {
		t.Fatalf("st.Job: %v", err)
	}
	if storedJob.Kind != store.JobKind("plugin:"+pluginID+":sync-metadata") || string(storedJob.Payload) != `{"item":"1"}` {
		t.Fatalf("stored job = %+v", storedJob)
	}
	if _, err := host.EnqueueJob(tctx, "../bad", nil, time.Time{}); err == nil {
		t.Fatal("invalid job kind accepted")
	}
	if _, err := host.EnqueueJob(tctx, "sync", bytes.Repeat([]byte("x"), maxPluginJobPayloadBytes+1), time.Time{}); err == nil {
		t.Fatal("oversized job payload accepted")
	}

	// 2. RequestIngest: visible library with roots succeeds; restricted & missing fail closed.
	rootDir := t.TempDir()
	visibleLib, err := st.CreateLibrary(ctx, "Visible Lib", false, "fixture.plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, visibleLib.ID, []string{rootDir}); err != nil {
		t.Fatal(err)
	}
	if err := host.RequestIngest(tctx, visibleLib.ID); err != nil {
		t.Fatalf("RequestIngest(visible): %v", err)
	}
	queued, err := st.ListJobs(ctx, store.JobStatusQueued)
	if err != nil {
		t.Fatal(err)
	}
	foundScan := false
	for _, j := range queued {
		if j.Kind == scan.JobKind && strings.Contains(string(j.Payload), string(visibleLib.ID)) {
			foundScan = true
			break
		}
	}
	if !foundScan {
		t.Fatalf("queued jobs = %+v, want scan job for %s", queued, visibleLib.ID)
	}

	restrictedLib, err := st.CreateLibrary(ctx, "Restricted Lib", true, "fixture.plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, restrictedLib.ID, []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if err := host.RequestIngest(tctx, restrictedLib.ID); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("RequestIngest(restricted) = %v, want ErrPermissionDenied", err)
	}
	if err := host.RequestIngest(tctx, "missing-lib"); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("RequestIngest(missing) = %v, want ErrPermissionDenied", err)
	}

	// 3. RequestFileMutation: visible media + allowlisted op queues plugin.file_mutation;
	// disallowed ops, traversal, NUL, and restricted media fail closed.
	mediaPath := filepath.Join(rootDir, "clip.mkv")
	if err := os.WriteFile(mediaPath, []byte("video"), 0o600); err != nil {
		t.Fatal(err)
	}
	fp, err := store.HashMediaFileContent(mediaPath)
	if err != nil {
		t.Fatal(err)
	}
	visibleMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          visibleLib.ID,
		Path:               mediaPath,
		Title:              "Clip",
		Container:          "mkv",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := host.RequestFileMutation(tctx, integrationhost.FileMutationRequest{
		Op:            "rename",
		TargetMediaID: string(visibleMedia.ID),
		Detail:        "Clip (2026).mkv",
	}); err != nil {
		t.Fatalf("RequestFileMutation(rename): %v", err)
	}
	queued, err = st.ListJobs(ctx, store.JobStatusQueued)
	if err != nil {
		t.Fatal(err)
	}
	foundMut := false
	for _, j := range queued {
		if j.Kind != PluginFileMutationJobKind {
			continue
		}
		var p pluginFileMutationPayload
		if err := json.Unmarshal(j.Payload, &p); err == nil && p.TargetMediaID == string(visibleMedia.ID) && p.Op == "rename" && p.PluginID == pluginID {
			foundMut = true
			break
		}
	}
	if !foundMut {
		t.Fatalf("queued jobs missing %s for %s", PluginFileMutationJobKind, visibleMedia.ID)
	}

	restrictedMediaPath := filepath.Join(t.TempDir(), "secret.mkv")
	if err := os.WriteFile(restrictedMediaPath, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	rfp, err := store.HashMediaFileContent(restrictedMediaPath)
	if err != nil {
		t.Fatal(err)
	}
	restrictedMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          restrictedLib.ID,
		Path:               restrictedMediaPath,
		Title:              "Hidden",
		Container:          "mkv",
		Codec:              "h264",
		Class:              store.MediaClassVideo,
		ContentFingerprint: rfp,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := host.RequestFileMutation(tctx, integrationhost.FileMutationRequest{
		Op:            "delete",
		TargetMediaID: string(visibleMedia.ID),
	}); err == nil {
		t.Fatal("unsupported op accepted")
	}
	if err := host.RequestFileMutation(tctx, integrationhost.FileMutationRequest{
		Op:            "move",
		TargetMediaID: string(visibleMedia.ID),
		Detail:        "../escape",
	}); err == nil {
		t.Fatal("path traversal detail accepted")
	}
	if err := host.RequestFileMutation(tctx, integrationhost.FileMutationRequest{
		Op:            "move",
		TargetMediaID: string(visibleMedia.ID),
		Detail:        "bad\x00detail",
	}); err == nil {
		t.Fatal("NUL detail accepted")
	}
	if err := host.RequestFileMutation(tctx, integrationhost.FileMutationRequest{
		Op:            "rename",
		TargetMediaID: string(restrictedMedia.ID),
		Detail:        "x",
	}); !errors.Is(err, integrationhost.ErrPermissionDenied) {
		t.Fatalf("RequestFileMutation(restricted media) = %v, want ErrPermissionDenied", err)
	}
}
