package playback

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

func TestAudioCopyRungRequiresValidEvidence(t *testing.T) {
	aac := ffmpeg.AudioProfile{Codec: "aac", Channels: 2}
	alg := ffmpeg.CopyPeakAlgorithmVersion
	for name, caps := range map[string]ladderCaps{
		"absent":      {},
		"zero":        {CopyPeakBPS: 0, CopyPeakAlgorithm: alg},
		"negative":    {CopyPeakBPS: -1, CopyPeakAlgorithm: alg},
		"foreign alg": {CopyPeakBPS: 5_000_000, CopyPeakAlgorithm: alg + 1},
		"no alg":      {CopyPeakBPS: 5_000_000},
	} {
		if _, ok := audioCopyRungFor(aac, false, caps); ok {
			t.Errorf("%s: evidence accepted", name)
		}
		if rungs := rungsForSession(1920, 1080, true, false, caps, aac, ffmpeg.AudioAdjust{}); rungs != nil {
			t.Errorf("%s: byte layer built rungs %v without evidence", name, rungs)
		}
	}
	rung, ok := audioCopyRungFor(aac, false, ladderCaps{CopyPeakBPS: 5_000_000, CopyPeakAlgorithm: alg})
	if !ok || rung.Bandwidth != 5_000_000+encodedAudioMuxBudget(aac, false) || !rung.CopyVideo {
		t.Fatalf("rung = %+v ok=%v", rung, ok)
	}
	huge, ok := audioCopyRungFor(aac, false, ladderCaps{CopyPeakBPS: math.MaxInt64, CopyPeakAlgorithm: alg})
	if !ok || huge.Bandwidth != math.MaxInt {
		t.Fatalf("max-int evidence = %+v ok=%v, want saturation", huge, ok)
	}
}

func TestAudioCopyChoiceWithoutEvidenceTranscodesAndRequestsScan(t *testing.T) {
	realCopyPeakFacts(t)
	service, st, scope := capabilityTestService(t)
	var requested []string
	service.SetCopyPeakScanner(func(_ context.Context, _ store.MediaID, fp string) { requested = append(requested, fp) })
	mediaID := importProbedMedia(t, st, "fp-peak-gate", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "truehd", 8),
	})
	info := func() InfoResponse {
		t.Helper()
		resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: main10_1080p})
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		return resp
	}

	resp := info()
	for _, stream := range resp.Streams {
		for _, r := range stream.Renditions {
			if r.ID == audioCopyRungID {
				t.Fatalf("copy rung advertised without evidence: %+v", resp.Streams)
			}
		}
	}
	if len(requested) != 1 || requested[0] != "fp-peak-gate" {
		t.Fatalf("scan requests = %v, want one for the fingerprint", requested)
	}

	if err := st.PutCopyPeakFact(context.Background(), store.CopyPeakFact{
		ContentFingerprint: "fp-peak-gate", Algorithm: ffmpeg.CopyPeakAlgorithmVersion,
		PeakBitsPerSecond: 7_000_000, AverageBitsPerSec: 3_000_000, Segments: 10, Duration: time.Minute, MeasuredAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	resp = info()
	if len(resp.Streams) != 1 || len(resp.Streams[0].Renditions) != 1 || resp.Streams[0].Renditions[0].ID != audioCopyRungID {
		t.Fatalf("with evidence: %+v, want one audio-copy rung", resp.Streams)
	}
	if got := resp.Streams[0].Renditions[0].Bandwidth; got < 7_000_000 {
		t.Fatalf("advertised bandwidth %d is below the measured peak", got)
	}
}

func TestCopyPeakEvidenceNeedsEveryPart(t *testing.T) {
	realCopyPeakFacts(t)
	service, st, _ := capabilityTestService(t)
	ctx := context.Background()
	put := func(fp string, peak int64, alg int) {
		t.Helper()
		if alg == 0 {
			alg = ffmpeg.CopyPeakAlgorithmVersion
		}
		if err := st.PutCopyPeakFact(ctx, store.CopyPeakFact{ContentFingerprint: fp, Algorithm: alg, PeakBitsPerSecond: peak, Segments: 1, Duration: time.Second, MeasuredAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	put("fp-a", 4_000_000, 0)
	parts := []PartInfo{{file: store.MediaFile{ContentFingerprint: "fp-a"}}, {file: store.MediaFile{ContentFingerprint: "fp-b"}}}
	if _, ok := service.withCopyPeakEvidence(ctx, streamtoken.Grant{}, store.Media{}, store.MediaFile{}, parts); ok {
		t.Fatal("evidence accepted with one Part unmeasured")
	}
	put("fp-b", 9_000_000, 0)
	grant, ok := service.withCopyPeakEvidence(ctx, streamtoken.Grant{}, store.Media{}, store.MediaFile{}, parts)
	if !ok || grant.HLSCopyPeakBPS != 9_000_000 || grant.HLSCopyPeakAlgorithm != ffmpeg.CopyPeakAlgorithmVersion {
		t.Fatalf("grant = %+v ok=%v, want the largest Part peak", grant, ok)
	}
	if _, ok := service.withCopyPeakEvidence(ctx, streamtoken.Grant{}, store.Media{}, store.MediaFile{ContentFingerprint: "fp-replaced"}, nil); ok {
		t.Fatal("evidence for a replaced file (new fingerprint) accepted")
	}
}
