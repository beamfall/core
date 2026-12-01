package graph

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// recordingDeriver is an ArtworkLocator that also re-derives images, so the
// rotation mutation's synchronous re-derive can be observed.
type recordingDeriver struct {
	derived []string
}

func (*recordingDeriver) ArtworkVersion(store.MediaID, string) (string, bool) { return "", false }
func (*recordingDeriver) EntityArtworkVersion(store.EntityID, string) (string, bool) {
	return "", false
}
func (*recordingDeriver) DominantColor(store.MediaID) (string, bool)        { return "", false }
func (*recordingDeriver) EntityDominantColor(store.EntityID) (string, bool) { return "", false }
func (d *recordingDeriver) DeriveImage(_ context.Context, id store.MediaID, path, _ string) error {
	d.derived = append(d.derived, string(id)+"@"+path)
	return nil
}

// TestSetMediaRotationStoresOverrideAndRederives pins CORE-2991: a Manager
// rotates a photo, the media(id) read carries the override, the derivatives
// are re-rendered at once, 0 clears it, and invalid turns, non-photos and
// unknown items are refused.
func TestSetMediaRotationStoresOverrideAndRederives(t *testing.T) {
	st := storetest.Open(t)
	registry, err := newTestPluginRegistry(nil)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	deriver := &recordingDeriver{}
	handler.SetArtwork(deriver)
	ctx := context.Background()
	library, err := st.CreateLibrary(ctx, "Photos", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	photo, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: "/photos/beach.jpg", Title: "Beach", Container: "jpeg", Codec: "mjpeg",
		ContentFingerprint: "fp-beach", DurationSecondsHint: 1, Class: store.MediaClassImage,
	})
	if err != nil {
		t.Fatal(err)
	}
	song, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: library.ID, Path: "/photos/song.flac", Title: "Song", Container: "flac", Codec: "flac",
		ContentFingerprint: "fp-song", DurationSecondsHint: 60,
	})
	if err != nil {
		t.Fatal(err)
	}

	const rotate = `mutation($mediaID: String!, $rotation: Int!) { setMediaRotation(mediaID: $mediaID, rotation: $rotation) { id rotation mediaClass } }`
	var info MediaInfo
	execGraph(t, handler, authorizeManager, rotate, map[string]any{"mediaID": string(photo.ID), "rotation": 90}, "setMediaRotation", &info)
	if info.ID != string(photo.ID) || info.Rotation != 90 {
		t.Fatalf("setMediaRotation = %+v, want rotation 90", info)
	}
	if want := string(photo.ID) + "@/photos/beach.jpg"; len(deriver.derived) != 1 || deriver.derived[0] != want {
		t.Fatalf("derived = %v, want [%s]", deriver.derived, want)
	}
	var read MediaInfo
	execGraph(t, handler, authorizeManager, `query($id: String!) { media(id: $id) { id rotation } }`,
		map[string]any{"id": string(photo.ID)}, "media", &read)
	if read.Rotation != 90 {
		t.Fatalf("media(id).rotation = %d, want 90", read.Rotation)
	}
	info = MediaInfo{}
	execGraph(t, handler, authorizeManager, rotate, map[string]any{"mediaID": string(photo.ID), "rotation": 0}, "setMediaRotation", &info)
	if info.Rotation != 0 {
		t.Fatalf("cleared rotation = %d, want 0", info.Rotation)
	}

	for name, tc := range map[string]struct {
		vars map[string]any
		want string
	}{
		"invalid turn": {map[string]any{"mediaID": string(photo.ID), "rotation": 45}, "rotation must be"},
		"non-photo":    {map[string]any{"mediaID": string(song.ID), "rotation": 90}, "only photos"},
		"unknown":      {map[string]any{"mediaID": "media-missing", "rotation": 90}, "unknown media"},
	} {
		rec := postGraphQL(t, handler, authorizeManager, rotate, tc.vars)
		var resp response
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Errors) == 0 || !strings.Contains(resp.Errors[0].Message, tc.want) {
			t.Fatalf("%s: errors = %#v, want %q", name, resp.Errors, tc.want)
		}
	}
	if got, _ := st.MediaRotation(ctx, photo.ID); got != 0 {
		t.Fatalf("stored rotation after refusals = %d, want 0", got)
	}
}
