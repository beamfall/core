package graph

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestMediaReadNamesStillMotionPart pins CORE-2987: the media(id) read of a
// still paired with a motion clip names the motion Part by its playback
// selector key (default Version, ordinal 1), so a viewer offers hold-to-play;
// an unpaired still omits it.
func TestMediaReadNamesStillMotionPart(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	root := t.TempDir()
	importFile := func(name string, class store.MediaClass, container string, seconds int) store.MediaID {
		t.Helper()
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Path: filepath.Join(root, name), Title: name, Container: container,
			Codec: "hevc", Class: class, ContentFingerprint: "sha256:" + name, DurationSecondsHint: seconds,
		})
		if err != nil {
			t.Fatal(err)
		}
		return media.ID
	}
	still := importFile("IMG_0500.HEIC", store.MediaClassImage, "heic", 0)
	importFile("IMG_0500.MOV", store.MediaClassVideo, "mov", 3)
	solo := importFile("IMG_0501.HEIC", store.MediaClassImage, "heic", 0)
	if paired, err := st.PairMotionParts(ctx, "library-local", time.Now()); err != nil || len(paired) != 1 {
		t.Fatalf("PairMotionParts = %+v, %v", paired, err)
	}
	handler := newTestHandlerWithStore(st)
	const query = `query($id: String!) { media(id: $id) { id mediaClass motionPart { versionLabel partOrdinal } } }`

	var paired MediaInfo
	execGraph(t, handler, authorizeRevealed, query, map[string]any{"id": string(still)}, "media", &paired)
	if paired.MediaClass != "image" || paired.MotionPart == nil || paired.MotionPart.PartOrdinal != 1 || paired.MotionPart.VersionLabel != "" {
		t.Fatalf("paired still = %+v, motionPart %+v; want the motion Part at ordinal 1", paired, paired.MotionPart)
	}
	var unpaired MediaInfo
	execGraph(t, handler, authorizeRevealed, query, map[string]any{"id": string(solo)}, "media", &unpaired)
	if unpaired.MotionPart != nil {
		t.Fatalf("unpaired still motionPart = %+v, want none", unpaired.MotionPart)
	}
}
