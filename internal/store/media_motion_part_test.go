package store

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// motionImport imports one single-file Media of class at path with a known
// duration and, when key is not empty, a pairing key.
func motionImport(t *testing.T, st *Store, path string, class MediaClass, seconds int, key string) (MediaID, string) {
	t.Helper()
	ctx := context.Background()
	in := versionImport("library-local", path, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	in.Class = class
	in.Container = strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	media, _, err := st.ImportMediaFile(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET duration_seconds = ? WHERE id = ?`, seconds, media.ID); err != nil {
		t.Fatal(err)
	}
	if key != "" {
		if _, err := st.catalogW.ExecContext(ctx, `
			INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, ?, 'text', ?)
		`, media.ID, PairingKeyField, key); err != nil {
			t.Fatal(err)
		}
	}
	return media.ID, in.ContentFingerprint
}

func partRoles(t *testing.T, st *Store, id MediaID) map[string]string {
	t.Helper()
	files, err := st.MediaFilesForMedia(context.Background(), id, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, f := range files {
		roles[filepath.Base(f.Path)] = f.PartRole
		if f.PartRole == PartRoleMotion && f.PartOrdinal != 1 {
			t.Fatalf("motion Part %s at ordinal %d", f.Path, f.PartOrdinal)
		}
	}
	return roles
}

func pairOnce(t *testing.T, st *Store) []MotionPairing {
	t.Helper()
	paired, err := st.PairMotionParts(context.Background(), "library-local", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return paired
}

// TestPartRoleDefaultsAndConstraints: existing rows read an empty role, the CHECK
// refuses an unknown role, and one Version holds at most one live motion Part,
// on both catalog planes.
func TestPartRoleDefaultsAndConstraints(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	still, fp := motionImport(t, st, filepath.Join(root, "IMG_0001.HEIC"), MediaClassImage, 0, "")
	if got := partRoles(t, st, still)["IMG_0001.HEIC"]; got != "" {
		t.Fatalf("default part_role = %q, want empty", got)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET part_role = 'audio' WHERE content_fingerprint = ?`, fp); err == nil {
		t.Fatal("CHECK accepted part_role 'audio'")
	}
	for i, path := range []string{"a.mov", "b.mov"} {
		clip, clipFP := motionImport(t, st, filepath.Join(root, path), MediaClassVideo, 3, "")
		_, err := st.catalogW.ExecContext(ctx, `
			UPDATE media_file SET media_id = ?, part_ordinal = ?, part_role = 'motion' WHERE content_fingerprint = ?
		`, still, i+1, clipFP)
		if i == 0 && err != nil {
			t.Fatalf("first motion Part refused: %v", err)
		}
		if i == 1 && !isUniqueConstraint(err) {
			t.Fatalf("second live motion Part on %s (clip %s): err = %v, want unique violation", still, clip, err)
		}
	}
	var encryptedIndex int
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'media_file_available_motion_part_uq'
	`).Scan(&encryptedIndex); err != nil || encryptedIndex != 1 {
		t.Fatalf("catalog motion index count = %d, err %v", encryptedIndex, err)
	}
	sqlBytes, err := encryptedLibraryMigrations.ReadFile("migrate/encrypted_library/0032_media_file_part_role.sql")
	if err != nil {
		t.Fatal(err)
	}
	if body := string(sqlBytes); !strings.Contains(body, "CHECK (part_role IN ('', 'motion'))") ||
		!strings.Contains(body, "media_file_available_motion_part_uq") {
		t.Fatalf("encrypted-library 0032 lacks the CHECK or the motion index:\n%s", body)
	}
}

// TestPairMotionPartsByKeyThenStem: a pairing key pairs renamed files; the
// stem fallback pairs a short .mov; the clip's Media goes to Trash and cannot
// be restored alone, and Media-level trash moves both Parts together.
func TestPairMotionPartsByKeyThenStem(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	keyedStill, _ := motionImport(t, st, filepath.Join(root, "IMG_0100.HEIC"), MediaClassImage, 0, "cid:ABC")
	keyedClip, _ := motionImport(t, st, filepath.Join(root, "renamed.mov"), MediaClassVideo, 30, "CID:abc")
	stemStill, _ := motionImport(t, st, filepath.Join(root, "IMG_0200.JPG"), MediaClassImage, 0, "")
	stemClip, _ := motionImport(t, st, filepath.Join(root, "img_0200.MOV"), MediaClassVideo, 3, "")

	paired := pairOnce(t, st)
	if len(paired) != 2 {
		t.Fatalf("paired = %+v, want 2 pairings", paired)
	}
	if got := partRoles(t, st, keyedStill); got["renamed.mov"] != PartRoleMotion || got["IMG_0100.HEIC"] != "" {
		t.Fatalf("keyed roles = %v", got)
	}
	if got := partRoles(t, st, stemStill); got["img_0200.MOV"] != PartRoleMotion {
		t.Fatalf("stem roles = %v", got)
	}
	for _, clip := range []MediaID{keyedClip, stemClip} {
		if !mediaTrashed(t, st, clip) {
			t.Fatalf("standalone clip %s not trashed", clip)
		}
	}
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	if err := st.RestoreMedia(ctx, stemClip, all); !errors.Is(err, ErrRestoreMergedVersion) {
		t.Fatalf("restoring the emptied clip Media: err = %v, want ErrRestoreMergedVersion", err)
	}
	if n, err := st.MediaVersionPartCount(ctx, stemStill, ""); err != nil || n != 1 {
		t.Fatalf("sequential Part count = %d, err %v; the motion Part must not count", n, err)
	}
	if err := st.TrashMedia(ctx, stemStill, all); err != nil {
		t.Fatal(err)
	}
	if err := st.RestoreMedia(ctx, stemStill, all); err != nil {
		t.Fatal(err)
	}
	if got := partRoles(t, st, stemStill); len(got) != 2 || got["img_0200.MOV"] != PartRoleMotion {
		t.Fatalf("after trash and restore, roles = %v", got)
	}
	if _, err := st.CombineMedia(ctx, keyedStill, []MediaID{stemStill}, all, time.Now()); err == nil ||
		!strings.Contains(err.Error(), errPartEditMotionText) {
		t.Fatalf("combining Media with motion Parts: err = %v", err)
	}
	if again := pairOnce(t, st); len(again) != 0 {
		t.Fatalf("second pass paired %+v", again)
	}
}

// TestPairMotionPartsFailsClosed: differing keys, long or unknown-length
// clips, other containers, collisions and user-authored clips stay unpaired.
func TestPairMotionPartsFailsClosed(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	// Differing keys never pair, even with matching stems.
	motionImport(t, st, filepath.Join(root, "conflict", "IMG_1.HEIC"), MediaClassImage, 0, "cid:one")
	motionImport(t, st, filepath.Join(root, "conflict", "IMG_1.MOV"), MediaClassVideo, 3, "cid:two")
	// The stem fallback needs a short clip of known length in .mov or .mp4.
	motionImport(t, st, filepath.Join(root, "long", "IMG_2.HEIC"), MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "long", "IMG_2.MOV"), MediaClassVideo, 11, "")
	motionImport(t, st, filepath.Join(root, "unknown", "IMG_3.HEIC"), MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "unknown", "IMG_3.MOV"), MediaClassVideo, 0, "")
	motionImport(t, st, filepath.Join(root, "mkv", "IMG_4.HEIC"), MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "mkv", "IMG_4.mkv"), MediaClassVideo, 3, "")
	// Two stills claiming one stem: a collision pairs nothing.
	motionImport(t, st, filepath.Join(root, "collide", "IMG_5.HEIC"), MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "collide", "IMG_5.JPG"), MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "collide", "IMG_5.MOV"), MediaClassVideo, 3, "")
	// Another directory's same stem is out of scope.
	motionImport(t, st, filepath.Join(root, "left", "IMG_6.HEIC"), MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "right", "IMG_6.MOV"), MediaClassVideo, 3, "")
	// A clip someone favourited keeps its Media.
	motionImport(t, st, filepath.Join(root, "fav", "IMG_7.HEIC"), MediaClassImage, 0, "")
	favClip, _ := motionImport(t, st, filepath.Join(root, "fav", "IMG_7.MOV"), MediaClassVideo, 3, "")
	if err := st.SetMediaFavorite(ctx, "profile-default", favClip, true, LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	// A clip in a Collection keeps its Media.
	motionImport(t, st, filepath.Join(root, "coll", "IMG_8.HEIC"), MediaClassImage, 0, "")
	collClip, _ := motionImport(t, st, filepath.Join(root, "coll", "IMG_8.MOV"), MediaClassVideo, 3, "")
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO collection(id, library_id, name, created_at_ms, updated_at_ms) VALUES ('collection-motion', 'library-local', 'Kept', 1, 1)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO collection_media(collection_id, media_id, added_at_ms) VALUES ('collection-motion', ?, 1)
	`, collClip); err != nil {
		t.Fatal(err)
	}

	if paired := pairOnce(t, st); len(paired) != 0 {
		t.Fatalf("paired = %+v, want none", paired)
	}
}

func TestMatchMotionCandidatesKeyCollisionSkipsFallback(t *testing.T) {
	t.Parallel()
	candidates := []motionCandidate{
		{media: "s1", path: "/d/A.HEIC", still: true, key: "cid:x"},
		{media: "s2", path: "/d/B.HEIC", still: true, key: "cid:x"},
		{media: "c1", path: "/d/A.MOV", duration: 3, key: "cid:x"},
	}
	if pairs := matchMotionCandidates(candidates); len(pairs) != 0 {
		t.Fatalf("pairs = %+v, want none: a key collision must not fall back to the stem", pairs)
	}
	oneSided := []motionCandidate{
		{media: "s1", path: "/d/A.HEIC", still: true, key: "cid:x"},
		{media: "c1", path: "/d/a.mp4", duration: 10},
	}
	if pairs := matchMotionCandidates(oneSided); len(pairs) != 1 {
		t.Fatalf("pairs = %+v, want the stem fallback when only one side has a key", pairs)
	}
}

// TestPrimaryMediaFileIsNeverTheMotionPart: while a paired still is missing
// and only its motion clip is on disk, the Media has no primary file, so no
// primary-file reader (byte route, derivation, lease) serves the clip as the
// still (ADR-0045 A.2 §3).
func TestPrimaryMediaFileIsNeverTheMotionPart(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	root := t.TempDir()
	stillPath := filepath.Join(root, "IMG_0300.HEIC")
	still, _ := motionImport(t, st, stillPath, MediaClassImage, 0, "")
	motionImport(t, st, filepath.Join(root, "IMG_0300.MOV"), MediaClassVideo, 2, "")
	if paired := pairOnce(t, st); len(paired) != 1 {
		t.Fatalf("paired = %+v", paired)
	}
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	if primary, err := st.PrimaryMediaFile(ctx, still, all); err != nil || primary.Path != stillPath {
		t.Fatalf("primary = %+v, err %v; want the still", primary, err)
	}
	if err := st.MarkMediaFileMissing(ctx, "library-local", stillPath); err != nil {
		t.Fatal(err)
	}
	if primary, err := st.PrimaryMediaFile(ctx, still, all); err == nil {
		t.Fatalf("primary of a still gone missing = %+v, want none", primary)
	}
}
