package scan

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestFillSkipsLegacyParserProbeWhenSampleUnverified: an unchanged-file fast
// path whose Media holds legacy parser fields is not probed when the file's
// sample could not be verified against the stored bytes, because the file may
// have been replaced and the probe's facts would land under the old
// fingerprint (CORE-2781).
func TestFillSkipsLegacyParserProbeWhenSampleUnverified(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := writeScanFile(t, root, "legacy.mkv", []byte("legacy parser bytes"))
	st := storetest.Open(t)
	req := Request{LibraryID: "library-local", Root: root}
	if _, err := Scan(ctx, st, nil, nil, nil, nil, nil, req); err != nil {
		t.Fatalf("initial scan: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	prober := &countingProber{probe: ffmpeg.Probe{Container: "matroska", VideoCodec: "h264", DurationSeconds: 60, HasVideo: true}}
	orig := sampleScanFile
	t.Cleanup(func() { sampleScanFile = orig })
	sampleScanFile = func(context.Context, string, store.SampleFingerprintCheck) (string, error) {
		return "", errors.New("unstable sample")
	}
	state := &scanWalkState{
		ctx:                ctx,
		st:                 st,
		prober:             prober,
		req:                req,
		workBudget:         make(chan struct{}, 1),
		legacyReservations: func() (map[string][]store.StoredFingerprint, error) { return nil, nil },
	}
	// A modification time off the stored one misses the stat fast path, so
	// the worker must verify the sample before it reuses the row.
	task := &workerTask{path: path, info: fileStat{size: info.Size(), modTime: info.ModTime().Add(-time.Minute)}, done: make(chan struct{})}
	state.fill(ctx, task)
	if !task.fastPath || task.err != nil {
		t.Fatalf("fill: fastPath = %v, err = %v; want the stored row reused", task.fastPath, task.err)
	}
	if prober.calls != 0 {
		t.Fatalf("unverified legacy-parser file was probed %d time(s), want 0", prober.calls)
	}

	// The initial scan had no prober, so the Media holds no duration either:
	// once the sample verifies, the same file is probed.
	sampleScanFile = orig
	task = &workerTask{path: path, info: fileStat{size: info.Size(), modTime: info.ModTime()}, done: make(chan struct{})}
	state.fill(ctx, task)
	if !task.fastPath || task.err != nil || prober.calls != 1 {
		t.Fatalf("verified fill: fastPath = %v, err = %v, probes = %d; want the stored row probed once", task.fastPath, task.err, prober.calls)
	}
}
