package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// ErrMultiRungUnsupported reports renditions that cannot share one encode: a
// copied or audio-only stream, a burned subtitle, a composed picture, an audio
// adjustment, a chain that decodes on the device, or renditions whose input
// arguments differ. The caller starts one process per rendition instead.
var ErrMultiRungUnsupported = errors.New("ffmpeg: renditions cannot share one encode")

// maxMultiRungs is how many renditions one live encode emits (ADR-0010 §8:
// one process per live session, at most two renditions).
const maxMultiRungs = 2

// UploadedRungOutput is one rendition of an uploaded multi-rung encode and
// the endpoint its files are uploaded to.
type UploadedRungOutput struct {
	Endpoint  UploadedLiveEndpoint
	Rendition Rendition
}

// StartUploadedHLSSegmentsMulti is StartUploadedHLSSegments for up to two
// renditions of the same source from one FFmpeg process (CORE-0025): one
// input seek and one decode (and one tone-map where the chains agree), split
// into a per-rung scale and encoder, each feeding its own hls muxer that
// uploads to its own endpoint. Both outputs start at startSegment, so a
// switch between them is a file switch. One process means one stop, one
// stall watch and one exit: a failure of either encoder ends both.
//
// Each output is a unix:<dir> socket directory, and every directory after
// the first sits directly inside the first, so the process holds exactly the
// single-rung confinement: the source read-only and the first directory's
// sockets (a subpath grant that covers the nested ones). An HTTP output, or
// directories laid out otherwise, are refused before anything is spawned;
// renditions that cannot share a decode return ErrMultiRungUnsupported.
func (r *Runner) StartUploadedHLSSegmentsMulti(ctx context.Context, src string, outputs []UploadedRungOutput, startSegment, segmentSeconds int) (*HLSProcess, error) {
	if len(outputs) == 1 {
		return r.StartUploadedHLSSegments(ctx, src, outputs[0].Endpoint, startSegment, segmentSeconds, outputs[0].Rendition)
	}
	if err := checkMultiRungCount(len(outputs)); err != nil {
		return nil, err
	}
	if startSegment < 0 || segmentSeconds <= 0 {
		return nil, fmt.Errorf("ffmpeg: invalid segment start %d of %ds", startSegment, segmentSeconds)
	}
	uploads := make([]uploadOutput, len(outputs))
	renditions := make([]Rendition, len(outputs))
	secrets := make([]string, len(outputs))
	for i, out := range outputs {
		parsed, err := parseUploadOutput(out.Endpoint.Output)
		if err != nil {
			return nil, err
		}
		if parsed.unixDir == "" {
			return nil, errors.New("ffmpeg: an uploaded multi-rung encode needs Unix socket outputs")
		}
		if i > 0 && filepath.Dir(parsed.unixDir) != uploads[0].unixDir {
			return nil, errors.New("ffmpeg: an uploaded multi-rung output must sit inside the first output's directory")
		}
		uploads[i], secrets[i] = parsed, out.Endpoint.Secret
		renditions[i] = out.Rendition
	}
	launched, err := r.launchMultiRung(ctx, src, renditions)
	if err != nil {
		return nil, err
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not available: %w", err)
	}
	outArgs := make([][]string, len(uploads))
	for i, out := range uploads {
		outArgs[i] = out.segmentOutputArgs()
	}
	args := multiSegmentArgs(src, launched, outArgs, startSegment, segmentSeconds)
	conf := readConfinement(src)
	for _, rendition := range launched {
		conf = conf.withGPU(rendition.hwAccel, rendition.toneMapAccel)
	}
	conf.UnixSocketDir = uploads[0].unixDir
	cmd := r.confinedCommand(ctx, ffmpegPath, conf, args)
	cmd.Env = pipeEnv(os.Environ())
	process, err := startWithheldHLSProcessContext(ctx, cmd)
	if err != nil {
		msg := err.Error()
		for _, secret := range secrets {
			msg = redactSecret(msg, secret)
		}
		return nil, fmt.Errorf("starting ffmpeg transcode: %s", msg)
	}
	return process, nil
}

func checkMultiRungCount(n int) error {
	if n == 0 || n > maxMultiRungs {
		return fmt.Errorf("ffmpeg: a multi-rung encode emits 1 to %d renditions, not %d", maxMultiRungs, n)
	}
	return nil
}

// SharesEncode reports whether renditions of src can come from one
// StartUploadedHLSSegmentsMulti process, without spawning anything: the
// check that call makes before it opens a process.
//
//io:ignore — in-memory shape check before any spawn, not a server I/O journey.
func (r *Runner) SharesEncode(ctx context.Context, src string, renditions []Rendition) bool {
	if checkMultiRungCount(len(renditions)) != nil {
		return false
	}
	_, err := r.launchMultiRung(ctx, src, renditions)
	return err == nil
}

// launchMultiRung checks src and each rendition for a shared encode and
// returns the renditions as they launch, or ErrMultiRungUnsupported.
func (r *Runner) launchMultiRung(ctx context.Context, src string, renditions []Rendition) ([]Rendition, error) {
	if err := checkPath(src); err != nil {
		return nil, err
	}
	launched := make([]Rendition, len(renditions))
	for i, rendition := range renditions {
		if !multiRungShape(rendition) {
			return nil, ErrMultiRungUnsupported
		}
		if reason := rendition.toneMapRefusal(ctx); reason != "" {
			return nil, errors.New("ffmpeg: " + reason)
		}
		launched[i] = r.launchRendition(ctx, rendition)
	}
	if !multiRungLaunchable(launched) {
		return nil, ErrMultiRungUnsupported
	}
	return launched, nil
}

// multiRungShape reports a rendition whose video is re-encoded from the
// source's own picture with nothing that ties the filter graph to one output.
func multiRungShape(r Rendition) bool {
	_, burns := r.burnsSubtitle()
	_, composed := r.Picture()
	return !r.CopyVideo && !r.AudioOnly && !burns && !composed && r.adjust.IsZero()
}

// multiRungLaunchable reports launched renditions that can share one input:
// identical input arguments (one decoder, one device), and no chain that
// decodes on the device, whose frames a software split cannot fan out.
func multiRungLaunchable(renditions []Rendition) bool {
	first := renditions[0]
	for _, rendition := range renditions {
		if rendition.usesSDRDeviceDecode() || rendition.toneMapChain().DeviceDecode {
			return false
		}
		if !slices.Equal(rendition.inputArgs(), first.inputArgs()) || !slices.Equal(rendition.audioArgs(), first.audioArgs()) {
			return false
		}
		if !ptrEqual(rendition.AudioStreamIndex, first.AudioStreamIndex) {
			return false
		}
	}
	return true
}

func ptrEqual(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Paired software HLS already runs two x264 worker pools. On Apple silicon,
// giving the shared scale graph two workers instead of FFmpeg's host-wide
// default reduces contention (CORE-4629). Keep decoder parallelism automatic
// for large inputs and leave other filter chains on their existing defaults.
func pairedScaleArgs(renditions []Rendition, goos, arch string) []string {
	if goos != "darwin" || arch != "arm64" || len(renditions) != 2 {
		return nil
	}
	for _, r := range renditions {
		if r.hwAccel != "" || (r.VideoCodec != "" && r.VideoCodec != "h264") {
			return nil
		}
		if r.SourceVideoCodec != "h264" || r.SourceVideoBitDepth != 8 ||
			r.Height <= 0 || r.needsToneMap() || interlacedFieldOrder(r.FieldOrder) || nonSquareSampleAspect(r.SampleAspectRatio) {
			return nil
		}
	}
	return []string{"-filter_complex_threads", "2"}
}

// multiSegmentArgs is the multi-rung command line: segmentArgsFor's input
// half once, a split filter graph, then one complete output per rung (maps,
// encoder, forced segment keyframes, rate control, audio and muxer), ending
// in that rung's outArgs (its files or its upload sockets).
func multiSegmentArgs(src string, renditions []Rendition, outArgs [][]string, startSegment, segmentSeconds int) []string {
	first := renditions[0]
	seek := formatSeconds(float64(startSegment * segmentSeconds))
	args := []string{"-v", "error"}
	args = append(args, hlsProgressArgs()...)
	args = append(args, "-ss", seek)
	args = append(args, first.inputArgs()...)
	args = append(args, inputProtocolArgs()...)
	args = append(args, pairedScaleArgs(renditions, runtime.GOOS, runtime.GOARCH)...)
	args = append(args, "-i", src)
	args = append(args, "-filter_complex", multiRungGraph(renditions))
	audioMap := "0:a:0?"
	if first.AudioStreamIndex != nil {
		audioMap = fmt.Sprintf("0:%d", *first.AudioStreamIndex)
	}
	offset := strconv.Itoa(startSegment * segmentSeconds)
	for i, rendition := range renditions {
		args = append(args, "-map", fmt.Sprintf("[v%d]", i), "-map", audioMap)
		args = append(args, "-threads", encodeThreads(rendition.hwAccel))
		args = append(args, rendition.videoArgs()...)
		args = append(args, "-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", segmentSeconds))
		args = append(args, rendition.rateControlArgs()...)
		args = append(args, rendition.audioArgs()...)
		args = append(args, segmentMuxBase(startSegment, offset, strconv.Itoa(segmentSeconds))...)
		args = append(args, outArgs[i]...)
	}
	return args
}

// multiRungGraph decodes the first video stream once, runs the filters every
// rung shares (tone-map, deinterlace) once, and splits the result into each
// rung's own tail (scale, aspect, encoder ingest), labelled [v0], [v1].
func multiRungGraph(renditions []Rendition) string {
	chains := make([][]string, len(renditions))
	for i, rendition := range renditions {
		chains[i] = rendition.videoFilters()
	}
	shared := len(chains[0])
	for _, chain := range chains[1:] {
		shared = min(shared, commonPrefix(chains[0], chain))
	}
	var graph strings.Builder
	graph.WriteString("[0:v:0]")
	for _, filter := range chains[0][:shared] {
		graph.WriteString(filter)
		graph.WriteString(",")
	}
	fmt.Fprintf(&graph, "split=%d", len(renditions))
	for i := range renditions {
		fmt.Fprintf(&graph, "[s%d]", i)
	}
	for i, chain := range chains {
		tail := "null"
		if rest := chain[shared:]; len(rest) > 0 {
			tail = strings.Join(rest, ",")
		}
		fmt.Fprintf(&graph, ";[s%d]%s[v%d]", i, tail, i)
	}
	return graph.String()
}

func commonPrefix(a, b []string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
