package ffmpeg

import (
	"context"
	"errors"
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
	run := func(args []string, bestEffort bool) ([]byte, error) {
		args = append(args, "-protocol_whitelist", "fd", "-format_whitelist", pipeFormatAllowlist, "-fd", "0", "fd:")
		cmd := r.hardenedCommand(ctx, tool, nil, nil, args)
		cmd.Stdin = f
		data, _, err := r.run(ctx, cmd)
		if bestEffort && err != nil {
			data = nil
			err = survivedError(err)
		}
		if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
			return nil, errors.Join(err, seekErr)
		}
		return data, err
	}
	data, err := run([]string{"-v", "error", "-print_format", probeJSONFormat, "-show_format", "-show_streams"}, false)
	if err != nil {
		return Probe{}, err
	}
	probe, err := parseProbe(data, name)
	if err != nil || probe.HasVideo || probe.AudioCodec == "" {
		return probe, err
	}
	// Match the local best-effort audio probe without reopening a pathname.
	data, err = run(gaplessProbeOptions(probe.DurationSeconds), true)
	if err != nil {
		return Probe{}, err
	}
	if facts, err := parseGapless(data); err == nil {
		applyGapless(&probe, facts)
	}
	return probe, nil
}
