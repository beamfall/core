package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSoftwareH264CodecsTagMatchesRealInitSegment encodes with the pinned
// libx264 arguments and reads the avcC box of the fMP4 init segment, so the
// CODECS value the HLS master advertises is the one the encoder writes.
func TestSoftwareH264CodecsTagMatchesRealInitSegment(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	r := New()
	for _, height := range []int{480, 720, 1080} {
		dir := t.TempDir()
		out := filepath.Join(dir, "init.mp4")
		args := []string{
			"-v", "error", "-y",
			"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=30:duration=1",
		}
		args = append(args, Rendition{Height: height}.videoArgs()...)
		args = append(args, "-frames:v", "5", "-movflags", "empty_moov+default_base_moof+frag_keyframe", "-f", "mp4", out)
		if combined, err := r.hardenedCommand(context.Background(), "ffmpeg", nil, []string{dir}, args).CombinedOutput(); err != nil {
			t.Fatalf("height %d encode: %v\n%s", height, err, combined)
		}
		data, err := os.ReadFile(out) //nolint:gosec // the test reads its own temp file
		if err != nil {
			t.Fatal(err)
		}
		i := bytes.Index(data, []byte("avcC"))
		if i < 0 || len(data) < i+8 {
			t.Fatalf("height %d: no avcC box in init segment", height)
		}
		// avcC: version, profile_idc, profile_compatibility, level_idc.
		got := fmt.Sprintf("avc1.%02x%02x%02x", data[i+5], data[i+6], data[i+7])
		if got != SoftwareH264CodecsTag {
			t.Errorf("height %d: init segment codec = %s, want %s", height, got, SoftwareH264CodecsTag)
		}
	}
}
