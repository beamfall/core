package playback

import (
	"context"
	"os"
	"strconv"
	"testing"

	"github.com/beamfall/core/internal/apptest/testbinary"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

var shimBinary = testbinary.New(".", "../../cmd/beamfall", "beamfall")

// TestMain pins the FFmpeg tone-map, composed-recipe and audio-adjustment
// capabilities for this package's tests.
//
// FullTranscodeRefusal fails closed: an HDR source on a build that cannot run
// Beamfall's tone-map chain is refused rather than offered a transcode that
// would die at filter-graph parse. That verdict depends on whichever FFmpeg
// happens to sit on the runner's PATH, which is not what negotiation tests are
// about — they assert what playbackInfo decides GIVEN a capability. So the
// package default is "conforming build", and the tests that are about the
// capability itself state the other case explicitly via withToneMapSupport
// or withComposedRecipeSupport.
func TestMain(m *testing.M) {
	if url := os.Getenv(sourceReaderEnv); url != "" {
		os.Exit(readSourceAsHelper(url))
	}
	toneMapSupported = func(context.Context) bool { return true }
	composedRecipeSupported = func(context.Context, bool, ffmpeg.Rendition) bool { return true }
	audioAdjustSupported = func(context.Context, ffmpeg.Rendition) bool { return true }
	// The host FFmpeg decides this in production; tests opt in per case so
	// they do not depend on whether the host build has libass.
	textSubtitleBurnInSupported = func(context.Context) bool { return false }
	defer shimBinary.Close()
	m.Run()
}

// withToneMapSupport states the FFmpeg build one test means.
func withToneMapSupport(t *testing.T, supported bool) {
	t.Helper()
	previous := toneMapSupported
	toneMapSupported = func(context.Context) bool { return supported }
	t.Cleanup(func() { toneMapSupported = previous })
}

// TestFullTranscodeRefusalFailsClosedOnAnUnverifiedToneMapBuild is the wire-side
// half of the FFMPEG-TONEMAP-BT2390-INVALID-1 fix: when the host's FFmpeg cannot
// run the tone-map chain, playbackInfo must say so up front, with the same
// reason the transcoder uses, instead of handing out an HDR rendition that
// cannot be produced.
func TestFullTranscodeRefusalFailsClosedOnAnUnverifiedToneMapBuild(t *testing.T) {
	withToneMapSupport(t, false)

	hdr := []struct {
		name   string
		signal VideoSignal
	}{
		{"hdr10 pq", VideoSignal{ColorTransfer: "smpte2084"}},
		{"hlg", VideoSignal{ColorTransfer: "arib-std-b67"}},
		{"dolby vision profile 7", VideoSignal{DoViProfile: 7}},
		{"dolby vision profile 8", VideoSignal{DoViProfile: 8, DoViBLCompatID: 6}},
	}
	for _, tc := range hdr {
		if got := tc.signal.FullTranscodeRefusal(); got != ffmpeg.ToneMapRefusalUnverified {
			t.Fatalf("%s refusal = %q, want %q", tc.name, got, ffmpeg.ToneMapRefusalUnverified)
		}
	}
	if got := (VideoSignal{}).FullTranscodeRefusal(); got != "" {
		t.Fatalf("SDR refusal = %q, want none", got)
	}
	// Dolby Vision profile 5 keeps its own, more specific reason until the
	// build's own P5 probe passes (CORE-3479).
	if got := (VideoSignal{DoViProfile: 5}).FullTranscodeRefusal(); got != ffmpeg.ToneMapRefusalDoViP5 {
		t.Fatalf("Dolby Vision profile 5 refusal = %q, want %q", got, ffmpeg.ToneMapRefusalDoViP5)
	}
}

// TestFullTranscodeRefusalAllowsHDROnAVerifiedBuild is the matching positive
// control: the fail-closed gate must not simply disable HDR everywhere.
func TestFullTranscodeRefusalAllowsHDROnAVerifiedBuild(t *testing.T) {
	withToneMapSupport(t, true)
	for _, signal := range []VideoSignal{
		{ColorTransfer: "smpte2084"},
		{ColorTransfer: "arib-std-b67"},
		{DoViProfile: 8, DoViBLCompatID: 6},
	} {
		if got := signal.FullTranscodeRefusal(); got != "" {
			t.Fatalf("%+v refusal = %q on a verified build, want none", signal, got)
		}
	}
}

// withDoViP5ToneMapSupport states whether the build means to have proven the
// Dolby Vision profile 5 class.
func withDoViP5ToneMapSupport(t *testing.T, supported bool) {
	t.Helper()
	previous := toneMapDoViP5Supported
	toneMapDoViP5Supported = func(context.Context) bool { return supported }
	t.Cleanup(func() { toneMapDoViP5Supported = previous })
}

// TestDolbyVisionP5FollowsItsOwnProbe: playbackInfo refuses profile 5 with the
// transcoder's reason until the P5 probe passes, then offers the transcode the
// transcoder will run, and never on the strength of the PQ verdict alone
// (CORE-3479).
func TestDolbyVisionP5FollowsItsOwnProbe(t *testing.T) {
	withToneMapSupport(t, true)
	p5 := VideoSignal{DoViProfile: 5}
	if !p5.NeedsToneMap() {
		t.Fatal("Dolby Vision profile 5 must take the tone-map path")
	}

	withDoViP5ToneMapSupport(t, false)
	if got := p5.FullTranscodeRefusal(); got != ffmpeg.ToneMapRefusalDoViP5 {
		t.Fatalf("unproven P5 refusal = %q, want %q", got, ffmpeg.ToneMapRefusalDoViP5)
	}
	withDoViP5ToneMapSupport(t, true)
	if got := p5.FullTranscodeRefusal(); got != "" {
		t.Fatalf("proven P5 refusal = %q, want none", got)
	}
	withToneMapSupport(t, false)
	if got := p5.FullTranscodeRefusal(); got != ffmpeg.ToneMapRefusalUnverified {
		t.Fatalf("proven P5 on an unverified chain refusal = %q, want %q", got, ffmpeg.ToneMapRefusalUnverified)
	}
}

// TestDolbyVisionP5PlaybackInfoOnAProvenBuild is the allowed half of the
// cross-repo fixture's "P5 file + Pixel" case: the same source and profile get
// a transcode once the build has proven P5, and keep the wire refusal until then.
func TestDolbyVisionP5PlaybackInfoOnAProvenBuild(t *testing.T) {
	withToneMapSupport(t, true)
	pixel := CapabilityProfile{
		Containers:  []string{"mp4", "mkv"},
		VideoCodecs: []VideoCodecCap{{Codec: "hevc", Profiles: []string{"Main", "Main 10"}, MaxHeight: 2160}},
		AudioCodecs: []AudioCodecCap{{Codec: "eac3", MaxChannels: 6}, {Codec: "aac", MaxChannels: 6}},
		HDRFormats:  []string{"hdr10", "hlg"},
	}
	for _, tc := range []struct {
		proven       bool
		wantDecision Decision
		wantReason   string
	}{
		{false, DecisionUnavailable, ffmpeg.ToneMapRefusalDoViP5},
		{true, DecisionTranscode, "requires-transcode"},
	} {
		withDoViP5ToneMapSupport(t, tc.proven)
		service, st, scope := capabilityTestService(t)
		mediaID := importProbedMedia(t, st, "fp-dv-p5-proven-"+strconv.FormatBool(tc.proven), "mp4", "hevc", 1920, 1080,
			[]store.MediaFileStream{
				{Index: 0, Type: "video", Codec: "hevc", Profile: "Main 10", DoViProfile: 5},
				{Index: 1, Type: "audio", Codec: "eac3", Channels: 6},
			})
		resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: pixel})
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if resp.Decision != tc.wantDecision || resp.Reason != tc.wantReason {
			t.Fatalf("proven=%v: decision %q reason %q, want %q %q", tc.proven, resp.Decision, resp.Reason, tc.wantDecision, tc.wantReason)
		}
	}
}

// TestPlaybackRefusalReasonsComeFromTheTranscoder pins the two refusal reasons
// to the ffmpeg package's constants, so the reason a client is told and the
// reason the transcoder refuses can never drift apart.
func TestPlaybackRefusalReasonsComeFromTheTranscoder(t *testing.T) {
	if ffmpeg.ToneMapRefusalDoViP5 != "dolby-vision-p5-transcode-unavailable" {
		t.Fatalf("DoVi P5 wire reason changed: %q", ffmpeg.ToneMapRefusalDoViP5)
	}
	if ffmpeg.ToneMapRefusalUnverified != "hdr-tone-map-unverified" {
		t.Fatalf("unverified tone-map wire reason changed: %q", ffmpeg.ToneMapRefusalUnverified)
	}
}

// TestDolbyVision78KeepsTodaysSoftwareToneMapPath is the blast-radius control
// for ADR-0075 Amendment 2026-07-26 D3. The per-transfer-class split introduced
// there governs which HARDWARE backend may be certified for which class, and
// nothing else. Dolby Vision 7 and 8 have no synthesisable lavfi fixture and so
// get no hardware row, but their tone-map path is the SOFTWARE chain over the
// HDR10-compatible PQ base layer (doViBLCompatHDR10) — already covered by the
// PQ software verdict.
//
// An earlier draft of the amendment would have failed DoVi 7/8 closed
// regardless of the software verdict, refusing transcode for every DoVi 7/8
// title that transcodes today. This test is what keeps that regression out: on
// a verified build these must transcode, and DOVI_78_FIXTURE must never cause a
// runtime refusal.
func TestDolbyVision78KeepsTodaysSoftwareToneMapPath(t *testing.T) {
	withToneMapSupport(t, true)

	for _, signal := range []VideoSignal{
		{DoViProfile: 8, DoViBLCompatID: doViBLCompatHDR10, ColorTransfer: "smpte2084"},
		{DoViProfile: 7, DoViBLCompatID: doViBLCompatHDR10, ColorTransfer: "smpte2084"},
		{DoViProfile: 8, DoViBLCompatID: 0},
		{DoViProfile: 7, DoViBLCompatID: 0},
	} {
		if !signal.NeedsToneMap() {
			t.Fatalf("%+v no longer tone-maps; DoVi 7/8 must keep taking the tone-map path", signal)
		}
		if got := signal.FullTranscodeRefusal(); got != "" {
			t.Fatalf("%+v refusal = %q on a build whose SOFTWARE probe passes, want none: the hardware "+
				"fixture gap must gate only the GA claim, never a runtime refusal", signal, got)
		}
		class, classified := ffmpeg.TransferClassFor(signal.ColorTransfer, signal.DoViProfile)
		if !classified || class != ffmpeg.TransferClassDoVi78 {
			t.Fatalf("%+v classified as %q, want %q", signal, class, ffmpeg.TransferClassDoVi78)
		}
		if ffmpeg.HardwareCertifiableClass(class) {
			t.Fatalf("%+v is hardware-certifiable; DoVi 7/8 has no lavfi fixture (DOVI_78_FIXTURE)", signal)
		}
		if got := ffmpeg.SelectToneMapBackend(class, "darwin"); got != "" {
			t.Fatalf("%+v selected hardware backend %q, want the software chain", signal, got)
		}
	}

	// And the software verdict still governs: an unverified build refuses these
	// exactly as it refuses PQ and HLG.
	withToneMapSupport(t, false)
	if got := (VideoSignal{DoViProfile: 8, DoViBLCompatID: doViBLCompatHDR10}).FullTranscodeRefusal(); got != ffmpeg.ToneMapRefusalUnverified {
		t.Fatalf("DoVi 8 refusal on an unverified build = %q, want %q", got, ffmpeg.ToneMapRefusalUnverified)
	}
}

// TestFullTranscodeRefusalHonoursTheOperatorToneMapSwitch proves playbackInfo
// reports the same disabled reason the transcoder refuses with while the
// Console tone-map switch is off (CORE-1970).
func TestFullTranscodeRefusalHonoursTheOperatorToneMapSwitch(t *testing.T) {
	withToneMapSupport(t, true)
	t.Cleanup(func() { ffmpeg.SetToneMapEnabled(true) })
	ffmpeg.SetToneMapEnabled(false)
	if got := (VideoSignal{ColorTransfer: "smpte2084"}).FullTranscodeRefusal(); got != ffmpeg.ToneMapRefusalDisabled {
		t.Fatalf("disabled HDR refusal = %q, want %q", got, ffmpeg.ToneMapRefusalDisabled)
	}
	if got := (VideoSignal{}).FullTranscodeRefusal(); got != "" {
		t.Fatalf("disabled SDR refusal = %q, want none", got)
	}
	if ffmpeg.ToneMapRefusalDisabled != "hdr-tone-map-disabled" {
		t.Fatalf("disabled tone-map wire reason changed: %q", ffmpeg.ToneMapRefusalDisabled)
	}
}
