package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

// LivePlaylistName is the sliding-window playlist StartLiveHLS writes in its
// output directory; LiveInitName is the fMP4 initialization segment beside it.
const (
	LivePlaylistName = "index.m3u8"
	LiveInitName     = "init.mp4"
)

// Live sliding-window shape (ADR-0244 D4): four-second segments, six in the
// playlist, and every segment older than the window deleted, so a session
// keeps no archive however long it runs.
const (
	liveSegmentSeconds = 4
	liveWindowSegments = 6
)

// MaxLiveWindow bounds the timeshift window of one live session (CORE-4449):
// segments older than the window are deleted as the encode runs, so a session's
// disk use is at most the window times the rendition's bitrate.
const MaxLiveWindow = 2 * time.Hour

// liveWindowSegmentCount is the playlist length for a timeshift window: the
// default six segments, or as many four-second segments as the window holds,
// never past MaxLiveWindow.
func liveWindowSegmentCount(window time.Duration) int {
	window = min(window, MaxLiveWindow)
	if window <= liveWindowSegments*liveSegmentSeconds*time.Second {
		return liveWindowSegments
	}
	return int(window / (liveSegmentSeconds * time.Second))
}

// liveInputProtocols admits only the stdin pipe. A live origin reaches FFmpeg
// already opened by Core through the egress SSRF gate (ADR-0244 D4): FFmpeg
// never fetches the network, never sees the origin URL, and cannot follow a
// URL embedded in the stream.
const liveInputProtocols = "pipe"

// StartLiveHLS encodes a live origin byte stream read from input into a
// sliding-window fMP4 HLS playlist in dir (LivePlaylistName). The rendition
// either remuxes (CopyVideo) or transcodes through the same encoder ladder as
// on-demand HLS. FFmpeg reads only stdin and writes only dir. The caller owns
// input: it closes it once the returned process has been stopped or has
// exited.
func (r *Runner) StartLiveHLS(ctx context.Context, input io.Reader, dir string, rendition Rendition) (*HLSProcess, error) {
	if input == nil {
		return nil, errors.New("ffmpeg: live input is required")
	}
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("ffmpeg: live output directory must be absolute")
	}
	if err := checkPath(dir); err != nil {
		return nil, err
	}
	rendition.AudioOnly = false
	if reason := rendition.toneMapRefusal(ctx); reason != "" {
		return nil, errors.New("ffmpeg: " + reason)
	}
	if !rendition.CopyVideo {
		rendition = r.launchRendition(ctx, rendition)
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not available: %w", err)
	}
	conf := confinement{ReadWrite: dedupeDirs(dir)}.withGPU(rendition.hwAccel, rendition.toneMapAccel)
	cmd := r.confinedCommand(ctx, ffmpegPath, conf, liveHLSArgs(dir, rendition))
	cmd.Stdin = input
	process, err := startHLSProcessContext(ctx, cmd, false)
	if err != nil {
		return nil, fmt.Errorf("starting ffmpeg live encode: %w", err)
	}
	return process, nil
}

// liveHLSArgs is the live encode command line: the stdin pipe in, the first
// video and audio streams mapped (either may be absent, as on a radio
// service), the client metadata strip and a sliding-window HLS out.
func liveHLSArgs(dir string, rendition Rendition) []string {
	args := []string{"-v", "error"}
	args = append(args, hlsProgressArgs()...)
	if !rendition.CopyVideo {
		args = append(args, rendition.inputArgs()...)
	}
	args = append(args,
		"-protocol_whitelist", liveInputProtocols,
		"-fflags", "+genpts+discardcorrupt",
		"-i", "pipe:0",
		"-map", "0:v:0?", "-map", "0:a:0?",
	)
	args = append(args, rendition.videoArgs()...)
	if !rendition.CopyVideo {
		keyframes := "expr:gte(t,n_forced*" + strconv.Itoa(liveSegmentSeconds) + ")"
		args = append(args, "-threads", encodeThreads(rendition.hwAccel), "-force_key_frames", keyframes)
		args = append(args, rendition.args()...)
	}
	args = append(args, rendition.audioArgs()...)
	args = append(args, clientMetadataStripArgs()...)
	return append(args,
		"-f", "hls",
		"-hls_time", strconv.Itoa(liveSegmentSeconds),
		"-hls_list_size", strconv.Itoa(liveWindowSegmentCount(rendition.LiveWindow)),
		"-hls_delete_threshold", "1",
		"-hls_segment_type", "fmp4",
		"-hls_fmp4_init_filename", LiveInitName,
		"-hls_flags", "delete_segments+temp_file+independent_segments+omit_endlist",
		"-hls_segment_filename", filepath.Join(dir, "seg%05d.m4s"),
		"--", filepath.Join(dir, LivePlaylistName),
	)
}
