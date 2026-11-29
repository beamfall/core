package playback

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func TestSmartRewindPosition(t *testing.T) {
	data, err := os.ReadFile("../../contracts/listening-playback/v1/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures struct {
		RewindCases []struct {
			Name     string
			PausedMS int64
			Position float64
			Want     float64
		}
	}
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	if len(fixtures.RewindCases) == 0 {
		t.Fatal("missing rewind fixtures")
	}
	for _, tc := range fixtures.RewindCases {
		t.Run(tc.Name, func(t *testing.T) {
			got := SmartRewindPosition(tc.Position, time.Duration(tc.PausedMS)*time.Millisecond)
			if got != tc.Want {
				t.Errorf("SmartRewindPosition(%v, %dms) = %v, want %v", tc.Position, tc.PausedMS, got, tc.Want)
			}
		})
	}
}

func TestInfoPublishesSavedPauseForResumableAudio(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
	audio := importAudioOnlyMedia(t, service.store, "resumable-audio", flacStream(44100, 16))
	ctx := t.Context()
	if err := service.store.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID: scope.ProfileID, MediaID: audio, PositionSeconds: 90, DurationSeconds: 500,
		EventTimeMS: 25000, Paused: new(true),
	}, false, store.ResumePolicy{Class: store.MediaClassAudio, Override: new(true)}); err != nil {
		t.Fatal(err)
	}
	profile := CapabilityProfile{Containers: []string{"flac", "mp4"}, DirectCodecs: []string{"flac", "h264"}}
	for _, tc := range []struct {
		name      string
		mediaID   string
		resumable bool
		wantPause int64
	}{
		{"resumable audio", string(audio), true, 25000},
		{"ordinary audio", string(audio), false, 0},
		{"video", "media-alpha", true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service.SetResumableAudio(func(context.Context, store.LibraryID) bool { return tc.resumable })
			info, err := service.Info(ctx, scope, InfoRequest{MediaID: tc.mediaID, CapabilityProfile: profile})
			if err != nil {
				t.Fatal(err)
			}
			wantAudio := tc.wantPause != 0
			if info.Decision != "direct-play" || info.Timeline.ResumableAudio != wantAudio || info.Timeline.PausedAtMS != tc.wantPause {
				t.Fatalf("playback decision %q, timeline %+v, want direct play, resumable %t, pause %d", info.Decision, info.Timeline, wantAudio, tc.wantPause)
			}
			if wantAudio && info.Timeline.PositionSeconds != 90 {
				t.Fatalf("position = %d, want the canonical 90-second position", info.Timeline.PositionSeconds)
			}
		})
	}
}
