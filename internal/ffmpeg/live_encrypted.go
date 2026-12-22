package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// EncryptedLiveEndpoint is one encrypted live run's loopback endpoint
// (ADR-0236): FFmpeg reads the plaintext source from Source and uploads its
// init segment, media segments and playlist under Output. Source carries the
// run's token, which Secret repeats so diagnostics can redact it. Output is
// either unix:<dir>, a directory of Unix sockets with one socket per output
// file (CORE-3940), or an HTTP PUT base carrying the token. Timeout bounds a
// blocked source read; zero means the pipe default.
type EncryptedLiveEndpoint struct {
	Source  string
	Output  string
	Secret  string
	Timeout time.Duration
}

// UploadedLiveEndpoint is an ordinary file-source transcode's loopback-only
// output: unix:<dir> or an HTTP PUT base, as in EncryptedLiveEndpoint. Core
// admits and atomically publishes every HLS upload before it reaches
// scratch; FFmpeg retains read-only access to the source path.
type UploadedLiveEndpoint struct {
	Output string
	Secret string
}

// StartUploadedHLS is StartHLS with a mutable event playlist and every output
// file uploaded through the pre-publication sink.
func (r *Runner) StartUploadedHLS(ctx context.Context, src string, ep UploadedLiveEndpoint, rendition Rendition) (*HLSProcess, error) {
	return r.startUploadedHLSProcess(ctx, src, ep, rendition, func(io segmentIO, rendition Rendition) []string {
		out, _ := parseUploadOutput(ep.Output) // validated by startUploadedHLSProcess
		io.outputArgs = uploadedHLSOutputArgs(ep.Output, out)
		return hlsArgsForIO(io, rendition)
	})
}

// uploadedHLSOutputArgs is StartUploadedHLS's muxer tail: the client metadata
// strip (as in hlsMuxArgs), an event playlist and the upload sink's outputs.
func uploadedHLSOutputArgs(output string, out uploadOutput) []string {
	args := append(clientMetadataStripArgs(),
		"-f", "hls",
		"-hls_time", "4",
		"-hls_playlist_type", "event",
		"-hls_flags", "independent_segments",
		"-hls_segment_type", "fmp4",
		"-hls_fmp4_init_filename", "init.mp4",
	)
	args = append(args, out.protocolArgs()...)
	return append(args,
		"-hls_segment_filename", output+"/seg%05d.m4s",
		"--", output+"/index.m3u8",
	)
}

// singleScaleArgs bounds the simple 720p filter graph on Apple silicon
// (CORE-4668). A host-wide worker pool per stream competes with x264
// during concurrent playback. Leave decoder and encoder budgets unchanged.
func singleScaleArgs(r Rendition, goos, arch string) []string {
	if goos != "darwin" || arch != "arm64" || r.Height != 720 || r.hwAccel != "" || !multiRungShape(r) {
		return nil
	}
	if r.SourceVideoCodec != "h264" || r.SourceVideoBitDepth != 8 || (r.VideoCodec != "" && r.VideoCodec != "h264") ||
		r.needsToneMap() || interlacedFieldOrder(r.FieldOrder) || nonSquareSampleAspect(r.SampleAspectRatio) {
		return nil
	}
	return []string{"-filter_threads", "2"}
}

// uploadedSegmentIO keeps faster motion search opt-in. On the balanced
// software 720p rung this saves CPU at the cost of larger segments.
func uploadedSegmentIO(io segmentIO, r Rendition, goos, arch string) segmentIO {
	filters := singleScaleArgs(r, goos, arch)
	if len(filters) == 0 {
		return io
	}
	io.inputOptions = append(io.inputOptions, filters...)
	if r.PreferThroughput && r.VideoKbps == 4000 && (r.quality == "" || r.quality == QualityBalanced) {
		io.outputArgs = append([]string{"-x264-params", "subme=1:me=dia"}, io.outputArgs...)
	}
	return io
}

// StartUploadedHLSSegments is StartHLSSegments with an upload output sink.
// The source remains a confined file, while no scratch path is writable by
// the child process itself.
func (r *Runner) StartUploadedHLSSegments(ctx context.Context, src string, ep UploadedLiveEndpoint, startSegment, segmentSeconds int, rendition Rendition) (*HLSProcess, error) {
	if startSegment < 0 || segmentSeconds <= 0 {
		return nil, fmt.Errorf("ffmpeg: invalid segment start %d of %ds", startSegment, segmentSeconds)
	}
	return r.startUploadedHLSProcess(ctx, src, ep, rendition, func(io segmentIO, rendition Rendition) []string {
		io = uploadedSegmentIO(io, rendition, runtime.GOOS, runtime.GOARCH)
		return segmentArgsFor(io, startSegment, segmentSeconds, rendition)
	})
}

// StartUploadedHLSKeyframeSegments is StartHLSKeyframeSegments with the same
// pre-publication output boundary as StartUploadedHLSSegments.
func (r *Runner) StartUploadedHLSKeyframeSegments(ctx context.Context, src string, ep UploadedLiveEndpoint, startSegment int, start time.Duration, rendition Rendition) (*HLSProcess, error) {
	if !rendition.CopyVideo || !rendition.adjust.IsZero() || startSegment < 0 || start < 0 {
		return nil, errors.New("ffmpeg: invalid uploaded keyframe segment request")
	}
	return r.startUploadedHLSProcess(ctx, src, ep, rendition, func(io segmentIO, rendition Rendition) []string {
		return keyframeSegmentArgsFor(io, startSegment, start, rendition)
	})
}

func (r *Runner) startUploadedHLSProcess(ctx context.Context, src string, ep UploadedLiveEndpoint, rendition Rendition, buildArgs func(segmentIO, Rendition) []string) (*HLSProcess, error) {
	if err := checkPath(src); err != nil {
		return nil, err
	}
	if _, ok := rendition.Picture(); ok {
		return nil, errors.New("ffmpeg: uploaded HLS does not yet carry composed pictures")
	}
	if reason := rendition.toneMapRefusal(ctx); reason != "" {
		return nil, errors.New("ffmpeg: " + reason)
	}
	if !rendition.AudioOnly {
		rendition = r.launchRendition(ctx, rendition)
	}
	out, err := parseUploadOutput(ep.Output)
	if err != nil {
		return nil, err
	}
	io := segmentIO{
		input:        src,
		inputOptions: inputProtocolArgs(),
		outputArgs:   out.segmentOutputArgs(),
	}
	args := buildArgs(io, rendition)
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not available: %w", err)
	}
	conf := readConfinement(src).withGPU(rendition.hwAccel, rendition.toneMapAccel).withBurnText(rendition)
	conf.LoopbackPort, conf.UnixSocketDir = out.port, out.unixDir
	cmd := r.confinedCommand(ctx, ffmpegPath, conf, args)
	cmd.Env = pipeEnv(os.Environ())
	// An HTTP output URL carries a bearer token. Withhold stderr so FFmpeg
	// can never reflect it into logs on an HTTP failure.
	process, err := startWithheldHLSProcessContext(ctx, cmd)
	if err != nil {
		return nil, fmt.Errorf("starting ffmpeg transcode: %s", redactSecret(err.Error(), ep.Secret))
	}
	return process, nil
}

// uploadOutput is a validated upload output: a directory of Unix sockets
// (unixDir) or a loopback HTTP PUT base (port).
type uploadOutput struct {
	base    string
	port    int
	unixDir string
}

// parseUploadOutput accepts unix:<dir>, with dir absolute, clean and in the
// pipe path alphabet, or an HTTP base loopbackPort accepts, without a
// trailing slash.
func parseUploadOutput(output string) (uploadOutput, error) {
	if dir, ok := strings.CutPrefix(output, "unix:"); ok {
		if dir == "/" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !pipePathAllowed(dir) {
			return uploadOutput{}, errPipeInput
		}
		return uploadOutput{base: output, unixDir: dir}, nil
	}
	port, err := loopbackPort(output + "/")
	if err != nil || strings.HasSuffix(output, "/") {
		return uploadOutput{}, errPipeInput
	}
	return uploadOutput{base: output, port: port}, nil
}

// protocolArgs restricts the HLS muxer's output to the output's protocol.
// The output gets its own allowlist (ADR-0236 D5); temp_file applies only to
// the file protocol.
// Upload sinks accept only audio/video media and playlists. Without -sn,
// FFmpeg can auto-select embedded text and try to open unbound WebVTT
// sockets. Output-only -sn leaves subtitle burn-in filters intact.
func (o uploadOutput) protocolArgs() []string {
	if o.unixDir != "" {
		return []string{"-sn", "-protocol_whitelist", "unix"}
	}
	return []string{"-sn", "-method", "PUT", "-protocol_whitelist", pipeProtocolAllowlist}
}

// segmentOutputArgs are the output arguments of a segment run.
func (o uploadOutput) segmentOutputArgs() []string {
	return append(o.protocolArgs(),
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", o.base+"/seg%05d.m4s",
		"--", o.base+"/live.m3u8",
	)
}

// ErrEncryptedLiveShape refuses a rendition the encrypted plane does not carry
// for 1.0: a burned-in subtitle or a composed picture (ADR-0236 D4).
var ErrEncryptedLiveShape = errors.New("ffmpeg: this stream shape is not available on an encrypted Library")

// StartEncryptedHLSSegments is StartHLSSegments for an Encrypted Library: the
// same segmenting, numbering and timestamps, but FFmpeg keeps no path at all.
// It reads the source from the endpoint and uploads every output file to it,
// under the pipe confinement (no writable path, one loopback port). Only
// software decoders, encoders and tone-mapping run, because a hardware device
// sits outside that confinement.
func (r *Runner) StartEncryptedHLSSegments(ctx context.Context, ep EncryptedLiveEndpoint, startSegment, segmentSeconds int, rendition Rendition) (*HLSProcess, error) {
	return r.startEncryptedHLSSegments(ctx, runtime.GOOS, ep, startSegment, segmentSeconds, rendition)
}

func (r *Runner) startEncryptedHLSSegments(ctx context.Context, goos string, ep EncryptedLiveEndpoint, startSegment, segmentSeconds int, rendition Rendition) (*HLSProcess, error) {
	args, port, unixDir, err := encryptedSegmentArgsContext(ctx, ep, startSegment, segmentSeconds, r.withQuality(rendition))
	if err != nil {
		return nil, err
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not available: %w", err)
	}
	// Live playback is not niced: a viewer is waiting on it.
	toolArgs, err := pipeArgsForToolContext(ctx, ffmpegPath, args)
	if err != nil {
		return nil, err
	}
	cmd, err := r.loopbackCommand(ctx, goos, port, unixDir, ffmpegPath, toolArgs)
	if err != nil {
		return nil, err
	}
	cmd.Env = pipeEnv(os.Environ())
	process, err := startWithheldHLSProcessContext(ctx, cmd)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		return nil, fmt.Errorf("starting ffmpeg transcode: %s", redactSecret(err.Error(), ep.Secret))
	}
	return process, nil
}

// startWithheldHLSProcess starts cmd with its stderr discarded, so nothing the
// process writes there reaches a log (see HLSProcess.stderrWithheld).
func startWithheldHLSProcess(cmd *exec.Cmd) (*HLSProcess, error) {
	return startWithheldHLSProcessContext(context.Background(), cmd)
}

func startWithheldHLSProcessContext(ctx context.Context, cmd *exec.Cmd) (*HLSProcess, error) {
	cmd.Stderr = io.Discard
	cmd.WaitDelay = hlsStderrWaitDelay
	return startHLSProcessContext(ctx, cmd, true)
}

// encryptedSegmentArgs validates the endpoint and the rendition and builds the
// argv. It returns the endpoint's port for the sandbox grant.
func encryptedSegmentArgs(ep EncryptedLiveEndpoint, startSegment, segmentSeconds int, rendition Rendition) ([]string, int, error) {
	args, port, _, err := encryptedSegmentArgsContext(context.Background(), ep, startSegment, segmentSeconds, rendition)
	return args, port, err
}

// encryptedSegmentArgsContext is encryptedSegmentArgs that also returns the
// output's Unix socket directory, if it has one, for the sandbox grant.
func encryptedSegmentArgsContext(ctx context.Context, ep EncryptedLiveEndpoint, startSegment, segmentSeconds int, rendition Rendition) ([]string, int, string, error) {
	if _, ok := rendition.Picture(); ok {
		return nil, 0, "", ErrEncryptedLiveShape
	}
	if _, ok := rendition.burnsSubtitle(); ok {
		return nil, 0, "", ErrEncryptedLiveShape
	}
	if reason := rendition.toneMapRefusal(ctx); reason != "" {
		return nil, 0, "", errors.New("ffmpeg: " + reason)
	}
	if !rendition.adjust.IsZero() && !rendition.AudioOnly {
		return nil, 0, "", ErrEncryptedLiveShape
	}
	if startSegment < 0 || segmentSeconds <= 0 {
		return nil, 0, "", fmt.Errorf("ffmpeg: invalid segment start %d of %ds", startSegment, segmentSeconds)
	}
	port, err := loopbackPort(ep.Source)
	if err != nil {
		return nil, 0, "", err
	}
	out, err := parseUploadOutput(ep.Output)
	if err != nil || (out.unixDir == "" && out.port != port) {
		return nil, 0, "", errPipeInput
	}
	// Software only, whatever the caller's rendition carried.
	rendition = rendition.withHWAccel("").withToneMapAccel("")
	timeout := ep.Timeout
	if timeout <= 0 {
		timeout = defaultPipeReadTimeout
	}
	io := segmentIO{
		input:        ep.Source,
		inputOptions: pipeInputOptions(timeout),
		outputArgs:   out.segmentOutputArgs(),
	}
	return segmentArgsFor(io, startSegment, segmentSeconds, rendition), port, out.unixDir, nil
}

// redactSecret replaces every occurrence of secret in s.
func redactSecret(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[redacted]")
}
