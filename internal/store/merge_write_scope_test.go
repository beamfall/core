package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// TestMergeApplyHonorsBoundProfileScope proves a request-bound merge resolves
// the Profile's live policy under the writer (CORE-3768): a duplicate the
// Profile's certification ceiling hides is neither trashed as a loser nor
// accepted as the survivor, even when the request filter itself is stale.
func TestMergeApplyHonorsBoundProfileScope(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	root := t.TempDir()
	writeScopeOK(t, st.SetLibraryRoots(ctx, undoScopeLibrary, []string{root}))
	dup := "00000000eeee0001"
	keep := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "keep.mp4"), "Keep", dup)
	drop := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "drop.mp4"), "Drop", dup)
	hidden := importFileOnDisk(t, st, undoScopeLibrary, filepath.Join(root, "hidden.mp4"), "Hidden", dup)

	st.SetCertificationScales(map[string][]string{writeScopePlugin: {"low", "high"}})
	execWriteScopeSQL(t, st, `UPDATE library SET plugin_id = ? WHERE id = ?`, writeScopePlugin, undoScopeLibrary)
	for id, rating := range map[MediaID]string{keep: "low", drop: "low", hidden: "high"} {
		writeScopeOK(t, st.SetMediaFields(ctx, id, []MediaField{{Name: certificationField, Type: EntityFieldText, Text: rating}}))
	}
	_, err := st.SetProfileLibraries(ctx, "profile-default", []LibraryID{undoScopeLibrary})
	writeScopeOK(t, err)
	_, err = st.SetProfileCertificationCeiling(ctx, "profile-default", ProfileCertificationCeiling{PluginID: writeScopePlugin, Ceiling: "low"})
	writeScopeOK(t, err)

	// The request filter carries no ceiling; only the live Profile policy does.
	unbound := LibraryFilter{AllowedIDs: []LibraryID{undoScopeLibrary}}
	bound := unbound.WithWriteScope("profile-default", "session-manager", LibraryWriteManager)

	if _, err := st.MergeApply(ctx, undoScopeLibrary, hidden, bound, time.Now().UTC()); !errors.Is(err, errPlaneMediaNotFound) {
		t.Fatalf("merge keeping hidden Media err = %v, want errPlaneMediaNotFound", err)
	}
	batch, err := st.MergeApply(ctx, undoScopeLibrary, keep, bound, time.Now().UTC())
	writeScopeOK(t, err)
	if batch.Affected != 1 {
		t.Fatalf("bound merge affected %d, want only the visible duplicate", batch.Affected)
	}
	if _, err := st.Media(ctx, drop, unbound); err == nil {
		t.Fatal("visible duplicate was not trashed")
	}
	for _, id := range []MediaID{keep, hidden} {
		if _, err := st.Media(ctx, id, unbound); err != nil {
			t.Fatalf("Media %s outside the merge scope was trashed: %v", id, err)
		}
	}

	// With the visible duplicate gone, keep has no duplicate this Profile can see.
	if _, err := st.MergeApply(ctx, undoScopeLibrary, keep, bound, time.Now().UTC()); err == nil {
		t.Fatal("merge of a cluster whose only other member is hidden succeeded")
	}
}
