package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/libencrypt"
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

type tagBackfillParser struct{ probeClassParser }

func (tagBackfillParser) ReadsEmbeddedTags() {}
func (tagBackfillParser) ImportStandalone()  {}

func TestTagBackfillDefersUnverifiedBytes(t *testing.T) {
	// feature:scan-pipeline
	ctx := t.Context()
	st := storetest.Open(t)
	lib, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
	root := t.TempDir()
	path := writeScanFile(t, root, "item.mp3", []byte("original"))
	req := Request{LibraryID: lib, Root: root}
	probes := 0
	prober := poolProbeFunc(func(context.Context, string) (ffmpeg.Probe, error) {
		probes++
		return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 10}, nil
	})
	parsers := map[string]FilenameParser{imageRuleFixturePlugin: tagBackfillParser{}}
	initial, err := Scan(ctx, st, prober, nil, parsers, nil, resolver, req)
	if err != nil || len(initial.Files) != 1 || probes != 1 {
		t.Fatalf("initial scan: %+v, probes %d, %v", initial, probes, err)
	}
	writeScanFile(t, root, "item.mp3", []byte("changed bytes"))
	original := sampleScanFile
	t.Cleanup(func() { sampleScanFile = original })
	injected := false
	sampleScanFile = func(_ context.Context, p string, _ store.SampleFingerprintCheck) (string, error) {
		injected = p == path
		return "", fmt.Errorf("unstable sample")
	}
	req.Backfill = true
	h := &fakeMetadataHydrator{capability: MetadataHydrationCapability{MediaClasses: []store.MediaClass{store.MediaClassAudio}, MarkerField: "complete"}}
	_, err = scanFromCheckpoint(ctx, st, prober, nil, parsers, nil, resolver, nil, map[string]MetadataHydrator{imageRuleFixturePlugin: h}, fixedGovernor(1), nil, req, jobCheckpoint{}, time.Now(), nil)
	if err != nil || !injected || probes != 1 || len(h.calls) != 0 {
		t.Fatalf("injected %v probes %d hydration %d err %v", injected, probes, len(h.calls), err)
	}
}

func (tagBackfillParser) TagHydrationMarker() string { return "complete" }

func TestPromotedTagCopyIsHydrated(t *testing.T) {
	// feature:scan-pipeline
	for _, mode := range []string{"encrypted", "ignored", "probe failure", "new copy failure"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			lib, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
			if mode == "encrypted" {
				if err := st.SetLibraryBacking(ctx, lib, false, true); err != nil {
					t.Fatal(err)
				}
				cipher := scanCatalogCipher{libencrypt.NewManagerWithParams(scanSecrets{}, libencrypt.TestArgon2Params)}
				if _, err := cipher.Provision(string(lib), libencrypt.UnsealModeAuto, ""); err != nil {
					t.Fatal(err)
				}
				if err := st.UnsealEncryptedLibraryDB(ctx, lib, cipher); err != nil {
					t.Fatal(err)
				}
			}
			root := t.TempDir()
			primary := writeScanFile(t, root, "first.mp3", []byte("same audio"))
			copyPath := writeScanFile(t, root, "other.mp3", []byte("same audio"))
			h := &markingMetadataHydrator{st: st, capability: MetadataHydrationCapability{MediaClasses: []store.MediaClass{store.MediaClassAudio}, MarkerField: "complete"}}
			var fail, injected atomic.Bool
			prober := poolProbeFunc(func(_ context.Context, path string) (ffmpeg.Probe, error) {
				if fail.Load() && path == copyPath {
					injected.Store(true)
					return ffmpeg.Probe{}, fmt.Errorf("temporary probe failure")
				}
				return ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 30}, nil
			})
			run := func() {
				t.Helper()
				_, err := scanFromCheckpoint(ctx, st, prober, nil, map[string]FilenameParser{imageRuleFixturePlugin: tagBackfillParser{}}, nil, resolver, nil, map[string]MetadataHydrator{imageRuleFixturePlugin: h}, fixedGovernor(1), nil, Request{LibraryID: lib, Root: root}, jobCheckpoint{}, time.Now(), nil)
				if err != nil {
					t.Fatal(err)
				}
			}
			fail.Store(mode == "new copy failure")
			run()
			if fail.Load() && !injected.Swap(false) {
				t.Fatal("new copy probe did not fail")
			}
			before, err := st.MediaFileFingerprintInLibrary(ctx, lib, copyPath)
			if err != nil || !before.FromCopy || len(h.calls) != 1 {
				t.Fatalf("copy setup: %+v calls %v %v", before, h.calls, err)
			}
			if mode == "ignored" {
				writeScanFile(t, root, ".beamfallignore", []byte("first.mp3\n"))
			} else if err := os.Rename(primary, filepath.Join(root, ".hidden")); err != nil {
				t.Fatal(err)
			}
			fail.Store(mode == "probe failure" || mode == "new copy failure")
			run()
			if fail.Load() && (!injected.Load() || len(h.calls) != 1) {
				t.Fatalf("probe failed = %v, hydration = %v", injected.Load(), h.calls)
			}
			fail.Store(false)
			after, err := st.MediaFileFingerprintInLibrary(ctx, lib, copyPath)
			if err != nil || !after.ModTime.Equal(before.ModTime) || !after.OK || after.FromCopy || before.MediaID != after.MediaID {
				t.Fatalf("promotion: %+v %v", after, err)
			}
			run()
			run()
			if len(h.calls) != 2 || h.calls[1] != before.MediaID {
				t.Fatalf("hydrations after promotion: %v", h.calls)
			}
		})
	}
}

func TestLabelledVersionRecovery(t *testing.T) {
	// feature:scan-pipeline
	for _, mode := range []string{"failed probe", "unstable anchor", "future anchor", "rename"} {
		t.Run(mode, func(t *testing.T) { checkLabelledRecovery(t, mode) })
	}
}

func checkLabelledRecovery(t *testing.T, mode string) {
	// feature:scan-pipeline
	ctx := t.Context()
	st := storetest.Open(t)
	lib, identifier := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassVideo})
	root := t.TempDir()
	const name = "Light (2026) - Z.mp4"
	path := writeScanFile(t, root, name, []byte("original"))
	run := func(fail bool) {
		t.Helper()
		var failed atomic.Bool
		prober := poolProbeFunc(func(_ context.Context, p string) (ffmpeg.Probe, error) {
			if fail && p == path {
				failed.Store(true)
				return ffmpeg.Probe{}, fmt.Errorf("temporary probe failure")
			}
			return ffmpeg.Probe{HasVideo: true, DurationSeconds: 60}, nil
		})
		_, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{imageRuleFixturePlugin: labelledTitleParser{}}, nil, identifier, Request{Root: root, LibraryID: lib})
		if err != nil || failed.Load() != fail {
			t.Fatalf("scan error = %v, injected failure = %v, want %v", err, failed.Load(), fail)
		}
	}
	run(false)
	original, err := st.MediaFileFingerprintInLibrary(ctx, lib, path)
	if err != nil || !original.OK {
		t.Fatalf("missing original: %v", err)
	}
	if mode == "rename" {
		renamed := filepath.Join(root, "Light (2026) - Z.mkv")
		if err := os.Rename(path, renamed); err != nil {
			t.Fatal(err)
		}
		path = renamed
	} else {
		writeScanFile(t, root, name, []byte("retagged original"))
	}
	added := writeScanFile(t, root, "Light (2026) - A.mp4", []byte("new encoding"))
	switch mode {
	case "unstable anchor":
		// The anchor keeps changing, so waiting does not settle it.
		sleep := settleSleep
		settleSleep = func(context.Context, time.Duration) error { return nil }
		defer func() { settleSleep = sleep }()
		recent := time.Now()
		if err := os.Chtimes(path, recent, recent); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil || now().Sub(info.ModTime()) >= stabilityWindow {
			t.Fatal("anchor did not enter the stability window")
		}
		run(false)
		if got, err := st.MediaFileFingerprintInLibrary(ctx, lib, added); err != nil || got.OK {
			t.Errorf("expected deferred encoding, got %+v, err = %v", got, err)
		}
		settled := recent.Add(-time.Hour)
		if err := os.Chtimes(path, settled, settled); err != nil {
			t.Fatal(err)
		}
	case "future anchor":
		// One scan is enough: the clock is wrong, and the file is settled.
		setFileTime(t, path, time.Now().Add(2*time.Hour))
		stubChangeTimes(t, map[string]time.Time{filepath.Base(path): time.Now().Add(-time.Hour)})
	default:
		run(mode == "failed probe")
	}
	run(false)
	for _, p := range []string{path, added} {
		got, err := st.MediaFileFingerprintInLibrary(ctx, lib, p)
		if err != nil || !got.OK || got.MediaID != original.MediaID {
			t.Errorf("%s: Media = %v, want %v, err = %v", p, got.MediaID, original.MediaID, err)
		}
	}
}

func TestRejectedCopyCannotReplaceMissingPrimary(t *testing.T) {
	// feature:scan-pipeline
	t.Run("unsupported stream", func(t *testing.T) { checkRejectedCopy(t, false) })
	t.Run("failed probe", func(t *testing.T) { checkRejectedCopy(t, true) })
}

func checkRejectedCopy(t *testing.T, fail bool) {
	ctx := t.Context()
	st := storetest.Open(t)
	lib, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
	root := t.TempDir()
	first := writeScanFile(t, root, "A.mp4", []byte("original"))
	second := writeScanFile(t, root, "B.mp4", []byte("original"))
	writeScanFile(t, root, "C.mp4", []byte("still present"))
	var rejected atomic.Bool
	run := func(replace bool) {
		t.Helper()
		prober := poolProbeFunc(func(_ context.Context, p string) (ffmpeg.Probe, error) {
			video := replace && p == second
			if video {
				rejected.Store(true)
				if fail {
					return ffmpeg.Probe{}, fmt.Errorf("probe unavailable")
				}
			}
			return ffmpeg.Probe{HasVideo: video, AudioCodec: "aac", DurationSeconds: 60}, nil
		})
		if _, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{imageRuleFixturePlugin: tagBackfillParser{}}, nil, resolver, Request{Root: root, LibraryID: lib}); err != nil {
			t.Fatal(err)
		}
	}
	run(false)
	before, err := st.MediaFileFingerprintInLibrary(ctx, lib, second)
	if err != nil || !before.FromCopy {
		t.Fatalf("copy setup = %+v, %v", before, err)
	}
	if err := os.Rename(first, filepath.Join(root, ".hidden")); err != nil {
		t.Fatal(err)
	}
	writeScanFile(t, root, "B.mp4", []byte("unsupported replacement"))
	run(true)
	if !rejected.Load() {
		t.Fatal("replacement was not probed")
	}
	if got, err := st.MediaFileFingerprintInLibrary(ctx, lib, second); err != nil || got.OK {
		t.Fatalf("rejected copy still playable: %+v, %v", got, err)
	}
	writeScanFile(t, root, "B.mp4", []byte("original"))
	run(false)
	if got, err := st.MediaFileFingerprintInLibrary(ctx, lib, second); err != nil || !got.OK || got.FromCopy || got.MediaID != before.MediaID {
		t.Fatalf("restored file = %+v, want %v, %v", got, before.MediaID, err)
	}
}

func TestFailedTagProbeRefreshesSidecars(t *testing.T) {
	// feature:scan-pipeline
	ctx := t.Context()
	st := storetest.Open(t)
	lib, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
	root := t.TempDir()
	path := writeScanFile(t, root, "item.mp3", []byte("original"))
	req := Request{LibraryID: lib, Root: root}
	parsers := map[string]FilenameParser{imageRuleFixturePlugin: tagBackfillParser{}}
	initial := fakeProber{probe: ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 30}}
	if _, err := Scan(ctx, st, initial, nil, parsers, nil, resolver, req); err != nil {
		t.Fatal(err)
	}
	fp := fingerprintAt(t, st, lib, path)
	sub := writeScanFile(t, root, "item.en.srt", []byte("caption"))
	req.Backfill = true
	h := &fakeMetadataHydrator{capability: MetadataHydrationCapability{MediaClasses: []store.MediaClass{store.MediaClassAudio}, MarkerField: "complete"}}
	for _, want := range []int{1, 0} {
		if want == 0 {
			if err := os.Rename(sub, sub+".off"); err != nil {
				t.Fatal(err)
			}
		}
		var failed atomic.Int32
		prober := poolProbeFunc(func(context.Context, string) (ffmpeg.Probe, error) {
			failed.Add(1)
			return ffmpeg.Probe{}, fmt.Errorf("temporary failure")
		})
		_, err := scanFromCheckpoint(ctx, st, prober, nil, parsers, nil, resolver, nil, map[string]MetadataHydrator{imageRuleFixturePlugin: h}, fixedGovernor(1), nil, req, jobCheckpoint{}, time.Now(), nil)
		if err != nil || failed.Load() != 1 || len(h.calls) != 0 {
			t.Fatalf("failures %d hydration %v err %v", failed.Load(), h.calls, err)
		}
		if got, err := st.MediaFileSidecarCaptions(ctx, "", fp); err != nil || len(got) != want {
			t.Errorf("sidecars = %+v want %d, %v", got, want, err)
		}
	}
}

func TestSupersededBytesAtNewPathUseFilenameFallback(t *testing.T) {
	// feature:scan-pipeline
	ctx := t.Context()
	st := storetest.Open(t)
	lib, resolver := imageRuleLibrary(t, st, []store.MediaClass{store.MediaClassAudio})
	root := t.TempDir()
	run := func(prober Prober) {
		t.Helper()
		_, err := Scan(ctx, st, prober, nil, map[string]FilenameParser{imageRuleFixturePlugin: tagBackfillParser{}}, nil, resolver, Request{LibraryID: lib, Root: root})
		if err != nil {
			t.Fatal(err)
		}
	}
	ok := fakeProber{probe: ffmpeg.Probe{AudioCodec: "mp3", DurationSeconds: 30}}
	first := writeScanFile(t, root, "a.mp3", []byte("original"))
	run(ok)
	original, err := st.MediaFileFingerprintInLibrary(ctx, lib, first)
	if err != nil || !original.OK {
		t.Fatal("missing original")
	}
	writeScanFile(t, root, "a.mp3", []byte("retagged audio"))
	run(ok)
	updated, err := st.MediaFileFingerprintInLibrary(ctx, lib, first)
	if err != nil || updated.MediaID != original.MediaID || updated.ContentFingerprint == original.ContentFingerprint {
		t.Fatalf("retag setup: %+v, %v", updated, err)
	}
	second := writeScanFile(t, root, "b.mp3", []byte("original"))
	var failed atomic.Bool
	run(poolProbeFunc(func(_ context.Context, path string) (ffmpeg.Probe, error) {
		if path == second {
			failed.Store(true)
		}
		return ffmpeg.Probe{}, fmt.Errorf("probe unavailable")
	}))
	got, err := st.MediaFileFingerprintInLibrary(ctx, lib, second)
	if !failed.Load() || err != nil || !got.OK || got.MediaID == updated.MediaID || got.ContentFingerprint != original.ContentFingerprint {
		t.Fatalf("fallback: %+v, injected %v, %v", got, failed.Load(), err)
	}
}
