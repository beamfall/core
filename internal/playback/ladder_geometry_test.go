package playback

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
)

func TestLadderGeometry(t *testing.T) {
	for _, tc := range []struct{ w, h, limit, wantW, wantH int }{
		{3840, 1600, 0, 1920, 800}, {1920, 1080, 479, 850, 478}, {0, 0, 479, 0, 478},
		{640, 359, 0, 638, 358}, {1080, 1920, 720, 406, 720}, {1920, 800, 360, 854, 356},
	} {
		r := rungsForClient(tc.w, tc.h, tc.limit)
		if len(r) == 0 || r[0].Height != tc.wantH || r[0].Width != tc.wantW {
			t.Errorf("%+v got %+v", tc, r)
		}
		for _, v := range r {
			if v.Width > v.MaxWidth || v.Height%2 != 0 || v.Width%2 != 0 {
				t.Errorf("outside box %+v", v)
			}
		}
	}
	for _, size := range [][2]int{{0, 0}, {1920, 1080}} {
		if r := rungsForClient(size[0], size[1], 1); len(r) != 0 {
			t.Errorf("impossible ceiling produced %+v", r)
		}
	}
}

func TestLadderMatchesEncodedSegment(t *testing.T) {
	for _, bin := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(err)
		}
	}
	for _, tc := range []struct {
		w, h, limit   int
		id, want, sar string
	}{
		{1920, 1080, 0, "480p", "854x480", "1:1"},
		{3840, 1600, 0, "1080p", "1920x800", "1:1"},
		{1920, 1080, 479, "478p", "850x478", "1:1"},
		{720, 480, 0, "480p", "852x480", "32:27"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "source.mp4")
			cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", fmt.Sprintf("color=s=%dx%d:r=2:d=4", tc.w, tc.h), "-vf", "setsar="+strings.ReplaceAll(tc.sar, ":", "/"), "-c:v", "libx264", "-preset", "ultrafast", "-threads", "2", src)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("fixture %v %s", err, out)
			}
			s := newTestSessions(t, ffmpeg.New(), t.TempDir(), nil)
			defer s.Close()
			key := SessionKey{SessionID: "geometry", MediaID: "fixture"}
			get := func(name string) []byte {
				path, err := s.FilePathPriorityWithBurnSubtitleAudioLadder(context.Background(), key, src, 4, tc.w, tc.h, false, false, ladderCaps{ClientMaxHeight: tc.limit}, VideoSignal{SampleAspectRatio: tc.sar}, -1, ffmpeg.AudioProfile{}, PriorityNormal, name)
				if err != nil {
					t.Fatal(err)
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			master := string(get(masterPlaylistName))
			if !strings.Contains(master, "RESOLUTION="+tc.want+",") {
				t.Fatalf("want %s in %s", tc.want, master)
			}
			segment := get(tc.id + "/seg00000.m4s")
			probe := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=s=x:p=0", "pipe:0")
			probe.Stdin = bytes.NewReader(append(get(tc.id+"/init.mp4"), segment...))
			if out, err := probe.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != tc.want {
				t.Fatalf("encoded %s (%v), want %s", out, err, tc.want)
			}
		})
	}
}
