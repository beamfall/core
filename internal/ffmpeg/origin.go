package ffmpeg

import (
	"context"
	"io"
	"os"
)

// ProbeOrigin uses the already verified regular file as seekable stdin. No
// second path lookup or playlist/network protocol is available to the probe.
func (r *Runner) ProbeOrigin(ctx context.Context, f *os.File, name string) (Probe, error) {
	tool, err := r.resolveProbe(ctx)
	if err != nil {
		return Probe{}, err
	}
	cmd := r.hardenedCommand(ctx, tool, nil, nil, []string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams", "-protocol_whitelist", "fd", "-format_whitelist", pipeFormatAllowlist, "-fd", "0", "fd:"})
	cmd.Stdin = f
	data, _, err := r.run(ctx, cmd)
	if err != nil {
		return Probe{}, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return Probe{}, err
	}
	return parseProbe(data, name)
}
