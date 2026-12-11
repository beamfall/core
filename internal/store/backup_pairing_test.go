package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// openBackupPairingStore opens a store whose library-local is a custodial
// encrypted backup target.
func openBackupPairingStore(t *testing.T) (*Store, LibraryID) {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	libraryID := LibraryID("library-local")
	if err := st.SetLibraryBacking(ctx, libraryID, true, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, wrappingEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("UnsealEncryptedLibraryDB: %v", err)
	}
	return st, libraryID
}

// uploadLivePart ingests one half of a Live Photo: a still when role is
// empty, the motion clip when role is PartRoleMotion.
func uploadLivePart(t *testing.T, st *Store, library LibraryID, body, key, role string) BackupIngestResult {
	t.Helper()
	req := BackupIngestRequest{
		LibraryID:   library,
		ProfileID:   "profile-default",
		Title:       "IMG_0001",
		Container:   "heic",
		Class:       MediaClassImage,
		SizeBytes:   int64(len(body)),
		ModTime:     time.Now().UTC(),
		Filter:      LibraryFilter{AllowedIDs: []LibraryID{library}, Revealed: true},
		Encryptor:   wrappingEncryptedLibraryDBCipher{},
		PlainReader: bytes.NewReader([]byte(body)),
		PairingKey:  key,
		PartRole:    role,
	}
	if role == PartRoleMotion {
		req.Container, req.Codec, req.Class = "mov", "hevc", ""
	}
	result, err := st.BackupIngest(context.Background(), req)
	if err != nil {
		t.Fatalf("BackupIngest(%q, %q): %v", key, role, err)
	}
	return result
}

// livePhotoParts returns id's files as fingerprint -> "ordinal/role".
func livePhotoParts(t *testing.T, st *Store, id MediaID) map[string]string {
	t.Helper()
	files, err := st.MediaFilesForMedia(context.Background(), id, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{}
	for _, f := range files {
		parts[f.ContentFingerprint] = fmt.Sprintf("%d/%s", f.PartOrdinal, f.PartRole)
	}
	return parts
}

func assertLivePhoto(t *testing.T, st *Store, id MediaID, still, motion BackupIngestResult) {
	t.Helper()
	parts := livePhotoParts(t, st, id)
	if len(parts) != 2 || parts[still.Fingerprint] != "0/" || parts[motion.Fingerprint] != "1/motion" {
		t.Fatalf("Media %s parts = %v, want still at 0 and motion at 1", id, parts)
	}
	media, err := st.Media(context.Background(), id, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if media.Class != MediaClassImage {
		t.Fatalf("paired Media class = %q, want image", media.Class)
	}
}

// TestBackupPairingStillFirst: the still anchors, the later motion clip joins
// it as the motion Part, and both uploads answer with the still's Media.
func TestBackupPairingStillFirst(t *testing.T) {
	st, library := openBackupPairingStore(t)
	still := uploadLivePart(t, st, library, "still bytes A", "asset-A", "")
	if parts := livePhotoParts(t, st, still.Media.ID); len(parts) != 1 {
		t.Fatalf("waiting still parts = %v, want one", parts)
	}
	motion := uploadLivePart(t, st, library, "motion bytes A", "asset-A", PartRoleMotion)
	if motion.Media.ID != still.Media.ID {
		t.Fatalf("motion Media = %s, want the still's %s", motion.Media.ID, still.Media.ID)
	}
	if motion.File.MediaID != still.Media.ID || motion.File.PartOrdinal != 1 || motion.File.PartRole != PartRoleMotion {
		t.Fatalf("motion file slot = %+v, want Part 1 motion on %s", motion.File, still.Media.ID)
	}
	assertLivePhoto(t, st, still.Media.ID, still, motion)
}

// TestBackupPairingMotionFirst: the clip anchors and stays a playable video
// until the still arrives, which takes Part 0 of the clip's Media and pushes
// the clip to the motion Part.
func TestBackupPairingMotionFirst(t *testing.T) {
	st, library := openBackupPairingStore(t)
	motion := uploadLivePart(t, st, library, "motion bytes B", "asset-B", PartRoleMotion)
	if motion.Media.Class != MediaClassVideo {
		t.Fatalf("waiting motion class = %q, want video", motion.Media.Class)
	}
	still := uploadLivePart(t, st, library, "still bytes B", "asset-B", "")
	if still.Media.ID != motion.Media.ID {
		t.Fatalf("still Media = %s, want the anchoring clip's %s", still.Media.ID, motion.Media.ID)
	}
	if still.File.PartOrdinal != 0 || still.File.PartRole != "" {
		t.Fatalf("still file slot = %+v, want Part 0", still.File)
	}
	if still.Media.Class != MediaClassImage || still.Media.Container != "heic" {
		t.Fatalf("anchor after still = %+v, want the still's image facts", still.Media)
	}
	assertLivePhoto(t, st, motion.Media.ID, still, motion)
}

// TestBackupPairingReplayIsIdempotent: re-offering either half, before or
// after pairing, dedups onto the Media already holding its bytes and changes
// nothing else.
func TestBackupPairingReplayIsIdempotent(t *testing.T) {
	st, library := openBackupPairingStore(t)
	still := uploadLivePart(t, st, library, "still bytes C", "asset-C", "")
	again := uploadLivePart(t, st, library, "still bytes C", "asset-C", "")
	if again.Media.ID != still.Media.ID || !again.Deduplicated {
		t.Fatalf("waiting still replay = %+v, want dedup onto %s", again, still.Media.ID)
	}
	motion := uploadLivePart(t, st, library, "motion bytes C", "asset-C", PartRoleMotion)
	for _, replay := range []BackupIngestResult{
		uploadLivePart(t, st, library, "motion bytes C", "asset-C", PartRoleMotion),
		uploadLivePart(t, st, library, "still bytes C", "asset-C", ""),
	} {
		if replay.Media.ID != still.Media.ID || !replay.Deduplicated {
			t.Fatalf("replay after pairing = %+v, want dedup onto %s", replay, still.Media.ID)
		}
	}
	assertLivePhoto(t, st, still.Media.ID, still, motion)
}

// TestBackupPairingOrphanStaysSingle: a motion clip whose still never arrives
// is an ordinary single-file video, and a different key never pairs with it.
func TestBackupPairingOrphanStaysSingle(t *testing.T) {
	st, library := openBackupPairingStore(t)
	motion := uploadLivePart(t, st, library, "motion bytes D", "asset-D", PartRoleMotion)
	other := uploadLivePart(t, st, library, "still bytes E", "asset-E", "")
	if other.Media.ID == motion.Media.ID {
		t.Fatal("a still with another pairing key joined the clip")
	}
	parts := livePhotoParts(t, st, motion.Media.ID)
	if len(parts) != 1 || parts[motion.Fingerprint] != "0/" {
		t.Fatalf("orphan clip parts = %v, want its own Part 0", parts)
	}
	media, err := st.Media(context.Background(), motion.Media.ID, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil || media.Class != MediaClassVideo {
		t.Fatalf("orphan clip Media = %+v (err %v), want a live video", media, err)
	}
}

// TestBackupPairingAmbiguousKeyPairsNothing: two waiting stills with one key
// leave a later clip standalone rather than guess.
func TestBackupPairingAmbiguousKeyPairsNothing(t *testing.T) {
	st, library := openBackupPairingStore(t)
	first := uploadLivePart(t, st, library, "still bytes F1", "asset-F", "")
	second := uploadLivePart(t, st, library, "still bytes F2", "asset-F", "")
	motion := uploadLivePart(t, st, library, "motion bytes F", "asset-F", PartRoleMotion)
	if motion.Media.ID == first.Media.ID || motion.Media.ID == second.Media.ID {
		t.Fatalf("clip joined %s despite two candidate stills", motion.Media.ID)
	}
	for _, id := range []MediaID{first.Media.ID, second.Media.ID, motion.Media.ID} {
		if parts := livePhotoParts(t, st, id); len(parts) != 1 {
			t.Fatalf("Media %s parts = %v, want one", id, parts)
		}
	}
}

// TestBackupPairingDeletesTheJoiningUploadsMedia: the second half's own Media
// does not outlive the join.
func TestBackupPairingDeletesTheJoiningUploadsMedia(t *testing.T) {
	st, library := openBackupPairingStore(t)
	motion := uploadLivePart(t, st, library, "motion bytes G", "asset-G", PartRoleMotion)
	still := uploadLivePart(t, st, library, "still bytes G", "asset-G", "")
	var live int
	st.mu.RLock()
	plane, err := st.catalogPlaneForLibraryLocked(context.Background(), library)
	if err == nil {
		err = plane.reader.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM media WHERE library_id = ?`, library).Scan(&live)
	}
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	if live != 1 || still.Media.ID != motion.Media.ID {
		t.Fatalf("library holds %d Media (still on %s, clip on %s), want one", live, still.Media.ID, motion.Media.ID)
	}
}

func TestBackupPairingValidation(t *testing.T) {
	st, library := openBackupPairingStore(t)
	for name, req := range map[string]BackupIngestRequest{
		"motion without key": {PartRole: PartRoleMotion},
		"motion as image":    {PartRole: PartRoleMotion, PairingKey: "k", Class: MediaClassImage},
		"unknown role":       {PartRole: "audio", PairingKey: "k"},
		"control in key":     {PairingKey: "a\nb"},
		"oversized key":      {PairingKey: string(bytes.Repeat([]byte("k"), MaxBackupPairingKeyBytes+1))},
	} {
		req.LibraryID, req.ProfileID, req.SizeBytes = library, "profile-default", 1
		req.Encryptor, req.PlainReader = wrappingEncryptedLibraryDBCipher{}, bytes.NewReader([]byte("x"))
		var validation ValidationError
		if _, err := st.BackupIngest(context.Background(), req); !errors.As(err, &validation) {
			t.Errorf("%s: err = %v, want a validation error", name, err)
		}
	}
}
