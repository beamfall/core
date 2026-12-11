package ffmpeg

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
)

// RungOutput is one rendition a multi-rung segment encode emits, into its own
// directory (init.mp4 + seg*.m4s, as StartHLSSegments writes them).
type RungOutput struct {
	Dir       string
	Rendition Rendition
}

// ErrMultiRungUnsupported reports renditions that cannot share one encode: a
// copied or audio-only stream, a burned subtitle, a composed picture, an audio
// adjustment, a chain that decodes on the device, or renditions whose input
// arguments differ. The caller starts one process per rendition instead.
var ErrMultiRungUnsupported = errors.New("ffmpeg: renditions cannot share one encode")

// maxMultiRungs is how many renditions one live encode emits (ADR-0010 §8:
// one process per live session, at most two renditions).
const maxMultiRungs = 2

// StartHLSSegmentsMulti is StartHLSSegments for up to two renditions of the
// same source from one FFmpeg process: one input seek and one decode (and one
// tone-map where the chains agree), split into a per-rung scale and encoder,
// each feeding its own hls muxer in its own directory. Both outputs start at
// startSegment, so a switch between them is a file switch. One process means
// one stop, one stall watch and one exit: a failure of either encoder ends
// both, and the caller sees it on both rungs. Renditions that cannot share a
// decode return ErrMultiRungUnsupported before anything is spawned.
func (r *Runner) StartHLSSegmentsMulti(ctx context.Context, src string, outputs []RungOutput, startSegment, segmentSeconds int) (*HLSProcess, error) {
	switch {
	case len(outputs) == 1:
		return r.StartHLSSegments(ctx, src, outputs[0].Dir, startSegment, segmentSeconds, outputs[0].Rendition)
	case len(outputs) == 0 || len(outputs) > maxMultiRungs:
		return nil, fmt.Errorf("ffmpeg: a multi-rung encode emits 1 to %d renditions, not %d", maxMultiRungs, len(outputs))
	}
	if err := checkPath(src); err != nil {
		return nil, err
	}
	launched := make([]RungOutput, len(outputs))
	dirs := make([]string, len(outputs))
	for i, out := range outputs {
		if err := checkPath(out.Dir); err != nil {
			return nil, err
		}
		if slices.Contains(dirs[:i], out.Dir) {
			return nil, errors.New("ffmpeg: multi-rung outputs need distinct directories")
		}
		if !multiRungShape(out.Rendition) {
			return nil, ErrMultiRungUnsupported
		}
		if reason := out.Rendition.toneMapRefusal(ctx); reason != "" {
			return nil, errors.New("ffmpeg: " + reason)
		}
		dirs[i] = out.Dir
		launched[i] = RungOutput{Dir: out.Dir, Rendition: r.launchRendition(ctx, out.Rendition)}
	}
	if !multiRungLaunchable(launched) {
		return nil, ErrMultiRungUnsupported
	}
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not available: %w", err)
	}
	args := multiSegmentArgs(src, launched, startSegment, segmentSeconds)
	rw := dedupeDirs(dirs...)
	conf := confinement{ReadOnly: subtract(dedupeDirs(dirOf(src)), rw), ReadWrite: rw}
	for _, out := range launched {
		conf = conf.withGPU(out.Rendition.hwAccel, out.Rendition.toneMapAccel)
	}
	cmd := r.confinedCommand(ctx, ffmpegPath, conf, args)
	process, err := startHLSProcessContext(ctx, cmd, false)
	if err != nil {
		return nil, fmt.Errorf("starting ffmpeg transcode: %w", err)
	}
	return process, nil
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
func multiRungLaunchable(outputs []RungOutput) bool {
	first := outputs[0].Rendition
	for _, out := range outputs {
		rendition := out.Rendition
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

// multiSegmentArgs is the StartHLSSegmentsMulti command line: segmentArgsFor's
// input half once, a split filter graph, then one complete output per rung
// (maps, encoder, forced segment keyframes, rate control, audio and muxer).
func multiSegmentArgs(src string, outputs []RungOutput, startSegment, segmentSeconds int) []string {
	first := outputs[0].Rendition
	seek := formatSeconds(float64(startSegment * segmentSeconds))
	args := []string{"-v", "error"}
	args = append(args, hlsProgressArgs()...)
	args = append(args, "-ss", seek)
	args = append(args, first.inputArgs()...)
	args = append(args, inputProtocolArgs()...)
	args = append(args, "-i", src)
	args = append(args, "-filter_complex", multiRungGraph(outputs))
	audioMap := "0:a:0?"
	if first.AudioStreamIndex != nil {
		audioMap = fmt.Sprintf("0:%d", *first.AudioStreamIndex)
	}
	offset := strconv.Itoa(startSegment * segmentSeconds)
	for i, out := range outputs {
		rendition := out.Rendition
		args = append(args, "-map", fmt.Sprintf("[v%d]", i), "-map", audioMap)
		args = append(args, "-threads", encodeThreads(rendition.hwAccel))
		args = append(args, rendition.videoArgs()...)
		args = append(args, "-force_key_frames", fmt.Sprintf("expr:gte(t,n_forced*%d)", segmentSeconds))
		args = append(args, rendition.rateControlArgs()...)
		args = append(args, rendition.audioArgs()...)
		args = append(args, segmentMuxBase(startSegment, offset, strconv.Itoa(segmentSeconds))...)
		args = append(args, fileSegmentIO(src, out.Dir).outputArgs...)
	}
	return args
}

// multiRungGraph decodes the first video stream once, runs the filters every
// rung shares (tone-map, deinterlace) once, and splits the result into each
// rung's own tail (scale, aspect, encoder ingest), labelled [v0], [v1].
func multiRungGraph(outputs []RungOutput) string {
	chains := make([][]string, len(outputs))
	for i, out := range outputs {
		chains[i] = out.Rendition.videoFilters()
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
	fmt.Fprintf(&graph, "split=%d", len(outputs))
	for i := range outputs {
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
