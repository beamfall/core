package graph

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// motionImport imports one file into library for the motionPart tests.
func motionImport(t *testing.T, st *store.Store, library store.LibraryID, path string, class store.MediaClass, seconds int) store.MediaID {
	t.Helper()
	imported := store.ImportMediaFile{
		LibraryID: library, Path: path, Title: path, Class: class, Container: "mov", Codec: "h264",
		ContentFingerprint: store.HashMediaFilePath(path), DurationSecondsHint: seconds,
		SizeBytes: 1, ModTime: time.Now().UTC(),
	}
	if class == store.MediaClassImage {
		imported.Container, imported.Codec = "heic", ""
	}
	media, _, err := st.ImportMediaFile(context.Background(), imported)
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", path, err)
	}
	return media.ID
}

// motionPair imports a still and its clip into library and pairs them.
func motionPair(t *testing.T, st *store.Store, library store.LibraryID, base string) (still, clip store.MediaID) {
	t.Helper()
	still = motionImport(t, st, library, base+".heic", store.MediaClassImage, 0)
	clip = motionImport(t, st, library, base+".mov", store.MediaClassVideo, 3)
	if added, err := st.PairMotionParts(context.Background(), library); err != nil || added != 1 {
		t.Fatalf("PairMotionParts(%s) = %d, %v; want 1", library, added, err)
	}
	return still, clip
}

const motionPartQuery = `query($id: String!) { media(id: $id) { id motionPart { mediaID durationMs } } }`

type motionPartRead struct {
	ID         string          `json:"id"`
	MotionPart *MotionPartInfo `json:"motionPart"`
}

func TestMediaMotionPartReadsPairedClip(t *testing.T) {
	st := storetest.Open(t)
	still, clip := motionPair(t, st, "library-local", "/media/photos/IMG_0001")
	handler := newTestHandlerWithStore(st)
	var got motionPartRead
	execGraph(t, handler, authorizeViewer, motionPartQuery, map[string]any{"id": string(still)}, "media", &got)
	if got.MotionPart == nil || got.MotionPart.MediaID != string(clip) || got.MotionPart.DurationMs != 3000 {
		t.Fatalf("motionPart = %+v; want clip %s lasting 3000ms", got.MotionPart, clip)
	}
}

// A still in a Library the viewer cannot see reads as unknown media, so its
// paired clip never leaks through motionPart.
func TestMediaMotionPartHiddenStillReadsAsNotFound(t *testing.T) {
	st := storetest.Open(t)
	still, _ := motionPair(t, st, "library-archive", "/archive/photos/IMG_0002")
	handler := newTestHandlerWithStore(st)
	resp := postGraphJSON(t, handler, authorizeManager, motionPartQuery, map[string]any{"id": string(still)})
	if len(resp.Errors) != 1 || resp.Errors[0].Message != "unknown media" || len(resp.Data["media"]) > 0 && string(resp.Data["media"]) != "null" {
		t.Fatalf("hidden still: errors = %#v data = %s", resp.Errors, resp.Data["media"])
	}
}

// A video Media carries no motionPart, and an unpaired image carries none.
func TestMediaMotionPartAbsentForNonImageAndUnpaired(t *testing.T) {
	st := storetest.Open(t)
	_, clip := motionPair(t, st, "library-local", "/media/photos/IMG_0003")
	lone := motionImport(t, st, "library-local", "/media/photos/IMG_0004.heic", store.MediaClassImage, 0)
	handler := newTestHandlerWithStore(st)
	for _, id := range []store.MediaID{clip, "media-alpha", lone} {
		var got motionPartRead
		execGraph(t, handler, authorizeViewer, motionPartQuery, map[string]any{"id": string(id)}, "media", &got)
		if got.ID != string(id) || got.MotionPart != nil {
			t.Fatalf("media(%s) = %+v; want no motionPart", id, got)
		}
	}
}
