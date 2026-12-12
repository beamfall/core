package ffmpeg

import (
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestLiveWindowSegmentCount(t *testing.T) {
	for _, tc := range []struct {
		window time.Duration
		want   int
	}{
		{0, liveWindowSegments},
		{10 * time.Second, liveWindowSegments},
		{liveWindowSegments * liveSegmentSeconds * time.Second, liveWindowSegments},
		{30 * time.Minute, 450},
		{MaxLiveWindow, int(MaxLiveWindow / (liveSegmentSeconds * time.Second))},
		{24 * time.Hour, int(MaxLiveWindow / (liveSegmentSeconds * time.Second))},
	} {
		if got := liveWindowSegmentCount(tc.window); got != tc.want {
			t.Errorf("liveWindowSegmentCount(%v) = %d, want %d", tc.window, got, tc.want)
		}
	}
}

func TestLiveHLSArgsSizesThePlaylistToTheWindow(t *testing.T) {
	listSize := func(r Rendition) string {
		args := liveHLSArgs("/cache/live", r)
		i := slices.Index(args, "-hls_list_size")
		if i < 0 {
			t.Fatal("no -hls_list_size in live args")
		}
		return args[i+1]
	}
	if got := listSize(Rendition{CopyVideo: true}); got != strconv.Itoa(liveWindowSegments) {
		t.Errorf("default list size = %s, want %d", got, liveWindowSegments)
	}
	if got := listSize(Rendition{CopyVideo: true, LiveWindow: 20 * time.Minute}); got != "300" {
		t.Errorf("20m window list size = %s, want 300", got)
	}
}
