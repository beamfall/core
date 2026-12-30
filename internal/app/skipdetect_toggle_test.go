package app

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/governor"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/skipdetect"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

type introStubDetector struct{}

func (introStubDetector) Method() string { return "toggle-test-intro" }

func (introStubDetector) Detect(context.Context, store.Media, string) ([]skipdetect.SegmentProposal, error) {
	return []skipdetect.SegmentProposal{{Kind: "intro", StartSeconds: 5, EndSeconds: 35, Confidence: 0.9}}, nil
}

// CORE-3080: turning detection on for an already scanned Library queues the
// existing skip-detect sweep at once, so markers appear without a rescan.
func TestEnablingSkipDetectionQueuesSweepAndProducesMarkers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	path := filepath.Join(t.TempDir(), "episode.mkv")
	if err := os.WriteFile(path, []byte("episode"), 0o600); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := store.HashMediaFileContent(path)
	if err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "episode", Container: "mkv", Codec: "h264",
		Class: store.MediaClassVideo, ContentFingerprint: fingerprint, DurationSecondsHint: 1800,
	})
	if err != nil {
		t.Fatal(err)
	}
	registry := jobs.NewRegistry(st, "toggle")
	configured := configureSkipDetectionJobs(t.TempDir(), plugin.PluginTrustRoots{}, st, ffmpeg.New(), registry, governor.New(),
		newJobWake(), slog.New(slog.NewTextHandler(io.Discard, nil)), introStubDetector{})
	observer := libraryMutationObserver{store: st, skipDetection: configured}

	if err := st.SetSkipDetectionEnabled(ctx, media.LibraryID, true, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	observer.SkipDetectionEnabled(ctx, media.LibraryID)

	queued, err := st.ListJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 || queued[0].Kind != skipdetect.SweepJobKind {
		t.Fatalf("jobs after enabling = %+v, want one %s", queued, skipdetect.SweepJobKind)
	}
	if _, err := registry.RunOne(ctx, []store.JobClass{store.JobClassBackground}, time.Now()); err != nil {
		t.Fatal(err)
	}
	markers, err := st.MarkersForMedia(ctx, media.ID, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 1 || markers[0].SegmentKind != "intro" {
		t.Fatalf("markers = %+v, want one intro without a rescan", markers)
	}
}
