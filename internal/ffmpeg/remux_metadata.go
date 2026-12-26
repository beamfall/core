package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// RemuxMetadata runs ffmpeg through the Runner's confined spawn seam with
// transformConfinement(src, dst) and the caller-supplied remux arguments.
func (r *Runner) RemuxMetadata(ctx context.Context, src, dst string, args []string) error {
	if err := checkPath(src); err != nil {
		return err
	}
	if err := checkPath(dst); err != nil {
		return err
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return fmt.Errorf("ffmpeg is not available: %w", err)
	}
	cmd := r.generationCommand(ctx, transformConfinement(src, dst), ffmpegPath, args...)
	if detail, err := r.runDetail(ctx, cmd); err != nil {
		return errors.Join(fmt.Errorf("ffmpeg remux metadata: %s", detail), survivedError(err))
	}
	return nil
}
