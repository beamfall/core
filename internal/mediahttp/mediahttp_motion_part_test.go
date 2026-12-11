package mediahttp

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
)

// importMotionPair catalogs a still and its short same-stem clip in f's
// Library and pairs them, returning the paired Media and both files' paths.
func importMotionPair(t *testing.T, f *partBookFixture) (store.Media, string, string) {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(f.dir, "roll")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stillPath, clipPath := filepath.Join(dir, "IMG_0042.HEIC"), filepath.Join(dir, "IMG_0042.MOV")
	var still store.Media
	for _, in := range []struct {
		path, body, container, codec string
		class                        store.MediaClass
		seconds                      int
	}{
		{stillPath, "still image bytes", "heic", "hevc", store.MediaClassImage, 0},
		{clipPath, "motion clip bytes", "mov", "hevc", store.MediaClassVideo, 3},
	} {
		if err := os.WriteFile(in.path, []byte(in.body), 0o600); err != nil {
			t.Fatal(err)
		}
		fingerprint, err := store.SampleMediaFileContentChecked(ctx, in.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		media, _, err := f.store.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: "library-local", Path: in.path, Title: "IMG_0042", Container: in.container, Codec: in.codec,
			Class: in.class, ContentFingerprint: fingerprint, DurationSecondsHint: in.seconds,
		})
		if err != nil {
			t.Fatal(err)
		}
		if in.class == store.MediaClassImage {
			still = media
		}
	}
	paired, err := f.store.PairMotionParts(ctx, "library-local", time.Now())
	if err != nil || len(paired) != 1 {
		t.Fatalf("PairMotionParts = %+v, %v; want one pairing", paired, err)
	}
	return still, stillPath, clipPath
}

// TestDirectStreamsMotionPartOfStill is the CORE-2987 playback leg: a paired
// still's playbackInfo serves the still as Part 0 and offers its motion clip
// as a partRole "motion" Part whose selector streams the clip's bytes, so a
// viewer can play the motion on demand. The still's own URL keeps serving the
// still.
func TestDirectStreamsMotionPartOfStill(t *testing.T) {
	f := newPartBookFixture(t)
	still, _, _ := importMotionPair(t, f)

	info := f.playbackInfo(t, still, f.allCodecs)
	if info.Decision != "direct-play" || len(info.Streams) != 1 {
		t.Fatalf("still decision = %q streams %+v", info.Decision, info.Streams)
	}
	if len(info.Parts) != 2 || info.Parts[0].PartRole != "" || info.Parts[1].PartRole != store.PartRoleMotion ||
		info.Parts[1].Ordinal != 1 || info.Parts[1].Selector == "" {
		t.Fatalf("still Parts = %+v, want the still and its motion Part", info.Parts)
	}
	url := info.Streams[0].URL
	if rec := f.get(url, ""); rec.Code != http.StatusOK || rec.Body.String() != "still image bytes" {
		t.Fatalf("still bytes = %d %q", rec.Code, rec.Body.String())
	}
	rec := f.get(url+"/parts/"+info.Parts[1].Selector, "")
	if rec.Code != http.StatusOK || rec.Body.String() != "motion clip bytes" {
		t.Fatalf("motion Part bytes = %d %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/quicktime" {
		t.Fatalf("motion Part Content-Type = %q, want video/quicktime", ct)
	}
	if rec := f.get(url+"/parts/"+info.Parts[0].Selector, ""); rec.Code != http.StatusOK || rec.Body.String() != "still image bytes" {
		t.Fatalf("still Part bytes = %d %q", rec.Code, rec.Body.String())
	}
}

// TestStillWithoutMotionPartOffersOnlyItself pins the unpaired still: one
// Part, no role, and no Part route.
func TestStillWithoutMotionPartOffersOnlyItself(t *testing.T) {
	f := newPartBookFixture(t)
	path := filepath.Join(f.dir, "solo.heic")
	if err := os.WriteFile(path, []byte("solo still"), 0o600); err != nil {
		t.Fatal(err)
	}
	still, _, err := f.store.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "solo", Container: "heic", Codec: "hevc",
		Class: store.MediaClassImage, ContentFingerprint: "sha256:solo-still",
	})
	if err != nil {
		t.Fatal(err)
	}
	info := f.playbackInfo(t, still, f.allCodecs)
	if len(info.Parts) != 1 || info.Parts[0].PartRole != "" {
		t.Fatalf("unpaired still Parts = %+v", info.Parts)
	}
	if rec := f.get(info.Streams[0].URL+"/parts/"+info.Parts[0].Selector, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unpaired still Part route = %d, want 404", rec.Code)
	}
}

// TestMissingStillNeverServesItsMotionClip: while the still is missing and
// only its motion clip is on disk, the image Media is unavailable rather than
// serving the clip's bytes as the still (ADR-0045 A.2 §3).
func TestMissingStillNeverServesItsMotionClip(t *testing.T) {
	f := newPartBookFixture(t)
	still, stillPath, _ := importMotionPair(t, f)
	info := f.playbackInfo(t, still, f.allCodecs)
	url := info.Streams[0].URL
	if err := f.store.MarkMediaFileMissing(t.Context(), "library-local", stillPath); err != nil {
		t.Fatal(err)
	}
	if rec := f.get(url, ""); rec.Code == http.StatusOK {
		t.Fatalf("missing still served %q from an earlier grant", rec.Body.String())
	}
	resp, err := f.info.Info(t.Context(), f.scope, playback.InfoRequest{MediaID: string(still.ID), CapabilityProfile: f.allCodecs})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Decision != "unavailable" || len(resp.Streams) != 0 {
		t.Fatalf("missing still decision = %q streams %+v, want unavailable", resp.Decision, resp.Streams)
	}
}
