package scan

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestScanPairsStillWithMotionClipAndRelinksIt is the CORE-2987 scan
// acceptance: a still and its short same-stem clip become one Media with two
// Parts (the clip as the motion Part) and no standalone clip in listings.
// Deleting the clip from disk unpairs nothing destructively: the still stays
// the same browsable Media, no new Media appears, and when the clip returns a
// rescan relinks it as the same Media's motion Part. A still gone missing
// leaves its clip on the same Media rather than minting a standalone clip.
func TestScanPairsStillWithMotionClipAndRelinksIt(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	st := storetest.Open(t)
	library, identifier := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassImage, store.MediaClassVideo})
	still := writeScanFile(t, root, "roll/IMG_1234.HEIC", []byte("still bytes"))
	clipBytes := []byte("motion clip bytes")
	clip := writeScanFile(t, root, "roll/IMG_1234.MOV", clipBytes)
	prober := &pathProber{probes: map[string]ffmpeg.Probe{
		clip: {Container: "mov", VideoCodec: "hevc", HasVideo: true, DurationSeconds: 3, VideoWidth: 1920, VideoHeight: 1440},
	}}
	all := store.LibraryFilter{Revealed: true, AllLibraries: true}
	runScan := func() {
		t.Helper()
		if _, err := ScanWithWorkerGovernor(ctx, st, prober, nil, nil, nil, identifier, nil, nil, fixedGovernor(2), Request{LibraryID: library, Root: root}, &derivedPaths{}); err != nil {
			t.Fatalf("scan: %v", err)
		}
	}
	parts := func() (store.MediaID, map[string]store.MediaFile) {
		t.Helper()
		files, err := st.MediaFilesForLibrary(ctx, library)
		if err != nil {
			t.Fatal(err)
		}
		media := store.MediaID("")
		out := map[string]store.MediaFile{}
		for _, f := range files {
			if f.Path == still {
				media = f.MediaID
			}
		}
		if media == "" {
			t.Fatalf("no Media holds the still among %+v", files)
		}
		owned, err := st.MediaFilesForMedia(ctx, media, all)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range owned {
			out[filepath.Base(f.Path)] = f
		}
		return media, out
	}
	liveMedia := func() int {
		t.Helper()
		files, err := st.MediaFilesForLibrary(ctx, library)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[store.MediaID]bool{}
		for _, f := range files {
			if _, err := st.Media(ctx, f.MediaID, all); err == nil {
				ids[f.MediaID] = true
			}
		}
		return len(ids)
	}

	runScan()
	media, got := parts()
	if len(got) != 2 || got["IMG_1234.HEIC"].PartOrdinal != 0 || got["IMG_1234.HEIC"].PartRole != "" ||
		got["IMG_1234.MOV"].PartOrdinal != 1 || got["IMG_1234.MOV"].PartRole != store.PartRoleMotion {
		t.Fatalf("paired Parts = %+v, want the still at 0 and the clip as the motion Part", got)
	}
	if n := liveMedia(); n != 1 {
		t.Fatalf("live Media = %d, want the one paired Media", n)
	}
	runScan()
	if again, got := parts(); again != media || got["IMG_1234.MOV"].PartRole != store.PartRoleMotion {
		t.Fatalf("rescan moved the pair: %s %+v", again, got)
	}

	if err := os.Remove(clip); err != nil {
		t.Fatal(err)
	}
	runScan()
	if again, _ := parts(); again != media {
		t.Fatalf("still moved to %s after its clip went", again)
	}
	if _, err := st.Media(ctx, media, all); err != nil {
		t.Fatalf("still Media after its clip went: %v", err)
	}
	if n := liveMedia(); n != 1 {
		t.Fatalf("live Media after the clip went = %d, want 1", n)
	}

	writeScanFile(t, root, "roll/IMG_1234.MOV", clipBytes)
	runScan()
	again, got := parts()
	if again != media || got["IMG_1234.MOV"].PartRole != store.PartRoleMotion || !got["IMG_1234.MOV"].MissingAt.IsZero() {
		t.Fatalf("returned clip = %s %+v, want it relinked as %s's motion Part", again, got, media)
	}
	if n := liveMedia(); n != 1 {
		t.Fatalf("live Media after the clip returned = %d, want 1", n)
	}

	// The still going missing while its clip stays never mints a standalone
	// clip Media: the clip stays the paired Media's motion Part.
	if err := os.Remove(still); err != nil {
		t.Fatal(err)
	}
	runScan()
	files, err := st.MediaFilesForLibrary(ctx, library)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range files {
		if f.Path != clip {
			continue
		}
		found = true
		if f.MediaID != media || f.PartRole != store.PartRoleMotion {
			t.Fatalf("clip after its still went = %+v, want %s's motion Part", f, media)
		}
	}
	if !found {
		t.Fatalf("clip after its still went is not a live file: %+v", files)
	}
}
