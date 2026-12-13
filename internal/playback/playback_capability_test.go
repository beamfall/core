package playback

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// importProbedMedia seeds one Media item with a probed per-stream inventory
// (PLAY-1 shape) and returns its derived MediaID. The richer CapabilityProfile
// reasons over these streams, so the test must persist real codec profile /
// HDR / channel data, not just the Media row's container+codec.
func importProbedMedia(t *testing.T, st *store.Store, fingerprint, container, codec string, width, height int, streams []store.MediaFileStream) store.MediaID {
	return importProbedMediaSized(t, st, fingerprint, container, codec, width, height, 0, streams)
}

func importProbedMediaSized(t *testing.T, st *store.Store, fingerprint, container, codec string, width, height int, sizeBytes int64, streams []store.MediaFileStream) store.MediaID {
	t.Helper()
	path := filepath.Join(t.TempDir(), fingerprint+".bin")
	if err := os.WriteFile(path, []byte("beamfall bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID:           "library-local",
		Path:                path,
		Title:               "Probed " + fingerprint,
		Container:           container,
		Codec:               codec,
		Class:               store.MediaClassVideo,
		ContentFingerprint:  fingerprint,
		DurationSecondsHint: 120,
		VideoWidthHint:      width,
		VideoHeightHint:     height,
		SizeBytes:           sizeBytes,
		Streams:             streams,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	return media.ID
}

func capabilityTestService(t *testing.T) (*Service, *store.Store, auth.Scope) {
	t.Helper()
	st := storetest.Open(t)
	scope, err := auth.NewService(st).Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatalf("Scope: %v", err)
	}
	now := time.Unix(100, 0).UTC()
	clock := func() time.Time { return now }
	tokens := streamtoken.NewService([]byte("test-token-key"), clock)
	svc := NewService(st, tokens, clock)
	// Wire the opaque selector so Parts carry resolvable selectors (ADR-0098
	// area 2); tests resolve them back to Version/Part coordinates.
	svc.SetSelector(NewSelectorService([]byte("test-token-key"), clock))
	return svc, st, scope
}

// videoStream / audioStream build minimal inventory rows for the table below.
func videoStream(codec, profile string, doviProfile int, colorTransfer string) store.MediaFileStream {
	return store.MediaFileStream{Index: 0, Type: "video", Codec: codec, Profile: profile, DoViProfile: doviProfile, ColorTransfer: colorTransfer}
}

func videoStreamLevel(codec, profile string, level int) store.MediaFileStream {
	return store.MediaFileStream{Index: 0, Type: "video", Codec: codec, Profile: profile, Level: level}
}

func hdr10PlusVideoStream(codec, profile string) store.MediaFileStream {
	return store.MediaFileStream{Index: 0, Type: "video", Codec: codec, Profile: profile, ColorTransfer: "smpte2084", HDR10Plus: true}
}

func audioStream(index int, codec string, channels int) store.MediaFileStream {
	return store.MediaFileStream{Index: index, Type: "audio", Codec: codec, Channels: channels}
}

// main10_1080p is the acceptance profile: HEVC Main 10 up to 1080p, no Dolby
// Vision (HDR10/HLG only), no TrueHD (E-AC-3/AAC up to 6 channels).
var main10_1080p = CapabilityProfile{
	Client:     "beamfall-test",
	Containers: []string{"mkv", "mp4"},
	VideoCodecs: []VideoCodecCap{
		{Codec: "hevc", Profiles: []string{"Main", "Main 10"}, MaxHeight: 1080},
		{Codec: "h264", Profiles: []string{"High", "Main"}, MaxHeight: 1080},
	},
	AudioCodecs: []AudioCodecCap{
		{Codec: "eac3", MaxChannels: 6},
		{Codec: "aac", MaxChannels: 6},
	},
	HDRFormats: []string{"hdr10", "hlg"},
}

func TestCanDirectPlayRichProfile(t *testing.T) {
	tests := []struct {
		name      string
		container string
		codec     string
		height    int
		streams   []store.MediaFileStream
		profile   CapabilityProfile
		want      Decision // direct-play | transcode
	}{
		{
			// The headline acceptance case: a 4K Dolby Vision TrueHD file routed
			// against the Main10-1080p profile must transcode, not false
			// direct-play. Two ceilings independently force it (resolution and
			// HDR), and TrueHD audio is a third — any one is sufficient.
			name:      "4K Dolby Vision TrueHD against Main10/1080p transcodes",
			container: "mkv",
			codec:     "hevc",
			height:    2160,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 8, "smpte2084"),
				audioStream(1, "truehd", 8),
			},
			profile: main10_1080p,
			want:    "transcode",
		},
		{
			name:      "HEVC Main10 1080p HDR10 EAC3 direct-plays",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 0, "smpte2084"),
				audioStream(1, "eac3", 6),
			},
			profile: main10_1080p,
			want:    "direct-play",
		},
		{
			name:      "resolution over ceiling alone transcodes",
			container: "mkv",
			codec:     "hevc",
			height:    2160,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 0, "smpte2084"),
				audioStream(1, "eac3", 6),
			},
			profile: main10_1080p,
			want:    "transcode",
		},
		{
			name:      "Dolby Vision alone (1080p) transcodes when DV unsupported",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 8, "smpte2084"),
				audioStream(1, "eac3", 6),
			},
			profile: main10_1080p,
			want:    "transcode",
		},
		{
			name:      "HDR10+ transcodes when only HDR10 is supported",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				hdr10PlusVideoStream("hevc", "Main 10"),
				audioStream(1, "eac3", 6),
			},
			profile: main10_1080p,
			want:    "transcode",
		},
		{
			name:      "HDR10+ direct-plays when declared",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				hdr10PlusVideoStream("hevc", "Main 10"),
				audioStream(1, "eac3", 6),
			},
			profile: CapabilityProfile{
				Client:      main10_1080p.Client,
				Containers:  main10_1080p.Containers,
				VideoCodecs: main10_1080p.VideoCodecs,
				AudioCodecs: main10_1080p.AudioCodecs,
				HDRFormats:  []string{"hdr10", "hdr10plus", "hlg"},
			},
			want: "direct-play",
		},
		{
			// Video direct-playable, audio not: copy the video, transcode
			// only the audio — not a full re-encode.
			name:      "TrueHD audio alone with playable video copies video",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 0, ""),
				audioStream(1, "truehd", 8),
			},
			profile: main10_1080p,
			want:    "direct-stream",
		},
		{
			// Audio over the channel ceiling with playable video — same audio-copy
			// path.
			name:      "audio channels over ceiling with playable video copies video",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 0, ""),
				audioStream(1, "eac3", 8),
			},
			profile: main10_1080p,
			want:    "direct-stream",
		},
		{
			name:      "codec profile not in envelope transcodes",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 12", 0, ""),
				audioStream(1, "eac3", 6),
			},
			profile: main10_1080p,
			want:    "transcode",
		},
		{
			name:      "SDR Main10 1080p with multiple audio streams direct-plays",
			container: "mkv",
			codec:     "hevc",
			height:    1080,
			streams: []store.MediaFileStream{
				videoStream("hevc", "Main 10", 0, ""),
				audioStream(1, "eac3", 6),
				audioStream(2, "aac", 2),
			},
			profile: main10_1080p,
			want:    "direct-play",
		},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			service, st, scope := capabilityTestService(t)
			// Distinct fingerprint per case keeps the imported Media isolated.
			// Index-based so the value is path-safe (case names carry slashes).
			fingerprint := fmt.Sprintf("fp-case-%d", i)
			mediaID := importProbedMedia(t, st, fingerprint, tc.container, tc.codec, tc.height*16/9, tc.height, tc.streams)

			resp, err := service.Info(context.Background(), scope, InfoRequest{
				MediaID:           string(mediaID),
				CapabilityProfile: tc.profile,
			})
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if resp.Decision != tc.want {
				t.Fatalf("Decision = %q, want %q", resp.Decision, tc.want)
			}
		})
	}
}

func TestCapabilityProfileTierUsesEnvelopeUnderStableClientIdentity(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-tiered-profile", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "eac3", 6),
	})

	low := main10_1080p
	low.Client = "beamfall-roku"
	low.Tier = "legacy"
	low.VideoCodecs = []VideoCodecCap{{Codec: "h264", Profiles: []string{"High"}, MaxHeight: 1080}}
	high := main10_1080p
	high.Client = low.Client
	high.Tier = "current"

	for _, tc := range []struct {
		name    string
		profile CapabilityProfile
		want    Decision
	}{
		{name: "low tier transcodes from its envelope", profile: low, want: "transcode"},
		{name: "high tier direct-plays from its envelope", profile: high, want: "direct-play"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := service.Info(context.Background(), scope, InfoRequest{
				MediaID:           string(mediaID),
				CapabilityProfile: tc.profile,
			})
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if resp.Decision != tc.want {
				t.Fatalf("Decision = %q, want %q", resp.Decision, tc.want)
			}
		})
	}
}

// TestCapabilityProfileIdentityStringsDoNotDecide is the converse of the test
// above and closes the other half of the ADR-0156 §4 proof: holding the
// declared envelope fixed and varying only the identity strings
// (Client/Tier) must not move the verdict. Together the two tests pin the
// decision to the envelope alone — a policy branch keyed on a client or tier
// name would red exactly one of them. (Quirk overlays are the one sanctioned
// tier-keyed mechanism; none is registered on this Service, so the direct-play
// path here is envelope-only.)
func TestCapabilityProfileIdentityStringsDoNotDecide(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-identity-invariant", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "eac3", 6),
	})

	// One envelope, many identities — including names a client-name policy
	// branch would plausibly key on.
	identities := []struct{ client, tier string }{
		{client: "beamfall-test", tier: ""},
		{client: "beamfall-roku", tier: "legacy"},
		{client: "beamfall-roku", tier: "current"},
		{client: "beamfall-tv", tier: "legacy"},
		{client: "unknown-client", tier: "unknown-tier"},
	}

	const want = "direct-play"
	for _, id := range identities {
		t.Run(id.client+"/"+id.tier, func(t *testing.T) {
			profile := main10_1080p
			profile.Client = id.client
			profile.Tier = id.tier

			resp, err := service.Info(context.Background(), scope, InfoRequest{
				MediaID:           string(mediaID),
				CapabilityProfile: profile,
			})
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if resp.Decision != want {
				t.Fatalf("Decision = %q, want %q — identity strings must not move the verdict for a fixed envelope", resp.Decision, want)
			}
		})
	}
}

func TestCanDirectPlayUsesKnownBitrateCeiling(t *testing.T) {
	// 90 MB over the 120 second fixture duration is a 6,000,000 bit/s source.
	media := store.Media{
		Container:       "mkv",
		Codec:           "hevc",
		DurationSeconds: 120,
		VideoWidth:      1920,
		VideoHeight:     1080,
	}
	file := store.MediaFile{SizeBytes: 90_000_000}
	streams := []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "eac3", 6),
	}
	profile := main10_1080p
	profile.VideoCodecs = []VideoCodecCap{{Codec: "hevc", Profiles: []string{"Main 10"}, MaxHeight: 1080, MaxBitrate: 5_000_000}}

	if canDirectPlay(media, file, streams, profile, nil, quirkOverlay{}) {
		t.Fatal("canDirectPlay = true, want false (known bitrate exceeds cap)")
	}
}

func TestCanDirectPlayUsesCodecLevelCeiling(t *testing.T) {
	media := store.Media{Container: "mkv", Codec: "hevc", VideoHeight: 1080}
	streams := []store.MediaFileStream{
		videoStreamLevel("hevc", "Main 10", 153),
		audioStream(1, "eac3", 6),
	}
	profile := main10_1080p
	profile.VideoCodecs = []VideoCodecCap{{Codec: "hevc", Profiles: []string{"Main 10"}, MaxHeight: 1080, MaxLevel: 120}}

	if canDirectPlay(media, store.MediaFile{}, streams, profile, nil, quirkOverlay{}) {
		t.Fatal("canDirectPlay = true, want false (source codec level exceeds cap)")
	}
}

func TestCanDirectPlayPreservesUnknownHDRCapability(t *testing.T) {
	media := store.Media{Container: "mkv", Codec: "hevc", VideoHeight: 1080}
	streams := []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, "smpte2084"),
		audioStream(1, "eac3", 6),
	}
	profile := main10_1080p
	profile.HDRFormats = nil

	if !canDirectPlay(media, store.MediaFile{}, streams, profile, nil, quirkOverlay{}) {
		t.Fatal("canDirectPlay = false, want true when profile omits HDRFormats")
	}
}

func TestSubtitleFormatsCompatibility(t *testing.T) {
	selectedPGS := 1
	streams := []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc", Profile: "Main 10"},
		{Index: 1, Type: "subtitle", Codec: "hdmv_pgs_subtitle", Forced: true},
	}
	if !subtitleFormatsCompatible(streams, CapabilityProfile{}, nil, quirkOverlay{}) {
		t.Fatal("unselected subtitles must preserve legacy compatibility")
	}
	if subtitleFormatsCompatible(streams, CapabilityProfile{SubtitleFormats: []string{"srt", "webvtt"}}, &selectedPGS, quirkOverlay{}) {
		t.Fatal("PGS stream reported compatible with text-only subtitle profile")
	}
	if !subtitleFormatsCompatible(streams, CapabilityProfile{SubtitleFormats: []string{"pgs"}}, &selectedPGS, quirkOverlay{}) {
		t.Fatal("PGS stream reported incompatible with PGS-capable profile")
	}
}

func TestCanDirectPlayUsesSubtitleFormats(t *testing.T) {
	selectedPGS := 2
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-subtitle-gate", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "eac3", 6),
		{Index: selectedPGS, Type: "subtitle", Codec: "hdmv_pgs_subtitle", Forced: true},
	})
	profile := main10_1080p
	profile.HDRFormats = nil
	profile.SubtitleFormats = []string{"srt", "webvtt"}

	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           string(mediaID),
		CapabilityProfile: profile,
	})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "direct-play" {
		t.Fatalf("Decision = %q, want direct-play when the unsupported PGS track is unselected", resp.Decision)
	}

	resp, err = service.Info(context.Background(), scope, InfoRequest{
		MediaID:               string(mediaID),
		CapabilityProfile:     profile,
		SelectedSubtitleIndex: &selectedPGS,
	})
	if err != nil {
		t.Fatalf("Info with selected PGS: %v", err)
	}
	if resp.Decision != "transcode" {
		t.Fatalf("Decision = %q, want transcode for selected unsupported PGS subtitle", resp.Decision)
	}
	grant, err := service.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaHLS)
	if err != nil {
		t.Fatalf("HLS token: %v", err)
	}
	if got := grant.BurnSubtitleIndex - 1; got != selectedPGS {
		t.Fatalf("BurnSubtitleIndex = %d, want %d", got, selectedPGS)
	}
}

func TestCanDirectPlayUsesDownstreamAudioHint(t *testing.T) {
	streams := []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "eac3", 6),
	}
	profile := main10_1080p
	profile.DownstreamAudio = "stereo"

	if canDirectPlay(store.Media{Container: "mkv", Codec: "hevc", VideoHeight: 1080}, store.MediaFile{}, streams, profile, nil, quirkOverlay{}) {
		t.Fatal("canDirectPlay = true, want false for 6-channel audio into stereo downstream")
	}
}

func TestHLSAudioProfileTargetsEAC3WhenDeclared(t *testing.T) {
	audio := hlsAudioProfile(CapabilityProfile{
		AudioCodecs:     []AudioCodecCap{{Codec: "aac", MaxChannels: 2}, {Codec: "eac3", MaxChannels: 6}},
		DownstreamAudio: "passthrough",
	}, nil, -1, LoudnessData{}, false, quirkOverlay{})
	if audio.Codec != "eac3" || audio.Channels != 6 {
		t.Fatalf("audio profile = %+v, want eac3 5.1", audio)
	}
}

func TestHLSAudioProfileUsesAACStereoFloorForStereoSink(t *testing.T) {
	audio := hlsAudioProfile(CapabilityProfile{
		AudioCodecs:     []AudioCodecCap{{Codec: "eac3", MaxChannels: 6}},
		DownstreamAudio: "stereo",
	}, nil, -1, LoudnessData{}, false, quirkOverlay{})
	if audio.Codec != "aac" || audio.Channels != 2 {
		t.Fatalf("audio profile = %+v, want aac stereo floor", audio)
	}
}

// TestHLSAudioProfileTargetSelection is the CORE-1628 target table: which
// transcode codec a declared audio envelope selects for a source stream.
func TestHLSAudioProfileTargetSelection(t *testing.T) {
	flacSource := store.MediaFileStream{Index: 1, Type: "audio", Codec: "flac", Channels: 2, SampleRate: 44100}
	hiRes := store.MediaFileStream{Index: 1, Type: "audio", Codec: "flac", Channels: 2, SampleRate: 192000}
	dtsSource := audioStream(1, "dts", 6)
	mp3Source := store.MediaFileStream{Index: 1, Type: "audio", Codec: "mp3", Channels: 2, SampleRate: 44100}
	caps := func(downstream string, codecs ...string) CapabilityProfile {
		p := CapabilityProfile{DownstreamAudio: downstream}
		for _, codec := range codecs {
			p.AudioCodecs = append(p.AudioCodecs, AudioCodecCap{Codec: codec, MaxChannels: 6})
		}
		return p
	}
	cases := []struct {
		name     string
		profile  CapabilityProfile
		source   store.MediaFileStream
		overlay  quirkOverlay
		want     string
		channels int
	}{
		{"nothing declared", caps(""), mp3Source, quirkOverlay{}, "aac", 2},
		{"aac only", caps("", "aac"), mp3Source, quirkOverlay{}, "aac", 2},
		{"eac3 for multichannel", caps("passthrough", "aac", "eac3"), dtsSource, quirkOverlay{}, "eac3", 6},
		{"eac3 outranks opus", caps("passthrough", "opus", "eac3"), dtsSource, quirkOverlay{}, "eac3", 6},
		{"opus when aac is not declared", caps("", "opus"), mp3Source, quirkOverlay{}, "opus", 2},
		{"aac outranks opus", caps("", "aac", "opus"), mp3Source, quirkOverlay{}, "aac", 2},
		{"opus denied falls back to aac", caps("", "opus"), mp3Source, quirkOverlay{DenyAudioCodecs: []string{"opus"}}, "aac", 2},
		{"flac for a lossless source", caps("", "aac", "flac"), flacSource, quirkOverlay{}, "flac", 2},
		{"flac outranks opus", caps("", "opus", "flac"), flacSource, quirkOverlay{}, "flac", 2},
		{"flac needs a lossless source", caps("", "aac", "flac"), mp3Source, quirkOverlay{}, "aac", 2},
		{"flac is not offered above 96 kHz", caps("", "aac", "flac"), hiRes, quirkOverlay{}, "aac", 2},
		{"flac not declared stays aac", caps("", "aac"), flacSource, quirkOverlay{}, "aac", 2},
		{"flac denied falls back to aac", caps("", "aac", "flac"), flacSource, quirkOverlay{DenyAudioCodecs: []string{"flac"}}, "aac", 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := hlsAudioProfile(tc.profile, []store.MediaFileStream{tc.source}, tc.source.Index, LoudnessData{}, true, tc.overlay)
			if got.Codec != tc.want || got.Channels != tc.channels {
				t.Fatalf("audio profile = %+v, want %s with %d channels", got, tc.want, tc.channels)
			}
		})
	}
}

// TestHLSAudioTargetAccountingIsBounded checks that the new targets are
// admitted by master bandwidth accounting rather than failing closed.
func TestHLSAudioTargetAccountingIsBounded(t *testing.T) {
	for _, codec := range []string{"opus", "flac"} {
		if got := bandwidthForAudio(0, ffmpeg.AudioProfile{Codec: codec, Channels: 2}, false); got <= 0 || got == math.MaxInt {
			t.Fatalf("%s bandwidth = %d, want a finite positive budget", codec, got)
		}
	}
}

func TestHLSAudioGrantCarriesGainOnlyWithMeasurement(t *testing.T) {
	measured := hlsAudioProfile(CapabilityProfile{}, nil, -1, LoudnessData{GainDB: -3.5}, true, quirkOverlay{})
	grant := withHLSAudioGrant(streamtoken.Grant{}, measured)
	if grant.HLSAudioGainDB == nil || *grant.HLSAudioGainDB != -3.5 {
		t.Fatalf("gain grant = %v, want -3.5", grant.HLSAudioGainDB)
	}

	unmeasured := hlsAudioProfile(CapabilityProfile{}, nil, -1, LoudnessData{GainDB: -3.5}, false, quirkOverlay{})
	grant = withHLSAudioGrant(streamtoken.Grant{}, unmeasured)
	if grant.HLSAudioGainDB != nil {
		t.Fatalf("unmeasured gain grant = %v, want nil", grant.HLSAudioGainDB)
	}
}

func TestHLSAudioProfileUsesPassthroughOnlyForAVRHint(t *testing.T) {
	streams := []store.MediaFileStream{audioStream(1, "truehd", 8)}
	profile := CapabilityProfile{
		AudioCodecs:     []AudioCodecCap{{Codec: "truehd", MaxChannels: 8}},
		DownstreamAudio: "passthrough",
	}
	if got := hlsAudioProfile(profile, streams, 1, LoudnessData{}, false, quirkOverlay{}); got.Codec != "copy" {
		t.Fatalf("passthrough audio profile = %+v, want bitstream copy", got)
	}

	profile.DownstreamAudio = "stereo"
	if got := hlsAudioProfile(profile, streams, 1, LoudnessData{}, false, quirkOverlay{}); got.Codec == "copy" {
		t.Fatalf("stereo audio profile = %+v, want PCM/downmix branch", got)
	}
}

func TestDTSHDMAPassthroughRequiresMasterAudioProfile(t *testing.T) {
	profile := CapabilityProfile{
		AudioCodecs:     []AudioCodecCap{{Codec: "dts-hd-ma", MaxChannels: 8}},
		DownstreamAudio: "passthrough",
	}
	ma := []store.MediaFileStream{audioStream(1, "dts", 8)}
	ma[0].Profile = "DTS-HD MA"
	if !audioDirectPlayable(ma, profile) {
		t.Fatal("DTS-HD MA stream was not accepted for declared passthrough profile")
	}

	core := []store.MediaFileStream{audioStream(1, "dts", 6)}
	core[0].Profile = "DTS"
	if audioDirectPlayable(core, profile) {
		t.Fatal("plain DTS matched dts-hd-ma passthrough profile")
	}

	dtsOnly := profile
	dtsOnly.AudioCodecs = []AudioCodecCap{{Codec: "dts", MaxChannels: 6}}
	if audioDirectPlayable(ma, dtsOnly) {
		t.Fatal("DTS-HD MA matched plain DTS profile")
	}
}

// TestAudioOnlyTranscodeDecision is the PLAY-3 acceptance case: a
// direct-playable video (HEVC Main 10, 1080p, SDR) with audio the profile
// cannot decode (TrueHD) resolves to direct-stream mode carrying an HLS choice
// whose single rendition is the audio-copy rung — not a full video re-encode.
func TestAudioOnlyTranscodeDecision(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-audio-copy", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "truehd", 8),
	})

	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           string(mediaID),
		CapabilityProfile: main10_1080p,
	})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "direct-stream" {
		t.Fatalf("Decision = %q, want direct-stream (video direct-playable, audio not)", resp.Decision)
	}
	if len(resp.Streams) != 1 {
		t.Fatalf("Streams = %d, want exactly the audio-copy choice", len(resp.Streams))
	}
	choice := resp.Streams[0]
	if choice.Kind != "hls" {
		t.Fatalf("choice.Kind = %q, want hls", choice.Kind)
	}
	if len(choice.Renditions) != 1 || choice.Renditions[0].ID != audioCopyRungID {
		t.Fatalf("renditions = %v, want one %q rung", choice.Renditions, audioCopyRungID)
	}
	// The audio-copy rung must drive an -c:v copy ffmpeg rendition — the rung
	// the decision selects is the one the session builds its Rendition from.
	rung, ok := audioCopyRungFor(ffmpeg.AudioProfile{}, false, ladderCaps{CopyPeakBPS: 5_000_000, CopyPeakAlgorithm: ffmpeg.CopyPeakAlgorithmVersion})
	if !ok || !rung.CopyVideo {
		t.Fatal("audioCopyRung must set CopyVideo so the ffmpeg rendition copies the video")
	}
}

// TestTranscodeLadderClippedToClientCeiling is the production wire-up for the
// capability-honest ladder: a 1080p source that must transcode
// for a client whose declared decode ceiling is 480p gets a ladder clipped to
// 480p — the advertised renditions never exceed what the client can play, not
// the full source ladder. The container mismatch forces the transcode verdict,
// so the HLS choice is the lone stream and its Renditions are the clipped
// ladder built at hlsChoice from the in-hand CapabilityProfile.
func TestTranscodeLadderClippedToClientCeiling(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	// A 1080p HEVC file in an mkv the client cannot direct-play (its containers
	// are mp4-only), forcing a full transcode.
	mediaID := importProbedMedia(t, st, "fp-clip-480", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		audioStream(1, "aac", 2),
	})
	// Client decodes only up to 480p (the tightest VideoCodecCap.MaxHeight).
	profile := CapabilityProfile{
		Client:     "low-ceiling-tv",
		Containers: []string{"mp4"},
		VideoCodecs: []VideoCodecCap{
			{Codec: "hevc", MaxHeight: 480},
			{Codec: "h264", MaxHeight: 480},
		},
		AudioCodecs: []AudioCodecCap{{Codec: "aac", MaxChannels: 6}},
	}

	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           string(mediaID),
		CapabilityProfile: profile,
	})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "transcode" {
		t.Fatalf("Decision = %q, want transcode (container mismatch forces it)", resp.Decision)
	}
	if len(resp.Streams) != 1 {
		t.Fatalf("Streams = %d, want exactly the HLS transcode choice", len(resp.Streams))
	}
	rungs := resp.Streams[0].Renditions
	if len(rungs) != 1 || rungs[0].Height != 480 {
		t.Fatalf("renditions = %v, want a single 480p rung clipped to the client ceiling (not the full 1080p source ladder)", rungs)
	}
}

type hevcCapableTranscoder struct {
	fakeTranscoder
}

func (*hevcCapableTranscoder) SupportsTranscodeCodec(codec string) bool {
	return codec == "hevc"
}

func TestTranscodeLadderAddsHEVC4KRungWithClientCapAndHardware(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	sessions := newTestSessions(t, &hevcCapableTranscoder{}, t.TempDir(), nil)
	defer sessions.Close()
	service.SetSessions(sessions)

	mediaID := importProbedMedia(t, st, "fp-clip-4k-hevc", "mkv", "h264", 3840, 2160, []store.MediaFileStream{
		videoStream("h264", "High", 0, ""),
		audioStream(1, "aac", 2),
	})
	profile := CapabilityProfile{
		Client:     "hevc-4k-tv",
		Containers: []string{"mp4"},
		VideoCodecs: []VideoCodecCap{
			{Codec: "hevc", MaxHeight: 2160, MaxBitrate: bandwidthFor(25_000)},
			{Codec: "h264", MaxHeight: 1080, MaxBitrate: bandwidthFor(8_000)},
		},
		AudioCodecs: []AudioCodecCap{{Codec: "aac", MaxChannels: 6}},
	}

	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           string(mediaID),
		CapabilityProfile: profile,
	})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "transcode" {
		t.Fatalf("Decision = %q, want transcode", resp.Decision)
	}
	rungs := resp.Streams[0].Renditions
	if len(rungs) == 0 || rungs[0].ID != "2160p-hevc" || rungs[0].Height != 2160 || rungs[0].Bandwidth != 25_256_000 {
		t.Fatalf("renditions = %v, want leading 2160p HEVC rung", rungs)
	}
	grant, err := service.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaHLS)
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if !grant.HLSHEVC || grant.HLSHEVCMaxHeight != 2160 || grant.HLSClientMaxHeight != 1080 ||
		grant.HLSHEVCMaxBitrate != bandwidthFor(25_000) || grant.HLSH264MaxBitrate != bandwidthFor(8_000) {
		t.Fatalf("grant ladder caps = %+v, want independent HEVC/H.264 height and bitrate caps", grant)
	}
}

// TestCanDirectPlayLegacyProfileUnchanged guards the floor: a profile that
// declares only {Containers, DirectCodecs} (the pre-PLAY-2 wire shape) is
// judged exactly as before, ignoring the stream inventory.
func TestCanDirectPlayLegacyProfileUnchanged(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	// A 4K DV TrueHD file — would transcode under a rich profile, but the legacy
	// profile only checks container+codec membership.
	mediaID := importProbedMedia(t, st, "fp-legacy", "mp4", "h264", 3840, 2160, []store.MediaFileStream{
		videoStream("h264", "High", 8, "smpte2084"),
		audioStream(1, "truehd", 8),
	})

	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID:           string(mediaID),
		CapabilityProfile: CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}},
	})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "direct-play" {
		t.Fatalf("Decision = %q, want direct-play (legacy profile is unchanged)", resp.Decision)
	}
}

// TestAudioOnlyLegacyProfileJudgedByDirectCodecs pins CORE-1143: a profile
// without an audio envelope leaves audioDirectPlayable ungated, so an
// audio-only item with recorded streams is still judged by DirectCodecs.
func TestAudioOnlyLegacyProfileJudgedByDirectCodecs(t *testing.T) {
	media := store.Media{Class: store.MediaClassAudio, Container: "flac", Codec: "flac"}
	streams := []store.MediaFileStream{{Type: "audio", Codec: "flac", Channels: 2}}
	legacy := CapabilityProfile{Containers: []string{"flac"}, DirectCodecs: []string{"aac", "mp3"}}
	if canDirectPlay(media, store.MediaFile{}, streams, legacy, nil, quirkOverlay{}) {
		t.Fatal("legacy profile without flac in DirectCodecs direct-plays a flac track")
	}
	legacy.DirectCodecs = append(legacy.DirectCodecs, "flac")
	if !canDirectPlay(media, store.MediaFile{}, streams, legacy, nil, quirkOverlay{}) {
		t.Fatal("legacy profile declaring flac in DirectCodecs cannot direct-play a flac track")
	}
	enveloped := CapabilityProfile{
		Containers:  []string{"flac"},
		VideoCodecs: []VideoCodecCap{{Codec: "h264"}},
		AudioCodecs: []AudioCodecCap{{Codec: "flac"}},
	}
	if !canDirectPlay(media, store.MediaFile{}, streams, enveloped, nil, quirkOverlay{}) {
		t.Fatal("audio envelope declaring flac cannot direct-play a flac track")
	}
}

// TestAudioCodecFamilyFoldsLinearPCM pins CORE-0409: ffprobe's concrete
// linear-PCM names fold to the wire token "pcm"; companded PCM and every
// other codec keep the normalizedAudioCodec spelling.
func TestAudioCodecFamilyFoldsLinearPCM(t *testing.T) {
	for _, tc := range []struct{ codec, want string }{
		{"pcm_s16le", "pcm"},
		{"pcm_s24le", "pcm"},
		{"pcm_s16be", "pcm"},
		{"pcm_f32le", "pcm"},
		{"pcm_bluray", "pcm"},
		{"PCM", "pcm"},
		{"pcm_alaw", "pcm-alaw"},
		{"pcm_mulaw", "pcm-mulaw"},
		{"flac", "flac"},
		{"dts-ma", "dts-hd-ma"},
	} {
		if got := audioCodecFamily(tc.codec); got != tc.want {
			t.Errorf("audioCodecFamily(%q) = %q, want %q", tc.codec, got, tc.want)
		}
	}
}

// TestPCMTrackDirectPlaysAgainstDeclaredPCM is CORE-0409's acceptance: a
// pcm_s24le track direct-plays against a profile declaring "pcm" and
// transcodes against one that does not, on the audio envelope and on the
// legacy DirectCodecs profile alike.
func TestPCMTrackDirectPlaysAgainstDeclaredPCM(t *testing.T) {
	for _, codec := range []string{"pcm_s16le", "pcm_s24le", "pcm_s16be", "pcm_f32le"} {
		media := store.Media{Class: store.MediaClassAudio, Container: "wav", Codec: codec}
		streams := []store.MediaFileStream{{Type: "audio", Codec: codec, Channels: 2}}
		enveloped := CapabilityProfile{
			Containers:  []string{"wav", "aiff"},
			VideoCodecs: []VideoCodecCap{{Codec: "h264"}},
			AudioCodecs: []AudioCodecCap{{Codec: "pcm", MaxChannels: 8}},
		}
		legacy := CapabilityProfile{Containers: []string{"wav", "aiff"}, DirectCodecs: []string{"h264", "pcm"}}
		for name, profile := range map[string]CapabilityProfile{"envelope": enveloped, "legacy": legacy} {
			if !canDirectPlay(media, store.MediaFile{}, streams, profile, nil, quirkOverlay{}) {
				t.Errorf("%s profile declaring pcm cannot direct-play a %s track", name, codec)
			}
			if !canDirectPlay(media, store.MediaFile{}, nil, profile, nil, quirkOverlay{}) {
				t.Errorf("%s profile declaring pcm cannot direct-play a probe-less %s track", name, codec)
			}
		}
		enveloped.AudioCodecs = []AudioCodecCap{{Codec: "flac", MaxChannels: 8}}
		legacy.DirectCodecs = []string{"h264", "flac"}
		for name, profile := range map[string]CapabilityProfile{"envelope": enveloped, "legacy": legacy} {
			if canDirectPlay(media, store.MediaFile{}, streams, profile, nil, quirkOverlay{}) {
				t.Errorf("%s profile without pcm direct-plays a %s track", name, codec)
			}
		}
	}
	mulaw := store.Media{Class: store.MediaClassAudio, Container: "wav", Codec: "pcm_mulaw"}
	legacy := CapabilityProfile{Containers: []string{"wav"}, DirectCodecs: []string{"pcm"}}
	if canDirectPlay(mulaw, store.MediaFile{}, []store.MediaFileStream{{Type: "audio", Codec: "pcm_mulaw", Channels: 1}}, legacy, nil, quirkOverlay{}) {
		t.Error("mu-law track direct-plays against a linear-PCM declaration")
	}
}

// browserProfile mirrors what the web client probes: mp4/webm containers, H.264 and AAC, no
// mkv. Pinned here because the over-transcode it exposed (CORE-1145) lives in the server's
// reading of exactly this shape.
var browserProfile = CapabilityProfile{
	Client:          "beamfall-web",
	Containers:      []string{"mp4", "webm", "mp3"},
	DirectCodecs:    []string{"h264"},
	VideoCodecs:     []VideoCodecCap{{Codec: "h264", Profiles: []string{"High", "Main"}, MaxHeight: 1080}},
	AudioCodecs:     []AudioCodecCap{{Codec: "aac", MaxChannels: 2}, {Codec: "mp3", MaxChannels: 2}},
	SubtitleFormats: []string{"srt", "webvtt"},
	DownstreamAudio: "stereo",
}

// TestUndeclaredContainerWithPlayableStreamsRemuxes: an mkv whose H.264 and AAC the browser
// decodes is a container-only mismatch. ADR-0010 §2 makes that a direct-stream remux, not a
// re-encode.
func TestUndeclaredContainerWithPlayableStreamsRemuxes(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-mkv-remux", "matroska", "h264", 1920, 1080, []store.MediaFileStream{
		videoStream("h264", "High", 0, ""),
		audioStream(1, "aac", 2),
	})
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: browserProfile})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "direct-stream" || resp.Reason != "container-remux" {
		t.Fatalf("Decision/Reason = %q/%q, want direct-stream/container-remux", resp.Decision, resp.Reason)
	}
	if len(resp.Streams) != 1 || len(resp.Streams[0].Renditions) != 1 || resp.Streams[0].Renditions[0].ID != audioCopyRungID {
		t.Fatalf("streams = %+v, want the single video-copy rung", resp.Streams)
	}
}

// appleOverlayProfile mirrors the tvOS/iPhone AVPlayer profile (beamfall-apple-ui
// ApplePlaybackProfiles): mp4-family containers, H.264/HEVC and AAC, and no
// subtitleFormats. Those clients draw every text track from its WebVTT caption
// URL as an overlay (CORE-1670), so they must not declare "ass": that would get
// them the raw-ASS sidecar their WebVTT parser cannot read.
var appleOverlayProfile = CapabilityProfile{
	Client:       "beamfall-tvos-avplayer-v1",
	Containers:   []string{"mp4", "m4v", "mov"},
	DirectCodecs: []string{"h264", "hevc", "aac"},
}

// TestOverlayCaptionProfileKeepsVideoCopyForSelectedASS pins CORE-1670: an
// anime-shaped mkv (H.264, AAC, muxed ASS and PGS) on the Apple overlay profile
// keeps the video-copy remux with the ASS track selected and hands it out as a
// flattened WebVTT caption URL. Only the selected PGS track re-encodes video,
// with the track burned in.
func TestOverlayCaptionProfileKeepsVideoCopyForSelectedASS(t *testing.T) {
	assIndex, pgsIndex := 2, 3
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-mkv-ass-overlay", "matroska", "h264", 1920, 1080, []store.MediaFileStream{
		videoStream("h264", "High", 0, ""),
		audioStream(1, "aac", 2),
		{Index: assIndex, Type: "subtitle", Codec: "ass", Language: "eng"},
		{Index: pgsIndex, Type: "subtitle", Codec: "hdmv_pgs_subtitle", Language: "eng"},
	})

	resp, err := service.Info(context.Background(), scope, InfoRequest{
		MediaID: string(mediaID), CapabilityProfile: appleOverlayProfile, SelectedSubtitleIndex: &assIndex,
	})
	if err != nil {
		t.Fatalf("Info with ASS: %v", err)
	}
	if resp.Decision != "direct-stream" || resp.Reason != "container-remux" {
		t.Fatalf("Decision/Reason = %q/%q, want direct-stream/container-remux with ASS selected", resp.Decision, resp.Reason)
	}
	if len(resp.Streams) != 1 || len(resp.Streams[0].Renditions) != 1 || resp.Streams[0].Renditions[0].ID != audioCopyRungID {
		t.Fatalf("streams = %+v, want the single video-copy rung", resp.Streams)
	}
	grant, err := service.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaHLS)
	if err != nil {
		t.Fatalf("HLS token: %v", err)
	}
	if grant.BurnSubtitleIndex != 0 {
		t.Fatalf("BurnSubtitleIndex = %d, want no burn-in for a text track", grant.BurnSubtitleIndex)
	}
	var ass *CaptionTrack
	for i := range resp.CaptionTracks {
		if track := &resp.CaptionTracks[i]; track.StreamIndex != nil && *track.StreamIndex == assIndex {
			ass = track
		}
	}
	if ass == nil || !strings.HasSuffix(ass.URL, fmt.Sprintf("/%d.vtt", assIndex)) {
		t.Fatalf("ASS caption track = %+v, want a flattened /%d.vtt URL", ass, assIndex)
	}

	resp, err = service.Info(context.Background(), scope, InfoRequest{
		MediaID: string(mediaID), CapabilityProfile: appleOverlayProfile, SelectedSubtitleIndex: &pgsIndex,
	})
	if err != nil {
		t.Fatalf("Info with PGS: %v", err)
	}
	if resp.Decision != "transcode" {
		t.Fatalf("Decision = %q (%q), want transcode to burn in the selected PGS track", resp.Decision, resp.Reason)
	}
	grant, err = service.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaHLS)
	if err != nil {
		t.Fatalf("HLS token: %v", err)
	}
	if got := grant.BurnSubtitleIndex - 1; got != pgsIndex {
		t.Fatalf("BurnSubtitleIndex = %d, want %d", got, pgsIndex)
	}
}

// TestUndeclaredContainerStillTranscodesWhenRemuxIsNotHonest pins the cases the remux must
// not take: an undecodable video codec, a source with no recorded video stream, and HDR10+
// metadata a container swap would drop.
func TestUndeclaredContainerStillTranscodesWhenRemuxIsNotHonest(t *testing.T) {
	cases := []struct {
		name    string
		codec   string
		streams []store.MediaFileStream
	}{
		{"video codec the client cannot decode", "hevc", []store.MediaFileStream{videoStream("hevc", "Main", 0, ""), audioStream(1, "aac", 2)}},
		{"no recorded streams", "h264", nil},
		{"hdr10plus source", "h264", []store.MediaFileStream{hdr10PlusVideoStream("h264", "High"), audioStream(1, "aac", 2)}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, st, scope := capabilityTestService(t)
			mediaID := importProbedMedia(t, st, "fp-mkv-no-remux-"+strconv.Itoa(i), "matroska", tc.codec, 1920, 1080, tc.streams)
			resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: browserProfile})
			if err != nil {
				t.Fatalf("Info: %v", err)
			}
			if resp.Decision != "transcode" {
				t.Fatalf("Decision = %q (%q), want transcode", resp.Decision, resp.Reason)
			}
		})
	}
}

// TestAudioItemIsJudgedByItsAudioNotVideoCodecs: an mp3 against a profile that declares video
// codecs and mp3 audio direct-plays; the media's audio codec is not a video codec.
func TestAudioItemIsJudgedByItsAudioNotVideoCodecs(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	path := filepath.Join(t.TempDir(), "song.mp3")
	if err := os.WriteFile(path, []byte("beamfall audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	audio, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "Song", Container: "mp3", Codec: "mp3",
		Class: store.MediaClassAudio, ContentFingerprint: "fp-audio-direct",
		Streams: []store.MediaFileStream{audioStream(0, "mp3", 2)},
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(audio.ID), CapabilityProfile: browserProfile})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "direct-play" {
		t.Fatalf("Decision = %q (%q), want direct-play", resp.Decision, resp.Reason)
	}

	// An audio codec the profile omits still transcodes.
	noMP3 := browserProfile
	noMP3.AudioCodecs = []AudioCodecCap{{Codec: "aac", MaxChannels: 2}}
	resp, err = service.Info(context.Background(), scope, InfoRequest{MediaID: string(audio.ID), CapabilityProfile: noMP3})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision == "direct-play" {
		t.Fatalf("Decision = direct-play for an undeclared audio codec")
	}
}

func TestHLSAudioProfileBoundsPositiveGainByTruePeak(t *testing.T) {
	for name, tc := range map[string]struct{ gain, peak, want float64 }{
		"headroom allows the gain": {gain: 3, peak: -8, want: 3},
		"gain capped at headroom":  {gain: 6, peak: -4, want: 3},
		"no headroom":              {gain: 4, peak: -0.5, want: 0},
		"attenuation untouched":    {gain: -5, peak: 2, want: -5},
	} {
		audio := hlsAudioProfile(CapabilityProfile{}, nil, -1, LoudnessData{GainDB: tc.gain, TruePeakDBTP: tc.peak}, true, quirkOverlay{})
		if audio.GainDB == nil || *audio.GainDB != tc.want {
			t.Errorf("%s: gain = %v, want %v", name, audio.GainDB, tc.want)
		}
	}
}
