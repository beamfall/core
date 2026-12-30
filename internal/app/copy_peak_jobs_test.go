package app

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

type fakeCopyPeakStore struct {
	files []store.MediaFile
	facts []store.CopyPeakFact
}

func (f *fakeCopyPeakStore) MediaFilesForMedia(context.Context, store.MediaID, store.LibraryFilter) ([]store.MediaFile, error) {
	return f.files, nil
}

func (f *fakeCopyPeakStore) CopyPeakFactFor(_ context.Context, fp string, alg int) (store.CopyPeakFact, bool, error) {
	for _, fact := range f.facts {
		if fact.ContentFingerprint == fp && fact.Algorithm == alg {
			return fact, true, nil
		}
	}
	return store.CopyPeakFact{}, false, nil
}

func (f *fakeCopyPeakStore) PutCopyPeakFact(_ context.Context, fact store.CopyPeakFact) error {
	f.facts = append(f.facts, fact)
	return nil
}

type fakeProber struct {
	peak  ffmpeg.CopyPeak
	err   error
	calls int
}

func (p *fakeProber) ProbeCopyPeak(context.Context, string) (ffmpeg.CopyPeak, error) {
	p.calls++
	return p.peak, p.err
}

func copyPeakJob(t *testing.T, fp string) store.Job {
	t.Helper()
	payload, err := json.Marshal(copyPeakScanPayload{MediaID: "m1", Fingerprint: fp})
	if err != nil {
		t.Fatal(err)
	}
	return store.Job{Kind: copyPeakScanJobKind, Payload: payload}
}

func TestCopyPeakScanWritesFactOnlyOnSuccess(t *testing.T) {
	t.Parallel()
	st := &fakeCopyPeakStore{files: []store.MediaFile{{MediaID: "m1", Path: "/m/a.mkv", ContentFingerprint: "fp1"}}}
	probe := &fakeProber{peak: ffmpeg.CopyPeak{Algorithm: ffmpeg.CopyPeakAlgorithmVersion, PeakBitsPerSecond: 8_000_000, AverageBitsPerSecond: 3_000_000, Segments: 5, Duration: 20 * time.Second}}
	h := copyPeakScanHandler(st, probe, time.Now)

	probe.err = context.Canceled
	if _, err := h(context.Background(), copyPeakJob(t, "fp1")); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancellation", err)
	}
	if len(st.facts) != 0 {
		t.Fatalf("partial fact written on failure: %+v", st.facts)
	}

	probe.err = nil
	if _, err := h(context.Background(), copyPeakJob(t, "fp1")); err != nil {
		t.Fatal(err)
	}
	if len(st.facts) != 1 || st.facts[0].PeakBitsPerSecond != 8_000_000 {
		t.Fatalf("facts = %+v", st.facts)
	}
	// A second run finds the fact and does not rescan.
	before := probe.calls
	if _, err := h(context.Background(), copyPeakJob(t, "fp1")); err != nil || probe.calls != before {
		t.Fatalf("rescanned a measured file (calls %d -> %d, err %v)", before, probe.calls, err)
	}
}

func TestCopyPeakScanIgnoresReplacedSource(t *testing.T) {
	t.Parallel()
	st := &fakeCopyPeakStore{files: []store.MediaFile{{MediaID: "m1", Path: "/m/a.mkv", ContentFingerprint: "fp-new"}}}
	probe := &fakeProber{}
	if _, err := copyPeakScanHandler(st, probe, time.Now)(context.Background(), copyPeakJob(t, "fp-old")); err != nil {
		t.Fatal(err)
	}
	if probe.calls != 0 || len(st.facts) != 0 {
		t.Fatalf("scanned or stored for a replaced source: calls=%d facts=%+v", probe.calls, st.facts)
	}
}

func TestCopyPeakScanRejectsBadPayload(t *testing.T) {
	t.Parallel()
	h := copyPeakScanHandler(&fakeCopyPeakStore{}, &fakeProber{}, time.Now)
	if _, err := h(context.Background(), store.Job{Payload: []byte(`{}`)}); err == nil {
		t.Fatal("empty payload accepted")
	}
}
