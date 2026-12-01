package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// NormalizeArtwork re-encodes an in-memory artwork upload without a
// plaintext staging file. Input probing is restricted to the inherited pipe.
func (r *Runner) NormalizeArtwork(ctx context.Context, data []byte, width int, png bool) ([]byte, error) {
	still := inspectStill(bytes.NewReader(data), int64(len(data)), "")
	if still.preview != nil {
		data = still.preview
	}
	return r.scaleArtwork(ctx, "pipe:0", "pipe", bytes.NewReader(data), confinement{}, still, width, png)
}

// ScaleArtwork renders an artwork derivative in memory for an owner-checked
// publication. Only the source directory is readable by the child.
func (r *Runner) ScaleArtwork(ctx context.Context, src string, width int, png bool) ([]byte, error) {
	return r.ScaleArtworkRotated(ctx, src, width, png, 0)
}

// ScaleArtworkRotated is ScaleArtwork with a user's clockwise orientation
// override (0, 90, 180 or 270 degrees; CORE-2991) applied after the source's
// own EXIF orientation. The source is only read, never rewritten.
func (r *Runner) ScaleArtworkRotated(ctx context.Context, src string, width int, png bool, rotation int) ([]byte, error) {
	if err := checkPath(src); err != nil {
		return nil, err
	}
	if rotation != 0 && rotationFilter(rotation) == "" {
		return nil, fmt.Errorf("invalid rotation %d", rotation)
	}
	still, err := inspectStillFile(src)
	if err != nil {
		return nil, err
	}
	still.rotation = rotation
	if still.preview != nil {
		return r.scaleArtwork(ctx, "pipe:0", "pipe", bytes.NewReader(still.preview), confinement{}, still, width, png)
	}
	return r.scaleArtwork(ctx, src, productionProtocolAllowlist, nil, readConfinement(src), still, width, png)
}

func (r *Runner) scaleArtwork(ctx context.Context, src, protocols string, input io.Reader, grant confinement, still stillSource, width int, png bool) ([]byte, error) {
	if err := checkPath(src); err != nil {
		return nil, err
	}
	args := []string{"-protocol_whitelist", protocols}
	if still.orientation != 0 {
		args = append(args, "-noautorotate")
	}
	convert := still.colour.converts() && !png
	args = append(args, "-i", src, "-frames:v", "1", "-vf", stillFilters(still, width, convert))
	data, err := r.renderArtwork(ctx, grant, input, png, args)
	if err == nil && convert {
		return jpegWithICC(data, srgbICC)
	}
	return data, err
}

// FrameArtwork grabs one video frame and returns its JPEG without writing it.
func (r *Runner) FrameArtwork(ctx context.Context, src string, atSeconds float64, width int) ([]byte, error) {
	if err := checkPath(src); err != nil {
		return nil, err
	}
	args := []string{"-ss", strconv.FormatFloat(atSeconds, 'f', 3, 64)}
	args = append(args, inputProtocolArgs()...)
	args = append(args, "-i", src, "-frames:v", "1", "-vf", fmt.Sprintf("scale=%d:-2", width))
	return r.renderArtwork(ctx, readConfinement(src), nil, false, args)
}

// EmbeddedArtwork extracts the first attached-picture stream into memory.
// A container without an attached picture returns nil bytes and no error.
func (r *Runner) EmbeddedArtwork(ctx context.Context, src string, width int) ([]byte, error) {
	probe, err := r.Probe(ctx, src)
	if err != nil || probe.embeddedArtworkStream < 0 {
		return nil, err
	}
	args := append(inputProtocolArgs(), "-i", src, "-map", "0:"+strconv.Itoa(probe.embeddedArtworkStream))
	args = append(args, "-frames:v", "1", "-vf", fmt.Sprintf("scale=min(%d\\,iw):-2", width))
	return r.renderArtwork(ctx, readConfinement(src), nil, false, args)
}

func (r *Runner) renderArtwork(ctx context.Context, grant confinement, input io.Reader, png bool, transform []string) ([]byte, error) {
	binary, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not available: %w", err)
	}
	args := append([]string{"-v", "error"}, transform...)
	if png {
		args = append(args, "-c:v", "png", "-pix_fmt", "rgba")
	} else {
		args = append(args, "-c:v", "mjpeg")
	}
	args = append(args, "-f", "image2pipe", "pipe:1")
	cmd := r.generationCommand(ctx, grant, binary, args...)
	cmd.Stdin = input
	data, stderr, err := r.run(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("ffmpeg artwork: %s: %w", strings.TrimSpace(string(stderr)), err)
	}
	if len(data) == 0 {
		return nil, errors.New("ffmpeg returned no artwork")
	}
	return data, nil
}
