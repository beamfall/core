package scan

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// CORE-2987: a scan of a still and the short clip beside it yields one Media
// whose Parts are the still and the clip, and the clip leaves the grid.
func TestScanPairsStillWithMotionClip(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	writeScanFile(t, root, "IMG_0001.HEIC", []byte("still bytes"))
	writeScanFile(t, root, "IMG_0001.MOV", []byte("motion bytes"))
	st := storetest.Open(t)
	libraryID, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassImage, store.MediaClassVideo})
	prober := &countingProber{probe: ffmpeg.Probe{Container: "mov", VideoCodec: "hevc", DurationSeconds: 3, HasVideo: true}}
	req := Request{LibraryID: libraryID, Root: root}
	res, err := ScanWithLocalExtractors(ctx, st, prober, nil, nil, nil, resolver, nil, req)
	if err != nil || len(res.Files) != 2 {
		t.Fatalf("scan = %+v, err = %v; want two files", res, err)
	}
	var still, clip store.MediaID
	for _, file := range res.Files {
		if filepath.Ext(file.Path) == ".HEIC" {
			still = file.MediaID
		} else {
			clip = file.MediaID
		}
	}
	all := store.LibraryFilter{Revealed: true, AllLibraries: true}
	parts, err := st.MediaParts(ctx, still, all)
	if err != nil || len(parts) != 2 || parts[1].Role != store.MediaPartRoleMotion || parts[1].File.MediaID != clip {
		t.Fatalf("parts = %+v, err = %v; want the still then its motion clip", parts, err)
	}
	items, err := st.SourceItems(ctx, all, store.SourceQuery{Kind: "all-items"})
	if err != nil || slices.Contains(sourceItemIDs(items), clip) || !slices.Contains(sourceItemIDs(items), still) {
		t.Fatalf("all-items = %v, err = %v; want the still without the clip", sourceItemIDs(items), err)
	}
}
