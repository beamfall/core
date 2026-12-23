package offlinepack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func statFile(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestManifestAndGrantScopeDigestsDoNotEscapeHTML(t *testing.T) {
	binding := ManifestBinding{
		V: 1, Iss: "iss", Aud: OfflinePackAudience, PackID: "pack", ProfileID: "p&q",
		LibraryIDs: []string{"lib<1>"}, DeviceEnrollmentID: "dev", DeviceKeyThumbprint: "kid",
		ManifestRevision: 1, PackExpiresAt: 2,
		Items:     []ManifestItem{{MediaID: "a&b<c>d", SelectedVersion: "v", Size: 3, SHA256: digestOf([]byte("item"))}},
		WrapSuite: WrapSuite,
	}
	got, err := ManifestSHA256(binding)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte(`\u0026`)) {
		t.Fatalf("fixture must exercise HTML escaping: %s", raw)
	}
	literal := strings.NewReplacer(`\u0026`, "&", `\u003c`, "<", `\u003e`, ">").Replace(string(raw))
	sum := sha256.Sum256([]byte(literal))
	if want := base64.RawURLEncoding.EncodeToString(sum[:]); got != want {
		t.Fatalf("ManifestSHA256 = %s, want %s over the unescaped literal %s", got, want, literal)
	}
	canonical, err := canonicalJSON(binding)
	if err != nil {
		t.Fatal(err)
	}
	if string(canonical) != literal || bytes.HasSuffix(canonical, []byte("\n")) {
		t.Fatalf("canonicalJSON = %q, want %q without a trailing newline", canonical, literal)
	}

	claims := GrantClaims{V: 1, Iss: "i&j", Aud: "a<b>", PackID: "x", ProfileID: "p", LibraryIDs: []string{"l&m"}, Rights: []string{"play>"}}
	scopeLiteral := `{"v":1,"iss":"i&j","aud":"a<b>","pack_id":"x","profile_id":"p","library_ids":["l&m"],` +
		`"device_enrollment_id":"","device_key_thumbprint":"","manifest_revision":0,"manifest_sha256":"","rights":["play>"]}`
	sum = sha256.Sum256([]byte(scopeLiteral))
	if want, got := base64.RawURLEncoding.EncodeToString(sum[:]), GrantScopeSHA256(claims); got != want {
		t.Fatalf("GrantScopeSHA256 = %s, want %s over %s", got, want, scopeLiteral)
	}
}

func TestPendingRemovalSweepsPacksOfAnErasedProfile(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	ctx := context.Background()
	scope := scopeFor(t, authService, "session-default")
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	packDir := filepath.Join(svc.packRoot, string(pack.ID))
	if !statFile(filepath.Join(packDir, "0000.bfop")) {
		t.Fatal("sealed pack file is missing before the erasure")
	}
	filter := store.LibraryFilter{Revealed: true, AllLibraries: true}
	if _, err := st.DeleteMyEngagementAudited(ctx, scope.ProfileID, store.MyDataDeleteAll, "", filter, store.ActivityEntry{
		OccurredAt: time.Unix(1001, 0).UTC(), Action: store.ActivityMyDataDelete, ProfileID: scope.ProfileID, TargetType: "all",
	}, nil); err != nil {
		t.Fatalf("DeleteMyEngagementAudited: %v", err)
	}
	if _, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID); !errors.Is(err, store.ErrOfflinePackNotFound) {
		t.Fatalf("pack row survived the erasure: %v", err)
	}
	pending, err := st.PendingOfflinePackRemovals(ctx)
	if err != nil || len(pending) != 1 || pending[0] != pack.ID {
		t.Fatalf("pending removals = %v, %v; want [%s]", pending, err, pack.ID)
	}
	if !statFile(packDir) {
		t.Fatal("the store alone must not touch the pack directory")
	}
	if _, err := svc.ExpireDue(ctx); err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}
	if statFile(packDir) {
		t.Fatal("erased Profile's pack directory survived the sweep")
	}
	if pending, err := st.PendingOfflinePackRemovals(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("pending removals after the sweep = %v, %v; want none", pending, err)
	}
}

func TestOrphanPackDirsAreSweptOnlyWhenNothingOwnsThem(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	ctx := context.Background()
	svc.now = time.Now
	scope := scopeFor(t, authService, "session-default")
	mkDir := func(age time.Duration) store.OfflinePackID {
		id, err := NewPackID()
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(svc.packRoot, string(id))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "0000.bfop"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-age)
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
		return id
	}
	stale := mkDir(48 * time.Hour)
	fresh := mkDir(time.Minute)
	building := mkDir(48 * time.Hour)
	queued := mkDir(48 * time.Hour)

	payload, err := json.Marshal(BuildJobPayload{PackID: building}) // #nosec G117 -- ClientKey is an opaque dedup key, not a secret
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.TrackOfflinePackBuild(ctx, store.OfflinePackBuild{
		PackID: building, ProfileID: scope.ProfileID, DeviceID: scope.DeviceID, OwnerID: scope.OwnerID, TargetKind: TargetKindMedia,
		TargetRef: "media-alpha", Payload: payload,
	}, time.Now()); err != nil {
		t.Fatalf("TrackOfflinePackBuild: %v", err)
	}
	queuedPayload, err := json.Marshal(BuildJobPayload{ResultPackID: queued}) // #nosec G117 -- ClientKey is an opaque dedup key, not a secret
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnqueueJob(ctx, store.Job{Kind: BuildJobKind, Class: store.JobClassInteractive, Payload: queuedPayload, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}

	if _, err := svc.ExpireDue(ctx); err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}
	for name, tc := range map[string]struct {
		id   store.OfflinePackID
		kept bool
	}{
		"stale uncataloged":         {stale, false},
		"fresh uncataloged":         {fresh, true},
		"old with a build row":      {building, true},
		"old with a live build job": {queued, true},
	} {
		if got := statFile(filepath.Join(svc.packRoot, string(tc.id))); got != tc.kept {
			t.Errorf("%s: directory present = %v, want %v", name, got, tc.kept)
		}
	}
}

func TestRevokedDevicePackIsInvalidatedAndReclaimed(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	ctx := context.Background()
	scope := scopeFor(t, authService, "session-default")
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	packDir := filepath.Join(svc.packRoot, string(pack.ID))
	if err := st.RevokeDevice(ctx, scope.DeviceID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	got, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RevEnrollment != pack.RevEnrollment+1 || !packInvalidated(got) || svc.servable(got) {
		t.Fatalf("pack after device revoke: rev_enrollment %d (was %d), invalidated %v, servable %v",
			got.RevEnrollment, pack.RevEnrollment, packInvalidated(got), svc.servable(got))
	}
	token, err := svc.IssueStatus(ctx, scope, pack.ID)
	if err != nil {
		t.Fatalf("IssueStatus: %v", err)
	}
	var status StatusClaims
	if _, err := verifyCompact(token, StatusType, svc.authority.PublicKeys(), &status, statusClaimKeys); err != nil {
		t.Fatal(err)
	}
	if !status.Destroy || status.Rev.Enrollment != got.RevEnrollment {
		t.Fatalf("status = %+v, want destroy at enrollment generation %d", status, got.RevEnrollment)
	}
	if !statFile(packDir) {
		t.Fatal("pack files should remain until the sweep reclaims them")
	}
	if _, err := svc.ExpireDue(ctx); err != nil {
		t.Fatalf("ExpireDue: %v", err)
	}
	if statFile(packDir) {
		t.Fatal("invalidated pack's files survived the sweep")
	}
}

func TestDisabledProfilePackIsInvalidatedBySweep(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	ctx := context.Background()
	scope := scopeFor(t, authService, "session-default")
	pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	disabled := true
	if _, err := st.UpdateProfileSettings(ctx, scope.ProfileID, store.ProfileSettings{Disabled: &disabled}); err != nil {
		t.Fatalf("UpdateProfileSettings: %v", err)
	}
	// Sweep backstop bumps rev_profile and reclaims the files on disk.
	n, err := svc.ExpireDue(ctx)
	if err != nil || n != 1 {
		t.Fatalf("ExpireDue = %d, %v; want 1 invalidated", n, err)
	}
	got, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID)
	if err != nil {
		t.Fatal(err)
	}
	if got.RevProfile != pack.RevProfile+1 || !packInvalidated(got) || svc.servable(got) {
		t.Fatalf("rev_profile = %d (was %d), invalidated %v, servable %v", got.RevProfile, pack.RevProfile, packInvalidated(got), svc.servable(got))
	}
	token, err := svc.IssueStatus(ctx, scope, pack.ID)
	if err != nil {
		t.Fatalf("IssueStatus: %v", err)
	}
	var status StatusClaims
	if _, err := verifyCompact(token, StatusType, svc.authority.PublicKeys(), &status, statusClaimKeys); err != nil {
		t.Fatal(err)
	}
	if !status.Destroy || status.Rev.Profile != got.RevProfile {
		t.Fatalf("status = %+v, want destroy=true at profile generation %d", status, got.RevProfile)
	}
	if statFile(filepath.Join(svc.packRoot, string(pack.ID))) {
		t.Fatal("disabled Profile's pack files survived the sweep")
	}
	if n, err := svc.ExpireDue(ctx); err != nil || n != 0 {
		t.Fatalf("second ExpireDue = %d, %v; want 0", n, err)
	}
}

func TestInvalidateHelpersReclaimFilesAndEmitDestroy(t *testing.T) {
	t.Run("InvalidateDevice", func(t *testing.T) {
		svc, authService, st, _ := newFixture(t)
		ctx := context.Background()
		scope := scopeFor(t, authService, "session-default")
		pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.InvalidateDevice(ctx, scope.DeviceID); err != nil {
			t.Fatalf("InvalidateDevice: %v", err)
		}
		if statFile(filepath.Join(svc.packRoot, string(pack.ID))) {
			t.Fatal("pack dir survived InvalidateDevice")
		}
		got, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID)
		if err != nil || got.RevEnrollment != 2 {
			t.Fatalf("pack = %+v, err = %v; want rev_enrollment=2", got, err)
		}
		token, err := svc.IssueStatus(ctx, scope, pack.ID)
		if err != nil {
			t.Fatal(err)
		}
		var status StatusClaims
		if _, err := verifyCompact(token, StatusType, svc.authority.PublicKeys(), &status, statusClaimKeys); err != nil {
			t.Fatal(err)
		}
		if !status.Destroy || status.Rev.Enrollment != 2 {
			t.Fatalf("status = %+v, want destroy=true rev.enrollment=2", status)
		}
	})

	t.Run("InvalidateProfile", func(t *testing.T) {
		svc, authService, st, _ := newFixture(t)
		ctx := context.Background()
		scope := scopeFor(t, authService, "session-default")
		pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.InvalidateProfile(ctx, scope.ProfileID); err != nil {
			t.Fatalf("InvalidateProfile: %v", err)
		}
		if statFile(filepath.Join(svc.packRoot, string(pack.ID))) {
			t.Fatal("pack dir survived InvalidateProfile")
		}
		got, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID)
		if err != nil || got.RevProfile != 2 {
			t.Fatalf("pack = %+v, err = %v; want rev_profile=2", got, err)
		}
	})

	t.Run("InvalidateAllBackup", func(t *testing.T) {
		svc, authService, st, _ := newFixture(t)
		ctx := context.Background()
		scope := scopeFor(t, authService, "session-default")
		pack, err := svc.BuildPack(ctx, scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.InvalidateAllBackup(ctx); err != nil {
			t.Fatalf("InvalidateAllBackup: %v", err)
		}
		if statFile(filepath.Join(svc.packRoot, string(pack.ID))) {
			t.Fatal("pack dir survived InvalidateAllBackup")
		}
		got, err := st.OfflinePackByID(ctx, pack.ID, scope.ProfileID)
		if err != nil || got.RevBackup != 2 {
			t.Fatalf("pack = %+v, err = %v; want rev_backup=2", got, err)
		}
		token, err := svc.IssueStatus(ctx, scope, pack.ID)
		if err != nil {
			t.Fatal(err)
		}
		var status StatusClaims
		if _, err := verifyCompact(token, StatusType, svc.authority.PublicKeys(), &status, statusClaimKeys); err != nil {
			t.Fatal(err)
		}
		if !status.Destroy || status.Rev.Backup != 2 {
			t.Fatalf("status = %+v, want destroy=true rev.backup=2", status)
		}
	})
}

func TestStorageReservationsCompeteAndRelease(t *testing.T) {
	for _, q := range []StorageQuota{{Global: 20}, {PerProfile: 20}, {PerDevice: 20}, {MinFreeBytes: 80}} {
		svc, _, _, _ := newFixture(t)
		svc.SetStorageQuota(q)
		svc.freeBytes = func(string) (uint64, error) { return 100, nil }
		results := make(chan error, 2)
		builds := []*storageReservation{{profile: "a", device: "x"}, {profile: "a", device: "x"}}
		if q.PerDevice != 0 {
			builds[1].profile = "b"
		}
		if q.PerProfile != 0 {
			builds[1].device = "y"
		}
		for _, r := range builds {
			go func() { results <- svc.reserveStorage(t.Context(), r, 12, 12) }()
		}
		a, b := <-results, <-results
		if (a == nil) == (b == nil) {
			t.Fatalf("quota %+v: want one winner, got %v, %v", q, a, b)
		}
		for _, r := range builds {
			svc.releaseStorage(r)
		}
		if err := svc.reserveStorage(t.Context(), builds[0], 12, 12); err != nil {
			t.Fatalf("reservation leaked: %v", err)
		}
	}
}

func TestStorageQuotaRefusesBuildsOverEachLimit(t *testing.T) {
	for name, quota := range map[string]StorageQuota{
		"global":  {Global: 20},
		"profile": {PerProfile: 20},
		"device":  {PerDevice: 20},
	} {
		t.Run(name, func(t *testing.T) {
			svc, authService, _, _ := newFixture(t)
			svc.SetStorageQuota(quota)
			scope := scopeFor(t, authService, "session-revealed")
			// bytes-media-alpha is 17 bytes: one fits, a second does not.
			if _, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"}); err != nil {
				t.Fatalf("first build: %v", err)
			}
			_, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-archive"})
			if !errors.Is(err, ErrStorageQuota) {
				t.Fatalf("second build err = %v, want ErrStorageQuota", err)
			}
			if FailureReason(err) != FailureByteBound {
				t.Fatalf("FailureReason = %q, want %q", FailureReason(err), FailureByteBound)
			}
		})
	}
}

func TestFreeSpacePreflightFailsBeforeAnyWrite(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	svc.freeBytes = func(path string) (uint64, error) {
		if path != svc.packRoot {
			t.Errorf("free space read at %q, want the pack root", path)
		}
		return 4, nil
	}
	_, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"})
	if !errors.Is(err, ErrStorageFull) {
		t.Fatalf("BuildPack err = %v, want ErrStorageFull", err)
	}
	if entries := packRootEntries(t, svc); len(entries) != 0 {
		t.Fatalf("pack root holds %v after a refused build", entries)
	}
	svc.freeBytes = func(string) (uint64, error) { return 1000, nil }
	svc.SetStorageQuota(StorageQuota{MinFreeBytes: 990})
	if _, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"}); !errors.Is(err, ErrStorageFull) {
		t.Fatalf("build under the reserve err = %v, want ErrStorageFull", err)
	}
	svc.SetStorageQuota(StorageQuota{MinFreeBytes: 100})
	if _, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{TargetKind: TargetKindMedia, TargetRef: "media-alpha"}); err != nil {
		t.Fatalf("build with room: %v", err)
	}
}

func TestDiskFreeBytesReadsTheVolume(t *testing.T) {
	free, err := diskFreeBytes(t.TempDir())
	if err != nil || free == 0 {
		t.Fatalf("diskFreeBytes = %d, %v; want a positive count", free, err)
	}
}

func TestTranscodeStopsAtTheItemThatBreaksTheBudget(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	setFixtureClass(t, st, "media-archive", store.MediaClassVideo)
	fake := &fakeTranscoder{out: map[string][]byte{QualityMedium: bytes.Repeat([]byte("v"), 100)}}
	svc.SetTranscoder(fake.transcode)
	// Budget 80: item 0 (100 bytes) breaks the budget immediately, so item 1 must never transcode.
	svc.SetBuildByteBudget(80)
	scope := scopeFor(t, authService, "session-revealed")
	_, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha,media-archive", Quality: QualityMedium,
	})
	if !errors.Is(err, ErrBuildBudget) {
		t.Fatalf("BuildPack err = %v, want ErrBuildBudget", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("transcoder calls = %v, want build to stop after item 0 broke the budget", fake.calls)
	}
	if entries := packRootEntries(t, svc); len(entries) != 0 {
		t.Fatalf("pack root holds %v after the refused build", entries)
	}
	// Budget 150: item 0 (100) fits, item 1 (+100 = 200) breaks the cumulative budget.
	fake.calls = nil
	svc.SetBuildByteBudget(150)
	_, err = svc.BuildPack(context.Background(), scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha,media-archive", Quality: QualityMedium,
	})
	if !errors.Is(err, ErrBuildBudget) {
		t.Fatalf("cumulative BuildPack err = %v, want ErrBuildBudget", err)
	}
	if len(fake.calls) != 2 {
		t.Fatalf("transcoder calls = %v, want 2 items", fake.calls)
	}
	if entries := packRootEntries(t, svc); len(entries) != 0 {
		t.Fatalf("pack root holds %v after the refused build", entries)
	}
	var running uint64
	if err := svc.admitTranscodedItem(&running, MaxItemSize+1); !errors.Is(err, ErrItemTooLarge) {
		t.Fatalf("oversized transcode = %v, want ErrItemTooLarge", err)
	}
	if err := svc.admitTranscodedItem(&running, 100); err != nil || running != 100 {
		t.Fatalf("admit 100 = %v, running %d", err, running)
	}
	if err := svc.admitTranscodedItem(&running, 51); !errors.Is(err, ErrBuildBudget) {
		t.Fatalf("admit past the budget = %v, want ErrBuildBudget", err)
	}
}

func TestStagedTranscodeIsRemovedAsSoonAsItsItemSeals(t *testing.T) {
	svc, authService, st, _ := newFixture(t)
	setFixtureClass(t, st, "media-alpha", store.MediaClassVideo)
	setFixtureClass(t, st, "media-archive", store.MediaClassVideo)
	fake := &fakeTranscoder{out: map[string][]byte{QualityMedium: []byte("transcoded-bytes")}}
	svc.SetTranscoder(fake.transcode)
	var staged [][]string
	sealItem := svc.encryptItem
	svc.encryptItem = func(dst io.Writer, cek, manifestDigest []byte, index uint32, plaintextLen uint64, itemSHA256 []byte, plaintext io.Reader) error {
		var names []string
		matches, _ := filepath.Glob(filepath.Join(svc.packRoot, stageDirPrefix+"*", "*.src.mp4"))
		for _, m := range matches {
			names = append(names, filepath.Base(m))
		}
		staged = append(staged, names)
		return sealItem(dst, cek, manifestDigest, index, plaintextLen, itemSHA256, plaintext)
	}
	scope := scopeFor(t, authService, "session-revealed")
	if _, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha,media-archive", Quality: QualityMedium,
	}); err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	if len(staged) != 2 {
		t.Fatalf("sealed %d items, want 2", len(staged))
	}
	if len(staged[0]) != 2 {
		t.Fatalf("while sealing item 0 the staged transcodes were %v, want both", staged[0])
	}
	if len(staged[1]) != 1 || staged[1][0] != "0001.src.mp4" {
		t.Fatalf("while sealing item 1 the staged transcodes were %v, want only 0001.src.mp4 (item 0's was released)", staged[1])
	}
	if entries := packRootEntries(t, svc); len(entries) != 2 {
		t.Fatalf("pack root files after the build = %v, want the two sealed items", entries)
	}
}
