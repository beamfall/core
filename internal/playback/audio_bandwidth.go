package playback

import (
	"strings"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// Audio-only rung peak (CORE-1849). The audio-only rung advertises the peak of
// the audio it actually carries, not a fixed stereo-AAC allowance, so a 5.1
// E-AC-3 or passthrough stream does not under-declare its BANDWIDTH (ADR-0010
// section 8, honest ABR).
const (
	// audioOnlyMuxAllowance is the container and segment overhead on top of
	// the audio rate. With stereo AAC it reproduces the ladder's
	// audioMuxReserve exactly.
	audioOnlyMuxAllowance = audioMuxReserve - 2*aacBitsPerChannel
	// aacBitsPerChannel and eac3BitsPerChannel bound FFmpeg's default encode
	// rate per channel. No -b:a is passed, and the defaults measure about
	// 66k (AAC) and 75k to 98k (E-AC-3) per channel.
	aacBitsPerChannel  = 64_000
	eac3BitsPerChannel = 96_000
	// Conservative codec/protocol peaks for copied audio. AAC permits at most
	// 48 output channels and 576 kbit/s per channel; AC-3, E-AC-3, TrueHD,
	// DTS core and DTS-HD MA have fixed transport maxima. These are bounds,
	// not estimates from whole-file averages (CORE-222).
	aacCopyBitsPerChannel = 576_000
	aacCopyMaxChannels    = 48
	ac3CopyMaxChannels    = 6
	eac3CopyMaxChannels   = 16
	trueHDCopyMaxChannels = 16
	dtsCopyMaxChannels    = 8
	ac3PeakBits           = 640_000
	eac3PeakBits          = 6_144_000
	trueHDPeakBits        = 18_000_000
	dtsCorePeakBits       = 1_536_000
	dtsHDMAPeakBits       = 24_500_000
)

// audioOnlyBandwidth is the peak bits/s an audio-only stream encoded with
// audio from source carries. adjusted reports a pitch or tempo adjustment,
// which re-encodes even a passthrough profile (ffmpeg Rendition.audioArgs).
func audioOnlyBandwidth(audio ffmpeg.AudioProfile, source store.MediaFileStream, adjusted bool) int {
	channels := audio.Channels
	if channels <= 0 {
		channels = 2
	}
	switch {
	case audio.Codec == "copy" && !adjusted:
		return saturatingAudioAdd(passthroughPeakBits(source), audioOnlyMuxAllowance)
	case audio.Codec == "eac3":
		return channels*eac3BitsPerChannel + audioOnlyMuxAllowance
	default:
		return channels*aacBitsPerChannel + audioOnlyMuxAllowance
	}
}

// passthroughPeakBits returns a conservative codec-specific bound for copied
// audio. Unknown codecs and malformed facts return MaxInt: they are unbounded
// for cap selection rather than guessed to be DTS-HD MA. Missing probe facts
// use the codec maximum. Source sample facts never tighten compressed-stream
// peaks: they are decoder-output properties, not measured packet evidence.
func passthroughPeakBits(source store.MediaFileStream) int {
	if source.Channels < 0 || source.SampleRate < 0 || source.BitDepth < 0 {
		return maxAudioBandwidth()
	}
	switch audioCodecFamily(source.Codec) {
	case "aac":
		channels := source.Channels
		if channels == 0 {
			channels = aacCopyMaxChannels
		}
		if channels > aacCopyMaxChannels {
			return maxAudioBandwidth()
		}
		return saturatingAudioMul(channels, aacCopyBitsPerChannel)
	case "ac3":
		if !validCopiedAudioChannels(source.Channels, ac3CopyMaxChannels) {
			return maxAudioBandwidth()
		}
		return ac3PeakBits
	case "eac3":
		if !validCopiedAudioChannels(source.Channels, eac3CopyMaxChannels) {
			return maxAudioBandwidth()
		}
		return eac3PeakBits
	case "truehd":
		if !validCopiedAudioChannels(source.Channels, trueHDCopyMaxChannels) {
			return maxAudioBandwidth()
		}
		return trueHDPeakBits
	case "dts-hd-ma":
		if !validCopiedAudioChannels(source.Channels, dtsCopyMaxChannels) {
			return maxAudioBandwidth()
		}
		return dtsHDMAPeakBits
	case "dts":
		if !validCopiedAudioChannels(source.Channels, dtsCopyMaxChannels) {
			return maxAudioBandwidth()
		}
		if dtsHDMasterAudioProfile(source.Profile) {
			return dtsHDMAPeakBits
		}
		if strings.EqualFold(strings.TrimSpace(source.Profile), "dts") {
			return dtsCorePeakBits
		}
		return maxAudioBandwidth()
	default:
		return maxAudioBandwidth()
	}
}

func validCopiedAudioChannels(channels, codecMaximum int) bool {
	return channels >= 0 && channels <= codecMaximum
}

func saturatingAudioMul(a, b int) int {
	if a < 0 || b < 0 {
		return maxAudioBandwidth()
	}
	if a == 0 || b == 0 {
		return 0
	}
	limit := maxAudioBandwidth()
	if a > limit/b {
		return limit
	}
	return a * b
}

func saturatingAudioAdd(a, b int) int {
	if a < 0 || b < 0 {
		return maxAudioBandwidth()
	}
	limit := maxAudioBandwidth()
	if a > limit-b {
		return limit
	}
	return a + b
}

func maxAudioBandwidth() int {
	return int(^uint(0) >> 1)
}

// AudioSourceStream is the audio stream an audio-only encode maps: the
// selected stream index when one is set, otherwise the first audio stream
// (ffmpeg's 0:a:0).
func AudioSourceStream(streams []store.MediaFileStream, index *int) store.MediaFileStream {
	for _, stream := range streams {
		if stream.Type != "audio" {
			continue
		}
		if index == nil || stream.Index == *index {
			return stream
		}
	}
	return store.MediaFileStream{}
}
