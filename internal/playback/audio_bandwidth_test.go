package playback

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// TestAudioOnlyBandwidthFollowsTheAudioProfile pins CORE-1849: the audio-only
// rung's BANDWIDTH is the peak of the audio it carries, not a fixed stereo-AAC
// allowance.
func TestAudioOnlyBandwidthFollowsTheAudioProfile(t *testing.T) {
	truehd := store.MediaFileStream{Index: 0, Type: "audio", Codec: "truehd", Channels: 8, SampleRate: 48_000, BitDepth: 24}
	dtsMA := store.MediaFileStream{Index: 0, Type: "audio", Codec: "dts", Profile: "DTS-HD MA", Channels: 8, SampleRate: 192_000, BitDepth: 24}
	for _, tc := range []struct {
		name     string
		audio    ffmpeg.AudioProfile
		source   store.MediaFileStream
		adjusted bool
		want     int
	}{
		{"stereo aac keeps the ladder allowance", ffmpeg.AudioProfile{Codec: "aac", Channels: 2}, store.MediaFileStream{}, false, bandwidthFor(0)},
		{"unset channels encode stereo", ffmpeg.AudioProfile{Codec: "aac"}, store.MediaFileStream{}, false, 320_000},
		{"negative encoded channels fail closed", ffmpeg.AudioProfile{Codec: "aac", Channels: -1}, store.MediaFileStream{}, false, maxAudioBandwidth()},
		{"impossible encoded channels fail closed", ffmpeg.AudioProfile{Codec: "aac", Channels: maxAudioBandwidth()}, store.MediaFileStream{}, false, maxAudioBandwidth()},
		{"eac3 5.1", ffmpeg.AudioProfile{Codec: "eac3", Channels: 6}, store.MediaFileStream{}, false, 448_000 + 128_000},
		{"copied stereo aac uses the aac bound", ffmpeg.AudioProfile{Codec: "copy"}, audioStream(0, "aac", 2), false, 2*aacCopyBitsPerChannel + audioOnlyMuxAllowance},
		{"copied ac3 uses the ac3 bound", ffmpeg.AudioProfile{Codec: "copy"}, audioStream(0, "ac3", 6), false, ac3PeakBits + audioOnlyMuxAllowance},
		{"copied eac3 uses the eac3 bound", ffmpeg.AudioProfile{Codec: "copy"}, audioStream(0, "eac3", 6), false, eac3PeakBits + audioOnlyMuxAllowance},
		{"truehd passthrough uses the codec peak", ffmpeg.AudioProfile{Codec: "copy"}, truehd, false, trueHDPeakBits + audioOnlyMuxAllowance},
		{"dts-hd ma passthrough at the codec peak", ffmpeg.AudioProfile{Codec: "copy"}, dtsMA, false, 24_500_000 + 128_000},
		{"dts core passthrough uses the core peak", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "dts", Profile: "DTS", Channels: 6}, false, dtsCorePeakBits + audioOnlyMuxAllowance},
		{"dts-hd hra is not guessed as core", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "dts", Profile: "DTS-HD HRA", Channels: 8}, false, maxAudioBandwidth()},
		{"dts with unknown profile is unbounded", ffmpeg.AudioProfile{Codec: "copy"}, audioStream(0, "dts", 6), false, maxAudioBandwidth()},
		{"truehd passthrough with no recorded channels", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "truehd"}, false, 18_000_000 + 128_000},
		{"passthrough with unknown rate and depth uses the codec peak", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "truehd", Channels: 2}, false, trueHDPeakBits + audioOnlyMuxAllowance},
		{"passthrough with no source stream is unbounded", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{}, false, maxAudioBandwidth()},
		{"unknown copied codec is unbounded", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "mystery", Channels: 2}, false, maxAudioBandwidth()},
		{"negative copied facts are unbounded", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "aac", Channels: -1}, false, maxAudioBandwidth()},
		{"impossible positive channel count is unbounded", ffmpeg.AudioProfile{Codec: "copy"}, store.MediaFileStream{Type: "audio", Codec: "truehd", Channels: maxAudioBandwidth(), SampleRate: maxAudioBandwidth(), BitDepth: maxAudioBandwidth()}, false, maxAudioBandwidth()},
		{"adjusted passthrough is re-encoded as stereo aac", ffmpeg.AudioProfile{Codec: "copy"}, truehd, true, 320_000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := audioOnlyBandwidth(tc.audio, tc.source, tc.adjusted); got != tc.want {
				t.Fatalf("audioOnlyBandwidth = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestAudioOnlyRungFallsBackToTheLadderAllowance(t *testing.T) {
	if got := audioOnlyRung(0).Bandwidth; got != bandwidthFor(0) {
		t.Fatalf("audioOnlyRung(0).Bandwidth = %d, want %d", got, bandwidthFor(0))
	}
	if got := audioOnlyRung(704_000).Bandwidth; got != 704_000 {
		t.Fatalf("audioOnlyRung(704000).Bandwidth = %d", got)
	}
}

func TestAudioSourceStreamPicksTheMappedTrack(t *testing.T) {
	streams := []store.MediaFileStream{{Index: 0, Type: "video"}, audioStream(1, "aac", 2), audioStream(2, "truehd", 8)}
	if got := AudioSourceStream(streams, nil); got.Index != 1 {
		t.Fatalf("no selection maps stream %d, want the first audio stream 1", got.Index)
	}
	selected := 2
	if got := AudioSourceStream(streams, &selected); got.Index != 2 {
		t.Fatalf("selection 2 maps stream %d", got.Index)
	}
	missing := 9
	if got := AudioSourceStream(streams, &missing); got.Type != "" {
		t.Fatalf("missing selection maps %+v, want none", got)
	}
}

// TestAudioOnlyRenditionAdvertisesItsAudioPeak covers CORE-1849 end to end:
// the playback-info rendition and the HLS master the byte layer writes both
// advertise the audio-only peak for stereo, E-AC-3 5.1 and passthrough audio.
func TestAudioOnlyRenditionAdvertisesItsAudioPeak(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client CapabilityProfile
		stream store.MediaFileStream
		want   int
	}{
		{"stereo aac", coverArtTranscodeClient, audioStream(0, "flac", 2), 320_000},
		{"eac3 5.1", CapabilityProfile{
			Client: "beamfall-test", Containers: []string{"mp4"}, DirectCodecs: []string{"aac"},
			AudioCodecs: []AudioCodecCap{{Codec: "eac3", MaxChannels: 6}},
		}, audioStream(0, "flac", 6), 576_000},
		{"truehd passthrough", CapabilityProfile{
			Client: "beamfall-test", Containers: []string{"mp4"}, DirectCodecs: []string{"aac"}, DownstreamAudio: "passthrough",
			AudioCodecs: []AudioCodecCap{{Codec: "truehd", MaxChannels: 8}},
		}, store.MediaFileStream{Index: 0, Type: "audio", Codec: "truehd", Channels: 8, SampleRate: 48_000, BitDepth: 24}, trueHDPeakBits + audioOnlyMuxAllowance},
		{"eac3 copy", CapabilityProfile{
			Client: "beamfall-test", Containers: []string{"mp4"}, DirectCodecs: []string{"aac"},
			AudioCodecs: []AudioCodecCap{{Codec: "eac3", MaxChannels: 6}},
		}, audioStream(0, "eac3", 6), eac3PeakBits + audioOnlyMuxAllowance},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, st, scope := liveComposedService(t)
			path := filepath.Join(t.TempDir(), "track.mka")
			if err := os.WriteFile(path, []byte("beamfall audio bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			streams := []store.MediaFileStream{tc.stream}
			media, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
				LibraryID: "library-local", Path: path, Title: "Track", Container: "matroska", Codec: tc.stream.Codec,
				Class: store.MediaClassAudio, ContentFingerprint: "fp-audio-peak", DurationSecondsHint: 30, Streams: streams,
			})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(media.ID), CapabilityProfile: tc.client})
			if err != nil {
				t.Fatal(err)
			}
			want := RenditionInfo{ID: audioOnlyRungID, Bandwidth: tc.want}
			if len(resp.Streams) != 1 || resp.Streams[0].Kind != "hls" || len(resp.Streams[0].Renditions) != 1 || resp.Streams[0].Renditions[0] != want {
				t.Fatalf("decision = %q streams = %+v, want one HLS rendition %+v", resp.Decision, resp.Streams, want)
			}
			grant := hlsGrant(t, resp.Streams[0].Token)
			key := SessionKey{SessionID: grant.SessionID, MediaID: grant.MediaID, ProfileCapability: grant.ProfileCapability}
			shape := StreamShapeFromGrant(grant, media)
			shape.AudioSource = AudioSourceStream(streams, nil)
			master, err := service.sessions.FilePathShaped(context.Background(), key, path, media.DurationSeconds, media.VideoWidth, media.VideoHeight,
				grant.AudioCopy, grant.Degraded, LadderCapsFromGrant(grant), VideoSignal{}, -1, HLSAudioProfileFromGrant(grant), nil,
				shape, PriorityNormal, masterPlaylistName)
			if err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(filepath.Clean(master))
			if err != nil {
				t.Fatal(err)
			}
			if text := string(body); strings.Count(text, "#EXT-X-STREAM-INF") != 1 || !strings.Contains(text, fmt.Sprintf("BANDWIDTH=%d,", tc.want)) && !strings.Contains(text, fmt.Sprintf("BANDWIDTH=%d\n", tc.want)) {
				t.Fatalf("master = %q, want BANDWIDTH=%d", text, tc.want)
			}
		})
	}
}

// TestCopiedEAC3UsesItsOwnPeakForPolicyCaps proves CORE-222 removes both
// sides of the former DTS-HD fallback: a cap above E-AC-3's real codec bound
// keeps copy enabled, while a cap below it selects the bounded AAC fallback.
func TestCopiedEAC3UsesItsOwnPeakForPolicyCaps(t *testing.T) {
	profile := CapabilityProfile{
		Client: "beamfall-test", Containers: []string{"mp4"}, DirectCodecs: []string{"aac"},
		AudioCodecs: []AudioCodecCap{{Codec: "eac3", MaxChannels: 6}},
	}
	stream := audioStream(0, "eac3", 6)
	// 75 MB over the fixture's 120 seconds is a 5 Mbit/s source, below both
	// policy caps. The incompatible Matroska container still selects HLS.
	const sourceBytes = 75_000_000

	loose := remoteCapAudioInfo(t, 8_000_000, profile, true, "mka", sourceBytes, stream)
	if loose.Decision != "transcode" {
		t.Fatalf("loose decision = %q/%q, want transcode", loose.Decision, loose.Reason)
	}
	if got := maxRenditionBandwidth(t, loose); got != eac3PeakBits+audioOnlyMuxAllowance {
		t.Fatalf("loose E-AC-3 bandwidth = %d, want %d", got, eac3PeakBits+audioOnlyMuxAllowance)
	}
	if audio := HLSAudioProfileFromGrant(hlsGrant(t, loose.Streams[0].Token)); audio.Codec != "copy" {
		t.Fatalf("loose audio profile = %+v, want copy", audio)
	}

	tight := remoteCapAudioInfo(t, 6_000_000, profile, true, "mka", sourceBytes, stream)
	if tight.Decision != "transcode" {
		t.Fatalf("tight decision = %q/%q, want transcode", tight.Decision, tight.Reason)
	}
	if got := maxRenditionBandwidth(t, tight); got > 6_000_000 {
		t.Fatalf("tight fallback bandwidth = %d, exceeds cap", got)
	}
	if audio := HLSAudioProfileFromGrant(hlsGrant(t, tight.Streams[0].Token)); audio.Codec != "" || audio.Channels != 0 {
		t.Fatalf("tight audio profile = %+v, want default stereo AAC", audio)
	}
}
