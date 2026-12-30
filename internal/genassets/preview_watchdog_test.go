//go:build unix

package genassets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
)

// Run the real publication and process supervision path with a deterministic
// encoder. A stalled preview must not mask the next attempt with a partial file.
//
// feature:generated-assets
// io:ffmpeg-sample-clip-with-idle-timeout
func TestPreviewClipStallAndProgressingRetry(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
set -eu
for dst do :; done
echo partial > "$dst"
echo started > "$PROBE"
if [ "$MODE" = stuck ]; then
    while :; do
        printf 'frame=1\nout_time_us=1\nprogress=continue\n'
        sleep 0.05
    done
fi
for frame in 1 2 3 4 5 6 7 8 9 10 11 12; do
    printf 'frame=%s\nout_time_us=N/A\nprogress=continue\n' "$frame"
    sleep 0.1
done
case " $* " in
    *" -progress pipe:1 "*) ;;
    *) exit 42 ;;
esac
echo complete > "$dst"
`
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil { // #nosec G306 -- private t.TempDir encoder fixture must execute
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	probe := filepath.Join(bin, "probe")
	t.Setenv("PROBE", probe)
	svc, _, fp := newTestService(t, ffmpeg.New())
	dst := svc.PreviewClipPath(fp)
	prev := previewClipTimeout
	previewClipTimeout = 700 * time.Millisecond
	t.Cleanup(func() { previewClipTimeout = prev })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	t.Setenv("MODE", "stuck")
	if err := svc.GeneratePreviewClip(ctx, "media-alpha"); !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		t.Fatalf("stalled encoder result %v, outer context %v", err, ctx.Err())
	}
	if got, err := os.ReadFile(filepath.Clean(probe)); err != nil || string(got) != "started\n" {
		t.Fatalf("encoder did not start: %q, %v", got, err)
	}
	if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial preview: %v", err)
	}
	t.Setenv("MODE", "progress")
	if err := svc.GeneratePreviewClip(ctx, "media-alpha"); err != nil {
		t.Fatalf("progressing retry: %v", err)
	}
	if got, err := os.ReadFile(filepath.Clean(dst)); err != nil || strings.TrimSpace(string(got)) != "complete" {
		t.Fatalf("published clip %q, %v", got, err)
	}
}
