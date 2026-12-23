package store

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestOfflinePackDownloadGrantPersistsAcrossRestartAndCannotBeRestored(t *testing.T) {
	ctx := t.Context()
	dataDir, backupDir := migratedDataDir(t), t.TempDir()
	opts := Options{SeedDevelopmentData: true, AllowedRoots: []string{backupDir}}
	source, err := Open(ctx, dataDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = source.Close() })
	now := time.Now()
	binding := seedDownloadGrantPack(t, source, now, "media-alpha")
	hash := sha256.Sum256([]byte("synthetic grant secret"))
	libraries := []LibraryID{"library-local"}
	issueStoredDownloadGrant(t, source, hash, binding, libraries, now)
	if ok, err := source.ReserveOfflinePackDownload(ctx, hash, binding, now, 15, 20); err != nil || !ok {
		t.Fatalf("reserve before restart: %v %v", ok, err)
	}
	if complete, err := source.FinishOfflinePackDownload(ctx, hash, 5, 10, 10, 0); err != nil || complete {
		t.Fatalf("suffix completed grant: %v %v", complete, err)
	}
	snapshot, err := source.backupPlaintextForTest(ctx, backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, dataDir, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if ok, err := reopened.ReserveOfflinePackDownload(ctx, hash, binding, now, 6, 20); err != nil || ok {
		t.Fatalf("restart lost charged bytes: %v %v", ok, err)
	}
	if ok, err := reopened.ReserveOfflinePackDownload(ctx, hash, binding, now, 5, 20); err != nil || !ok {
		t.Fatalf("reserve remaining bytes: %v %v", ok, err)
	}
	if complete, err := reopened.FinishOfflinePackDownload(ctx, hash, 0, 5, 10, 0); err != nil || !complete {
		t.Fatalf("restart lost suffix coverage: %v %v", complete, err)
	}
	consumed, err := reopened.ConsumeOfflinePackDownloadGrant(ctx, hash, binding, now)
	if err != nil || !consumed {
		t.Fatalf("consume after restart = %t, %v", consumed, err)
	}

	// Preserve the authentic database checksum while understating its schema
	// version. Confirm the edited manifest still passes snapshot verification.
	raw, err := os.ReadFile(snapshot.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	var manifest backupSetManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	catalog := manifest.Databases["catalog"]
	catalog.SchemaVersion = 143 // Last catalog schema before migration 0148 added download grants.
	manifest.Databases["catalog"] = catalog
	manifest.SchemaVersions["catalog"] = catalog.SchemaVersion
	raw, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snapshot.Manifest, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyBackupManifest(ctx, snapshot.Manifest); err != nil {
		t.Fatalf("stale-schema snapshot fixture was not accepted: %v", err)
	}

	restoreDir := t.TempDir()
	if err := RestoreBackup(ctx, snapshot.Manifest, restoreDir); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(ctx, restoreDir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	consumed, err = restored.ConsumeOfflinePackDownloadGrant(ctx, hash, binding, now)
	if err != nil || consumed {
		t.Fatalf("restore revived a spent grant: consumed=%t, error=%v", consumed, err)
	}
}

// seedDownloadGrantPack freezes every supplied Media on its actual catalog
// plane. The first Media is the target, and any others are pack-wide dependencies.
func seedDownloadGrantPack(t *testing.T, st *Store, now time.Time, mediaIDs ...MediaID) OfflinePackDownloadBinding {
	t.Helper()
	items := make([]OfflinePackItem, 0, len(mediaIDs))
	for _, id := range mediaIDs {
		items = append(items, OfflinePackItem{MediaID: id})
	}
	pack, err := st.CreateOfflinePack(t.Context(), OfflinePack{
		ProfileID: "profile-default", TargetKind: "media", State: OfflinePackReady,
		DeviceEnrollmentID: "device-tv", DeviceAttested: true, ManifestRevision: 1,
	}, items, now)
	if err != nil {
		t.Fatal(err)
	}
	return OfflinePackDownloadBinding{
		OfflinePackDownloadTarget: OfflinePackDownloadTarget{PackID: pack.ID, MediaID: mediaIDs[0]},
		SessionID:                 "session-default", ProfileID: pack.ProfileID, DeviceID: "device-tv", ManifestRevision: pack.ManifestRevision,
	}
}

func issueStoredDownloadGrant(t *testing.T, st *Store, hash [sha256.Size]byte, binding OfflinePackDownloadBinding, libraries []LibraryID, now time.Time) {
	t.Helper()
	created, err := st.CreateOfflinePackDownloadGrant(t.Context(), hash, binding, libraries, now, now.Add(3*time.Minute))
	if err != nil || !created {
		t.Fatalf("create = %t, %v", created, err)
	}
}

func TestOfflinePackDownloadGrantSealInvalidatesMixedPack(t *testing.T) {
	ctx := t.Context()
	st, encryptedLibrary, _, _, encryptedMedia := openEncryptedPackLibrary(t)
	if err := st.SetSessionRevealed(ctx, "session-default", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	binding := seedDownloadGrantPack(t, st, now, "media-archive", encryptedMedia)
	libraries := []LibraryID{"library-archive", encryptedLibrary}
	hash := sha256.Sum256([]byte("mixed pack"))
	issueStoredDownloadGrant(t, st, hash, binding, libraries, now)
	unaffected := seedDownloadGrantPack(t, st, now, "media-archive")
	unaffectedHash := sha256.Sum256([]byte("plain pack"))
	issueStoredDownloadGrant(t, st, unaffectedHash, unaffected, []LibraryID{"library-archive"}, now)

	// Simulate the authorization read, then complete the Seal before the
	// consuming writer runs, while that request holds its old binding.
	authorized, err := st.OfflinePackDownloadGrantBinding(ctx, hash, binding.OfflinePackDownloadTarget, now)
	if err != nil || authorized != binding {
		t.Fatalf("pre-seal binding = %+v, %v", authorized, err)
	}
	cipher := copyEncryptedLibraryDBCipher{}
	if err := st.SealEncryptedLibraryDB(ctx, encryptedLibrary, cipher); err != nil {
		t.Fatal(err)
	}
	consumed, err := st.ConsumeOfflinePackDownloadGrant(ctx, hash, authorized, now)
	if err != nil || consumed {
		t.Fatalf("stale authorization after seal: consumed=%t, error=%v", consumed, err)
	}
	afterSeal, err := st.OfflinePackDownloadGrantBinding(ctx, hash, binding.OfflinePackDownloadTarget, now)
	if err != nil || afterSeal.SessionID != "" {
		t.Fatalf("seal must delete the grant: %+v, %v", afterSeal, err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, encryptedLibrary, cipher); err != nil {
		t.Fatal(err)
	}
	consumed, err = st.ConsumeOfflinePackDownloadGrant(ctx, hash, authorized, now)
	if err != nil || consumed {
		t.Fatalf("seal followed by unseal revived the grant: consumed=%t, error=%v", consumed, err)
	}
	consumed, err = st.ConsumeOfflinePackDownloadGrant(ctx, unaffectedHash, unaffected, now)
	if err != nil || !consumed {
		t.Fatalf("seal affected an unrelated pack: consumed=%t, error=%v", consumed, err)
	}
	issueStoredDownloadGrant(t, st, hash, binding, libraries, now)
}

func TestOfflinePackDownloadGrantIssueChecksCurrentMemberRestrictions(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	if err := st.UpdateLibraryRestricted(ctx, "library-archive", false); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	binding := seedDownloadGrantPack(t, st, now, "media-alpha", "media-archive")
	libraries := []LibraryID{"library-local", "library-archive"}
	hash := sha256.Sum256([]byte("grant with a newly restricted member"))
	if err := st.SetSessionRevealed(ctx, binding.SessionID, false); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateLibraryRestricted(ctx, "library-archive", true); err != nil {
		t.Fatal(err)
	}
	// The store receives the same inputs even if the caller read the pack
	// while the member Library was unrestricted.
	created, err := st.CreateOfflinePackDownloadGrant(ctx, hash, binding, libraries, now, now.Add(3*time.Minute))
	if err != nil || created {
		t.Fatalf("issue without Reveal = %t, %v", created, err)
	}
	if err := st.SetSessionRevealed(ctx, binding.SessionID, true); err != nil {
		t.Fatal(err)
	}
	issueStoredDownloadGrant(t, st, hash, binding, libraries, now)
	for _, revealed := range []bool{false, true} {
		if err := st.SetSessionRevealed(ctx, binding.SessionID, revealed); err != nil {
			t.Fatal(err)
		}
		stored, err := st.OfflinePackDownloadGrantBinding(ctx, hash, binding.OfflinePackDownloadTarget, now)
		if err != nil || stored.SessionID != "" {
			t.Fatalf("grant with Reveal=%t after relock = %+v, %v", revealed, stored, err)
		}
	}
}

func TestOfflinePackDownloadGrantConsumeChecksClosedPlane(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	now := time.Now()
	binding := seedDownloadGrantPack(t, st, now, "media-alpha")
	hash := sha256.Sum256([]byte("catalog member became protected"))
	issueStoredDownloadGrant(t, st, hash, binding, []LibraryID{"library-local"}, now)
	// A catalog change can mark a Library encrypted before its plane registers.
	// The row is still present, so only the atomic seal check can refuse it.
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	if current, err := st.OfflinePackDownloadGrantBinding(ctx, hash, binding.OfflinePackDownloadTarget, now); err != nil || current != binding {
		t.Fatalf("expected an outstanding grant for the closed plane: %+v, %v", current, err)
	}
	consumed, err := st.ConsumeOfflinePackDownloadGrant(ctx, hash, binding, now)
	if err != nil || consumed {
		t.Fatalf("closed plane: consumed=%t, error=%v", consumed, err)
	}
}

func TestOfflinePackDownloadGrantConsumeMatchesFrozenPart(t *testing.T) {
	st := openSeeded(t)
	now := time.Now()
	binding := seedDownloadGrantPack(t, st, now, "media-alpha", "media-archive")
	if err := st.SetSessionRevealed(t.Context(), binding.SessionID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(t.Context(), `
		INSERT INTO offline_pack_item (pack_id, media_id, part_ordinal) VALUES (?, ?, 1)
	`, binding.PackID, binding.MediaID); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("part 0 grant"))
	issueStoredDownloadGrant(t, st, hash, binding, []LibraryID{"library-local", "library-archive"}, now)
	for _, target := range []OfflinePackDownloadTarget{
		{PackID: binding.PackID, MediaID: "media-archive"},
		{PackID: binding.PackID, MediaID: binding.MediaID, PartOrdinal: 1},
	} {
		wrong := binding
		wrong.OfflinePackDownloadTarget = target
		consumed, err := st.ConsumeOfflinePackDownloadGrant(t.Context(), hash, wrong, now)
		if err != nil || consumed {
			t.Fatalf("target %+v: consumed=%t, error=%v", target, consumed, err)
		}
	}
	consumed, err := st.ConsumeOfflinePackDownloadGrant(t.Context(), hash, binding, now)
	if err != nil || !consumed {
		t.Fatalf("wrong target burned intended grant: consumed=%t, error=%v", consumed, err)
	}
}

func TestOfflinePackDownloadGrantOutstandingCap(t *testing.T) {
	ctx := t.Context()
	st := openSeeded(t)
	now := time.Now()
	binding := seedDownloadGrantPack(t, st, now, "media-alpha")
	libraries := []LibraryID{"library-local"}
	expires := now.Add(3 * time.Minute)

	// All contenders use the same Session and a different secret.
	const contenders = offlinePackDownloadGrantLimit + 8
	var wg sync.WaitGroup
	results := make(chan error, contenders)
	for i := range contenders {
		wg.Go(func() {
			hash := sha256.Sum256([]byte(strconv.Itoa(i)))
			created, err := st.CreateOfflinePackDownloadGrant(ctx, hash, binding, libraries, now, expires)
			if err == nil && !created {
				err = errors.New("grant neither created nor throttled")
			}
			results <- err
		})
	}
	wg.Wait()
	close(results)
	var created, throttled int
	for err := range results {
		switch {
		case err == nil:
			created++
		case errors.Is(err, ErrOfflinePackDownloadThrottled):
			throttled++
		default:
			t.Fatal(err)
		}
	}
	if created != offlinePackDownloadGrantLimit || throttled != contenders-offlinePackDownloadGrantLimit {
		t.Fatalf("created %d, throttled %d", created, throttled)
	}
	issueStoredDownloadGrant(t, st, sha256.Sum256([]byte("after expiry")), binding, libraries, expires)
}
