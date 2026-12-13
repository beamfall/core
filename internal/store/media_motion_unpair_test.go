package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func setCaptureTime(t *testing.T, st *Store, id MediaID, value string) {
	t.Helper()
	if _, err := st.catalogW.ExecContext(context.Background(), `
		INSERT INTO media_field_text(media_id, field, field_type, value) VALUES (?, ?, 'text', ?)
	`, id, CaptureTimeField, value); err != nil {
		t.Fatal(err)
	}
}

// TestPairMotionPartsCaptureTimeGuard: the stem fallback refuses a pair whose
// embedded capture times differ by more than 3 s, pairs one within it, and
// ignores a time that is not RFC 3339 with an offset.
func TestPairMotionPartsCaptureTimeGuard(t *testing.T) {
	st := openSeeded(t)
	root := t.TempDir()
	farStill, _ := motionImport(t, st, filepath.Join(root, "IMG_1.HEIC"), MediaClassImage, 0, "")
	farClip, _ := motionImport(t, st, filepath.Join(root, "IMG_1.MOV"), MediaClassVideo, 3, "")
	setCaptureTime(t, st, farStill, "2026-12-12T10:00:00+01:00")
	setCaptureTime(t, st, farClip, "2026-12-12T09:00:04Z")
	nearStill, _ := motionImport(t, st, filepath.Join(root, "IMG_2.HEIC"), MediaClassImage, 0, "")
	nearClip, _ := motionImport(t, st, filepath.Join(root, "IMG_2.MOV"), MediaClassVideo, 3, "")
	setCaptureTime(t, st, nearStill, "2026-12-12T10:00:00+01:00")
	setCaptureTime(t, st, nearClip, "2026-12-12T09:00:03Z")
	bareStill, _ := motionImport(t, st, filepath.Join(root, "IMG_3.HEIC"), MediaClassImage, 0, "")
	bareClip, _ := motionImport(t, st, filepath.Join(root, "IMG_3.MOV"), MediaClassVideo, 3, "")
	setCaptureTime(t, st, bareStill, "2026-12-12T10:00:00")
	setCaptureTime(t, st, bareClip, "2026-12-12T23:00:00Z")

	paired := pairOnce(t, st)
	got := map[MediaID]MediaID{}
	for _, p := range paired {
		got[p.Still] = p.Clip
	}
	if len(got) != 2 || got[nearStill] != nearClip || got[bareStill] != bareClip {
		t.Fatalf("paired = %+v, want the near and the offset-less pairs only", paired)
	}
	if _, ok := got[farStill]; ok || mediaTrashed(t, st, farClip) {
		t.Fatalf("capture times 4 s apart paired")
	}
}

// TestUnpairMotionPartIsRecoverableAndPinned: unpair returns the clip on its
// tombstone MediaID, pins both files so a rescan pass does not re-pair, and
// undo restores the pair.
func TestUnpairMotionPartIsRecoverableAndPinned(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	root := t.TempDir()
	still, _ := motionImport(t, st, filepath.Join(root, "IMG_9.HEIC"), MediaClassImage, 0, "")
	clip, _ := motionImport(t, st, filepath.Join(root, "IMG_9.MOV"), MediaClassVideo, 3, "")
	if paired := pairOnce(t, st); len(paired) != 1 {
		t.Fatalf("paired = %+v", paired)
	}
	batch, err := st.UnpairMotionPart(ctx, still, all, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := partRoles(t, st, still); len(got) != 1 || got["IMG_9.HEIC"] != "" {
		t.Fatalf("still roles after unpair = %v", got)
	}
	if got := partRoles(t, st, clip); len(got) != 1 || got["IMG_9.MOV"] != "" {
		t.Fatalf("clip did not return on its tombstone id: %v", got)
	}
	if mediaTrashed(t, st, clip) {
		t.Fatal("the unpaired clip stayed in Trash")
	}
	var pinned int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_file WHERE media_id IN (?, ?) AND part_pinned = 1`, still, clip).Scan(&pinned); err != nil || pinned != 2 {
		t.Fatalf("pinned files = %d, err %v; want 2", pinned, err)
	}
	if again := pairOnce(t, st); len(again) != 0 {
		t.Fatalf("a pinned pair was paired again: %+v", again)
	}
	if _, err := st.UndoBatch(ctx, batch.ID, all, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := partRoles(t, st, still); len(got) != 2 || got["IMG_9.MOV"] != PartRoleMotion {
		t.Fatalf("roles after undo = %v", got)
	}
	if !mediaTrashed(t, st, clip) {
		t.Fatal("undo did not return the clip Media to Trash")
	}
	if _, err := st.UnpairMotionPart(ctx, clip, all, time.Now()); err == nil {
		t.Fatal("unpairing a Media with no motion Part succeeded")
	}
}
