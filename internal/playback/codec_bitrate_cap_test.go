package playback

import (
	"context"
	"reflect"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

func TestRungsForLadderAppliesPerCodecWholePeakCeilings(t *testing.T) {
	h264720 := bandwidthFor(4_000)
	hevc1440 := bandwidthFor(16_000)
	tests := []struct {
		name  string
		caps  ladderCaps
		audio ffmpeg.AudioProfile
		want  []string
	}{
		{
			name: "h264 just under drops 720p",
			caps: ladderCaps{H264MaxBitrate: h264720 - 1},
			want: []string{"480p"},
		},
		{
			name: "h264 at keeps 720p",
			caps: ladderCaps{H264MaxBitrate: h264720},
			want: []string{"720p", "480p"},
		},
		{
			name: "h264 over keeps 720p",
			caps: ladderCaps{H264MaxBitrate: h264720 + 1},
			want: []string{"720p", "480p"},
		},
		{
			name: "independent hevc and h264 ceilings",
			caps: ladderCaps{
				HEVC:            true,
				HEVCMaxBitrate:  hevc1440,
				H264MaxBitrate:  bandwidthFor(1_500),
				HEVCMaxHeight:   2160,
				ClientMaxHeight: 1080,
			},
			want: []string{"1440p-hevc", "480p"},
		},
		{
			name:  "surround audio peak participates in the cap",
			caps:  ladderCaps{H264MaxBitrate: h264720},
			audio: ffmpeg.AudioProfile{Codec: "eac3", Channels: 6},
			want:  []string{"480p"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rungs := rungsForLadderAudio(3840, 2160, tc.caps, tc.audio, false)
			got := make([]string, len(rungs))
			for i, rung := range rungs {
				got[i] = rung.ID
				if limit := rungMaxBitrate(tc.caps, rung.Codec); limit > 0 && rung.Bandwidth > limit && len(rungs) != 1 {
					t.Fatalf("rung %+v exceeds codec ceiling %d", rung, limit)
				}
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("rungs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRungsForLadderCodecCapBoundariesIncludeSelectedAudio(t *testing.T) {
	audioProfiles := []struct {
		name    string
		profile ffmpeg.AudioProfile
	}{
		{name: "stereo AAC", profile: ffmpeg.AudioProfile{Codec: "aac", Channels: 2}},
		{name: "surround EAC3", profile: ffmpeg.AudioProfile{Codec: "eac3", Channels: 6}},
	}
	codecs := []struct {
		name      string
		codec     string
		rungID    string
		videoKbps int
		caps      func(int) ladderCaps
	}{
		{
			name: "H264", codec: "h264", rungID: "720p", videoKbps: 4_000,
			caps: func(limit int) ladderCaps { return ladderCaps{H264MaxBitrate: limit} },
		},
		{
			name: "HEVC", codec: "hevc", rungID: "1440p-hevc", videoKbps: 16_000,
			caps: func(limit int) ladderCaps {
				return ladderCaps{HEVC: true, HEVCMaxHeight: 2160, HEVCMaxBitrate: limit}
			},
		},
	}
	boundaries := []struct {
		name  string
		delta int
		want  bool
	}{
		{name: "just under", delta: -1},
		{name: "at", want: true},
		{name: "over", delta: 1, want: true},
	}

	for _, codec := range codecs {
		for _, audio := range audioProfiles {
			peak := bandwidthForAudio(codec.videoKbps, audio.profile, false)
			for _, boundary := range boundaries {
				t.Run(codec.name+"/"+audio.name+"/"+boundary.name, func(t *testing.T) {
					limit := peak + boundary.delta
					rungs := rungsForLadderAudio(3840, 2160, codec.caps(limit), audio.profile, false)
					found := false
					for _, rung := range rungs {
						if rung.ID == codec.rungID {
							found = true
							gotCodec := rung.Codec
							if gotCodec == "" {
								gotCodec = "h264"
							}
							if gotCodec != codec.codec || rung.Bandwidth != peak {
								t.Fatalf("target rung = %+v, want codec %q peak %d", rung, codec.codec, peak)
							}
						}
					}
					if found != boundary.want {
						t.Fatalf("target rung present = %v, want %v; rungs = %+v", found, boundary.want, rungs)
					}
				})
			}
		}
	}
}

func TestRungsForLadderSynthesizesCapFittingFloor(t *testing.T) {
	audio := ffmpeg.AudioProfile{Codec: "aac", Channels: 2}
	cap := bandwidthForAudio(h264LadderRungs[len(h264LadderRungs)-1].VideoKbps, audio, false) - 1
	rungs := rungsForLadderAudio(1920, 1080, ladderCaps{H264MaxBitrate: cap}, audio, false)
	if len(rungs) != 1 || rungs[0].ID != "480p" || rungs[0].Bandwidth > cap || rungs[0].VideoKbps >= 1_500 {
		t.Fatalf("rungs = %+v, want one synthesized H.264 floor at or below cap %d", rungs, cap)
	}
}

func TestRungsForLadderFailsClosedWhenAudioAndMuxConsumeCap(t *testing.T) {
	for _, tc := range []struct {
		name  string
		audio ffmpeg.AudioProfile
		caps  func(int) ladderCaps
	}{
		{name: "H264 stereo AAC", audio: ffmpeg.AudioProfile{Codec: "aac", Channels: 2}, caps: func(limit int) ladderCaps {
			return ladderCaps{H264MaxBitrate: limit}
		}},
		{name: "HEVC surround EAC3", audio: ffmpeg.AudioProfile{Codec: "eac3", Channels: 6}, caps: func(limit int) ladderCaps {
			return ladderCaps{HEVC: true, HEVCMaxHeight: 2160, H264MaxBitrate: limit, HEVCMaxBitrate: limit}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cap := bandwidthForAudio(0, tc.audio, false)
			caps := tc.caps(cap)
			if got := rungsForLadderAudio(1920, 1080, caps, tc.audio, false); len(got) != 0 {
				t.Fatalf("rungs = %+v, want fail-closed empty ladder at audio/mux-only cap %d", got, cap)
			}
			if got := rungsForLadderAudio(0, 0, tc.caps(cap-1), tc.audio, false); len(got) != 0 {
				t.Fatalf("unknown-dimension rungs = %+v, want fail-closed empty ladder below audio/mux cap %d", got, cap)
			}
			grant := withHLSAudioGrant(withHLSLadderGrant(streamtoken.Grant{}, caps), tc.audio)
			if got := rungsForLadderAudio(1920, 1080, LadderCapsFromGrant(grant), HLSAudioProfileFromGrant(grant), false); len(got) != 0 {
				t.Fatalf("signed-grant rungs = %+v, want byte path to fail closed at cap %d", got, cap)
			}
		})
	}
}

func TestUnknownDimensionRungAppliesPerCodecWholePeakCeilings(t *testing.T) {
	audio := ffmpeg.AudioProfile{Codec: "eac3", Channels: 6}
	h264Peak := bandwidthForAudio(4_000, audio, false)
	hevcPeak := bandwidthForAudio(16_000, audio, false)
	tests := []struct {
		name string
		caps ladderCaps
		want string
	}{
		{name: "H264 just under", caps: ladderCaps{H264MaxBitrate: h264Peak - 1}, want: "480p"},
		{name: "H264 at", caps: ladderCaps{H264MaxBitrate: h264Peak}, want: "720p"},
		{
			name: "HEVC just under",
			caps: ladderCaps{HEVC: true, HEVCMaxHeight: 2160, HEVCMaxBitrate: hevcPeak - 1, H264MaxBitrate: bandwidthForAudio(1_500, audio, false)},
			want: "480p",
		},
		{
			name: "HEVC at",
			caps: ladderCaps{HEVC: true, HEVCMaxHeight: 2160, HEVCMaxBitrate: hevcPeak, H264MaxBitrate: bandwidthForAudio(1_500, audio, false)},
			want: "1440p",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rung, ok := unknownDimensionRungAudio(tc.caps, audio, false)
			if !ok {
				t.Fatal("unknown-dimension rung unexpectedly failed closed")
			}
			if rung.ID != tc.want {
				t.Fatalf("unknown-dimension rung = %+v, want %q", rung, tc.want)
			}
			if limit := rungMaxBitrate(tc.caps, rung.Codec); limit > 0 && rung.Bandwidth > limit {
				t.Fatalf("unknown-dimension rung %+v exceeds codec cap %d", rung, limit)
			}
		})
	}
}

func TestHLSGrantReconstructsCodecBitrateFilteredLadder(t *testing.T) {
	audio := ffmpeg.AudioProfile{Codec: "eac3", Channels: 6}
	caps := ladderCaps{
		ClientMaxHeight: 1080,
		H264MaxBitrate:  bandwidthForAudio(4_000, audio, false),
		HEVC:            true,
		HEVCMaxHeight:   2160,
		HEVCMaxBitrate:  bandwidthForAudio(16_000, audio, false),
	}
	grant := withHLSAudioGrant(withHLSLadderGrant(streamtoken.Grant{}, caps), audio)
	reconstructed := LadderCapsFromGrant(grant)
	if reconstructed != caps {
		t.Fatalf("reconstructed caps = %+v, want %+v", reconstructed, caps)
	}
	media := store.Media{VideoWidth: 3840, VideoHeight: 2160}
	infoRungs := advertisedRungs(media, caps, 0, audio, false)
	byteRungs := advertisedRungs(media, reconstructed, 0, HLSAudioProfileFromGrant(grant), false)
	if !reflect.DeepEqual(infoRungs, byteRungs) {
		t.Fatalf("playback-info rungs = %+v, byte-route rungs = %+v", infoRungs, byteRungs)
	}
}

func TestClientLadderBitrateKeepsExplicitH264Independent(t *testing.T) {
	profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{
		{Codec: "h264", MaxBitrate: 0},
		{Codec: "hevc", MaxBitrate: bandwidthFor(16_000)},
	}}
	if got := clientLadderBitrate(profile); got != 0 {
		t.Fatalf("clientLadderBitrate = %d, want explicit unlimited H.264 independent of HEVC cap", got)
	}
}

func TestPrecomputedRenditionRequiresRecordedPeakWithinCodecCap(t *testing.T) {
	peak := bandwidthFor(4_000)
	base := store.PlaybackRendition{
		ID:                 PrecomputeRenditionID("media-cap", "fp-cap", "720p"),
		MediaID:            "media-cap",
		ContentFingerprint: "fp-cap",
		Kind:               store.PlaybackRenditionKindHLS,
		Status:             store.PlaybackRenditionReady,
		RungID:             "720p",
		Codec:              "h264",
		Height:             720,
		Bandwidth:          peak,
	}
	for _, codec := range []string{"h264", "hevc"} {
		tests := []struct {
			name      string
			bandwidth int
			cap       int
			want      bool
		}{
			{name: "unbounded", bandwidth: peak, want: true},
			{name: "just under rejects", bandwidth: peak, cap: peak - 1, want: false},
			{name: "at accepts", bandwidth: peak, cap: peak, want: true},
			{name: "over accepts", bandwidth: peak, cap: peak + 1, want: true},
			{name: "unknown recorded peak rejects under cap", bandwidth: 0, cap: peak, want: false},
		}
		for _, tc := range tests {
			t.Run(codec+"/"+tc.name, func(t *testing.T) {
				r := base
				r.Codec = codec
				r.Bandwidth = tc.bandwidth
				profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{{Codec: codec, MaxHeight: 720, MaxBitrate: tc.cap}}}
				got := precomputedRenditionCompatible(context.Background(), r, profile, VideoSignal{}, false, ffmpeg.AudioProfile{}, quirkOverlay{})
				if got != tc.want {
					t.Fatalf("compatible = %v, want %v for bandwidth %d cap %d", got, tc.want, tc.bandwidth, tc.cap)
				}
			})
		}
	}
}
