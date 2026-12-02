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
	ctx := t.Context()
	profile := CapabilityProfile{Containers: []string{"flac", "mp4"}, DirectCodecs: []string{"flac", "h264"}}
	for _, tc := range []struct {
		name         string
		resumable    bool
		mediaClass   store.MediaClass
		deviceSkew   time.Duration
		serverAge    time.Duration
		wantRewindTo float64
	}{
		{"pausing device ahead", true, store.MediaClassAudio, 6 * time.Minute, time.Second, 88},
		{"pausing device behind", true, store.MediaClassAudio, -6 * time.Minute, time.Second, 88},
		{"older pause", true, store.MediaClassAudio, -6 * time.Minute, 10 * time.Minute, 75},
		{"server clock moved backwards", true, store.MediaClassAudio, 0, -time.Second, 90},
		{"ordinary audio", false, store.MediaClassAudio, 0, time.Second, 90},
		{"video", true, store.MediaClassVideo, 0, time.Second, 90},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mediaID := store.MediaID("media-alpha")
			if tc.mediaClass == store.MediaClassAudio {
				mediaID = importAudioOnlyMedia(t, service.store, tc.name, flacStream(44100, 16))
			}
			eventTime := time.Now().Add(tc.deviceSkew).UnixMilli()
			if err := service.store.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
				ProfileID: scope.ProfileID, MediaID: mediaID, PositionSeconds: 90, DurationSeconds: 500,
				EventTimeMS: eventTime, Paused: new(true),
			}, false, store.ResumePolicy{Class: tc.mediaClass, Override: new(true)}); err != nil {
				t.Fatal(err)
			}
			progress, ok, err := service.store.PlaybackProgressFor(ctx, scope.ProfileID, mediaID)
			if err != nil || !ok {
				t.Fatalf("read playback progress: found %t, error %v", ok, err)
			}
			service.now = func() time.Time { return progress.UpdatedAt.Add(tc.serverAge) }
			service.SetResumableAudio(func(context.Context, store.LibraryID) bool { return tc.resumable })
			info, err := service.Info(ctx, scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: profile})
			if err != nil {
				t.Fatal(err)
			}
			timeline := info.Timeline
			wantAudio := tc.resumable && tc.mediaClass == store.MediaClassAudio
			if info.Decision != "direct-play" || timeline.ResumableAudio != wantAudio || timeline.PositionSeconds != 90 {
				t.Fatalf("playback decision %q, timeline %+v, want direct play, resumable %t, position 90", info.Decision, timeline, wantAudio)
			}
			if !wantAudio {
				if timeline.PausedAtMS != 0 || timeline.PausedForMS != nil {
					t.Fatalf("unexpected pause information: %+v", timeline)
				}
				return
			}
			if timeline.PausedAtMS != eventTime || timeline.PausedForMS == nil {
				t.Fatalf("missing pause information: %+v, want timestamp %d and pause age", timeline, eventTime)
			}
			if got, want := *timeline.PausedForMS, max(0, tc.serverAge.Milliseconds()); got != want {
				t.Fatalf("pause age = %dms, want %dms", got, want)
			}
			if got := SmartRewindPosition(float64(timeline.PositionSeconds), time.Duration(*timeline.PausedForMS)*time.Millisecond); got != tc.wantRewindTo {
				t.Fatalf("rewound position = %v, want %v", got, tc.wantRewindTo)
			}
		})
	}
}
