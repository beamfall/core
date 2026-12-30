//go:build unix

package ffmpeg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPreviewReapsStalledEncoderTree(t *testing.T) {
	bin := t.TempDir()
	const script = `#!/bin/sh
set -eu
trap '' TERM
sleep 30 &
echo $! > "$PID_FILE"
wait
`
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil { // #nosec G306 -- private t.TempDir encoder fixture must execute
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tc := range []struct {
		name string
		idle time.Duration
		want error
	}{
		{"no first frame", time.Second, context.DeadlineExceeded},
		{"preempted", time.Minute, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "child.pid")
			t.Setenv("PID_FILE", pidFile)
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- New().SampleClipWithIdleTimeout(ctx, "input.mp4", []float64{0}, 0.8, 640, 24, filepath.Join(dir, "output.mp4"), tc.idle)
			}()
			pid := waitForPidFile(t, pidFile)
			if tc.want == context.Canceled {
				cancel()
			}
			if err := <-done; !errors.Is(err, tc.want) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("encoder returned %v, want %v before outer timeout", err, tc.want)
			}
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
				if hlsDescendantExited(pid) {
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			t.Fatalf("preview helper %d still alive", pid)
		})
	}
}
