package scan

import (
	"context"
	"fmt"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestScanPreservesRowOnUnsupportedReplacement(t *testing.T) {
	// feature:scan-pipeline
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers=%d", workers), func(t *testing.T) {
			ctx := t.Context()
			st := storetest.Open(t)
			lib, identifier := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
			root := t.TempDir()
			name := "track.mp4"
			path := writeScanFile(t, root, name, []byte("initial audio"))
			writeScanFile(t, root, "other.mp4", []byte("other audio"))
			run := func(video bool) Result {
				t.Helper()
				prober := poolProbeFunc(func(_ context.Context, p string) (ffmpeg.Probe, error) {
					return ffmpeg.Probe{HasVideo: video && p == path, AudioCodec: "aac", DurationSeconds: 60}, nil
				})
				result, err := ScanWithWorkerGovernor(ctx, st, prober, nil, nil, nil, identifier, nil, nil, fixedGovernor(workers), Request{Root: root, LibraryID: lib})
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			if got := run(false); len(got.Files) != 2 {
				t.Fatalf("initial scan: %+v", got)
			}
			before, err := st.MediaFileFingerprintInLibrary(ctx, lib, path)
			if err != nil || !before.OK {
				t.Fatalf("initial row: %+v, %v", before, err)
			}
			writeScanFile(t, root, name, []byte("video with an audio stream"))
			if got := run(true); len(got.Files) != 1 || got.Files[0].Path == path {
				t.Fatalf("unsupported replacement imported: %+v", got)
			}
			after, err := st.MediaFileFingerprintInLibrary(ctx, lib, path)
			if err != nil || !after.OK || after.MediaID != before.MediaID || after.ContentFingerprint != before.ContentFingerprint {
				t.Fatalf("old row lost: %+v, %v", after, err)
			}
			if got := run(false); len(got.Files) != 2 {
				t.Fatalf("supported retry: %+v", got)
			}
		})
	}
}

func TestExcludedReplacementCannotAnchorVersions(t *testing.T) {
	// feature:scan-pipeline
	for _, ext := range []string{".m4a", ".mp4"} {
		t.Run(ext, func(t *testing.T) {
			ctx := t.Context()
			st := storetest.Open(t)
			lib, identifier := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
			root := t.TempDir()
			const stem = "Light (2026)"
			replaced := writeScanFile(t, root, stem+ext, []byte("original"))
			other := ".m4a"
			if ext == other {
				other = ".mp4"
			}
			run := func(replacing bool) {
				t.Helper()
				prober := poolProbeFunc(func(_ context.Context, p string) (ffmpeg.Probe, error) {
					return ffmpeg.Probe{HasVideo: replacing && p == replaced, AudioCodec: "aac", DurationSeconds: 60}, nil
				})
				_, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{imageRuleFixturePlugin: labelledTitleParser{}}, nil, identifier, Request{Root: root, LibraryID: lib})
				if err != nil {
					t.Fatal(err)
				}
			}
			run(false)
			original, err := st.MediaFileFingerprintInLibrary(ctx, lib, replaced)
			if err != nil || !original.OK {
				t.Fatal("missing original")
			}
			writeScanFile(t, root, stem+ext, []byte("changed bytes with video"))
			added := writeScanFile(t, root, stem+other, []byte("distinct audio"))
			for range 2 {
				run(true)
				sibling, err := st.MediaFileFingerprintInLibrary(ctx, lib, added)
				if err != nil || !sibling.OK || sibling.MediaID == original.MediaID {
					t.Fatalf("sibling = %+v, original = %+v, err = %v", sibling, original, err)
				}
			}
		})
	}
}
