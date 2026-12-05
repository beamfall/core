package playback

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestEncodedAudioBudgetRoundTripsThroughSignedGrant proves playbackInfo and
// the byte layer do not independently guess the audio budget. The exact audio
// profile (including adjusted copy becoming AAC) is signed into the token and
// reconstructs the same live master bandwidth.
func TestEncodedAudioBudgetRoundTripsThroughSignedGrant(t *testing.T) {
	for _, tc := range []struct {
		name       string
		audio      store.MediaFileStream
		profile    CapabilityProfile
		adjustment *PlaybackAdjustment
		wantCodec  string
		wantTop    int
	}{
		{
			name:  "surround E-AC-3",
			audio: audioStream(1, "flac", 6),
			profile: CapabilityProfile{Client: "eac3-tv", Containers: []string{"mp4"},
				VideoCodecs: []VideoCodecCap{{Codec: "h264", MaxHeight: 1080}},
				AudioCodecs: []AudioCodecCap{{Codec: "eac3", MaxChannels: 6}}},
			wantCodec: "eac3",
			wantTop:   8_576_000,
		},
		{
			name:  "adjusted copied AAC",
			audio: audioStream(1, "aac", 2),
			profile: CapabilityProfile{Client: "aac-tv", Containers: []string{"mp4"},
				VideoCodecs: []VideoCodecCap{{Codec: "h264", MaxHeight: 1080}},
				AudioCodecs: []AudioCodecCap{{Codec: "aac", MaxChannels: 2}}},
			adjustment: &PlaybackAdjustment{Tempo: 1.1},
			wantCodec:  "copy",
			wantTop:    8_320_000,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, st, scope := liveComposedService(t)
			streams := []store.MediaFileStream{videoStream("hevc", "Main 10", 0, ""), tc.audio}
			mediaID := importProbedMedia(t, st, "fp-audio-budget-"+strings.ReplaceAll(tc.name, " ", "-"), "mkv", "hevc", 1920, 1080, streams)
			resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: tc.profile, Adjustment: tc.adjustment})
			if err != nil {
				t.Fatal(err)
			}
			if resp.Decision != "transcode" || len(resp.Streams) != 1 || len(resp.Streams[0].Renditions) == 0 {
				t.Fatalf("decision = %q streams = %+v, want one HLS transcode", resp.Decision, resp.Streams)
			}
			if got := resp.Streams[0].Renditions[0].Bandwidth; got != tc.wantTop {
				t.Fatalf("playbackInfo top bandwidth = %d, want %d", got, tc.wantTop)
			}
			grant := hlsGrant(t, resp.Streams[0].Token)
			if grant.HLSAudioCodec != tc.wantCodec {
				t.Fatalf("signed audio codec = %q, want %q", grant.HLSAudioCodec, tc.wantCodec)
			}
			media, err := st.Media(context.Background(), mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
			if err != nil {
				t.Fatal(err)
			}
			files, err := st.MediaFilesForMedia(context.Background(), mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
			if err != nil || len(files) == 0 {
				t.Fatalf("media files = %v err %v", files, err)
			}
			var audioIndex *int
			if grant.AudioStreamIndex > 0 {
				index := grant.AudioStreamIndex - 1
				audioIndex = &index
			}
			key := SessionKey{SessionID: grant.SessionID, MediaID: grant.MediaID, ProfileCapability: grant.ProfileCapability}
			masterPath, err := service.sessions.FilePathShaped(context.Background(), key, files[0].Path, media.DurationSeconds, media.VideoWidth, media.VideoHeight,
				grant.AudioCopy, grant.Degraded, LadderCapsFromGrant(grant), VideoSignalFromStreams(streams), -1, HLSAudioProfileFromGrant(grant), audioIndex,
				StreamShapeFromGrant(grant, media), PriorityNormal, masterPlaylistName)
			if err != nil {
				t.Fatal(err)
			}
			master, err := os.ReadFile(filepath.Clean(masterPath))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(master), fmt.Sprintf("BANDWIDTH=%d,", tc.wantTop)) {
				t.Fatalf("live master = %q, want top BANDWIDTH=%d", master, tc.wantTop)
			}
		})
	}
}
