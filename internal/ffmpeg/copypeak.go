package ffmpeg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// CopyPeakAlgorithmVersion identifies the segment-cut simulation below. Stored
// evidence carries it, and a change to the cut rule or the arithmetic must bump
// it so older facts are treated as stale rather than reused (#220).
const CopyPeakAlgorithmVersion = 1

// CopyPeakSegmentTarget is the HLS segment target the copied-video path uses
// (`-hls_time 4`); copied segments can only end on a source keyframe.
const CopyPeakSegmentTarget = 4 * time.Second

// Bounds on one analysis. A source past them is not a sane copy candidate: the
// analyzer fails and the caller falls back to an encoded rung.
const (
	copyPeakMaxPackets   = 1 << 28
	copyPeakMaxLineBytes = 1 << 10
	copyPeakMaxPacket    = int64(1) << 31 // bytes; ffprobe sizes beyond this are corrupt
)

// Errors returned by the analyzer. Each means "no trustworthy evidence".
var (
	ErrCopyPeakNoVideo     = errors.New("ffmpeg: copy peak: no video packets")
	ErrCopyPeakMalformed   = errors.New("ffmpeg: copy peak: malformed packet data")
	ErrCopyPeakTimestamps  = errors.New("ffmpeg: copy peak: non-monotonic or missing timestamps")
	ErrCopyPeakTooManyPkts = errors.New("ffmpeg: copy peak: packet count exceeds the analysis bound")
)

// CopyPeak is the measured video payload of a copy-video HLS rendition, before
// audio and container overhead are added.
type CopyPeak struct {
	// Algorithm is CopyPeakAlgorithmVersion at analysis time.
	Algorithm int
	// PeakBitsPerSecond is the largest segment payload divided by that segment's
	// actual duration, rounded up and saturated at math.MaxInt64.
	PeakBitsPerSecond int64
	// AverageBitsPerSecond is the video payload over the whole stream duration.
	AverageBitsPerSecond int64
	// Segments is the number of simulated segments.
	Segments int
	// Duration is the span the simulation covered.
	Duration time.Duration
}

// AnalyzeCopyPeak consumes ffprobe output for one video stream
// (`-show_entries packet=pts_time,dts_time,duration_time,size,flags -of
// csv=p=1`) and simulates the copy-video HLS cut rule: a segment closes at the
// first keyframe at least target after it began. Only the open segment's
// counters are held, so memory is constant however long the source is.
func AnalyzeCopyPeak(r io.Reader, target time.Duration) (CopyPeak, error) {
	if target <= 0 {
		target = CopyPeakSegmentTarget
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, copyPeakMaxLineBytes), copyPeakMaxLineBytes)
	var (
		packets          int
		prefix           copyPeakPrefix
		started          bool
		segStart, lastDT time.Duration
		firstStart       time.Duration
		lastDur          time.Duration
		segBits          uint64
		totalBits        uint64
		out              = CopyPeak{Algorithm: CopyPeakAlgorithmVersion}
	)
	closeSegment := func(end time.Duration) error {
		span := end - segStart
		if span <= 0 {
			return ErrCopyPeakTimestamps
		}
		out.Segments++
		if bps := ceilRate(segBits, span); bps > out.PeakBitsPerSecond {
			out.PeakBitsPerSecond = bps
		}
		totalBits = satAdd(totalBits, segBits)
		segBits = 0
		return nil
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		packets++
		if packets > copyPeakMaxPackets {
			return CopyPeak{}, ErrCopyPeakTooManyPkts
		}
		dts, dur, size, key, hasDTS, err := parseCopyPeakLine(line)
		if err != nil {
			return CopyPeak{}, err
		}
		if !started {
			if !key {
				// A copied stream cannot begin mid-GOP; skip leading non-keyframes.
				continue
			}
			started, segStart, firstStart = true, dts, dts
			if !hasDTS {
				prefix.count = 1
			}
		} else {
			if !prefix.accept(firstStart, lastDT, dts, key, hasDTS) {
				return CopyPeak{}, ErrCopyPeakTimestamps
			}
			if key && dts-segStart >= target {
				if err := closeSegment(dts); err != nil {
					return CopyPeak{}, err
				}
				segStart = dts
			}
		}
		lastDT, lastDur = dts, dur
		segBits = satAdd(segBits, uint64(size)*8) //nolint:gosec // size is validated to 0..2^31 by parseCopyPeakLine
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return CopyPeak{}, ErrCopyPeakMalformed
		}
		return CopyPeak{}, fmt.Errorf("ffmpeg: copy peak: %w", err)
	}
	if !started {
		return CopyPeak{}, ErrCopyPeakNoVideo
	}
	if prefix.reordered {
		return CopyPeak{}, ErrCopyPeakTimestamps
	}
	if err := closeSegment(lastDT + lastDur); err != nil {
		return CopyPeak{}, err
	}
	out.Duration = lastDT + lastDur - firstStart
	out.AverageBitsPerSecond = ceilRate(totalBits, out.Duration)
	return out, nil
}

// A Matroska stream can start with a keyframe and a short run of packets
// without decode timestamps. Their PTS can reorder and do not mark cuts.
// Keep counting every byte. Accept a regression only when an actual DTS
// anchors that prefix at or after the opening keyframe, before another cut.
// Monotone PTS-only streams retain their existing fallback.
type copyPeakPrefix struct {
	count     int
	reordered bool
}

func (p *copyPeakPrefix) accept(start, previous, current time.Duration, key, hasDTS bool) bool {
	if p.count == 0 {
		return current >= previous
	}
	if current < start {
		return false
	}
	if hasDTS {
		*p = copyPeakPrefix{}
		return true
	}
	// Bound the exception to the initial reorder window (at most 16 frames).
	if key || p.count >= 16 {
		p.count = 0
		return !p.reordered && current >= previous
	}
	p.count++
	p.reordered = p.reordered || current < previous
	return true
}

// parseCopyPeakLine reads "pts_time,dts_time,duration_time,size,flags". A
// missing dts falls back to pts; a missing duration is zero.
func parseCopyPeakLine(line string) (dts, dur time.Duration, size int64, key, hasDTS bool, err error) {
	f := strings.Split(line, ",")
	if len(f) == 6 && f[0] == "packet" { // csv=p=1 keeps the section name
		f = f[1:]
	}
	if len(f) != 5 {
		return 0, 0, 0, false, false, ErrCopyPeakMalformed
	}
	pts, okPTS := parseSeconds(f[0])
	d, okDTS := parseSeconds(f[1])
	if !okDTS {
		if strings.TrimSpace(f[1]) != "N/A" || !okPTS {
			return 0, 0, 0, false, false, ErrCopyPeakTimestamps
		}
		d = pts
	}
	du, _ := parseSeconds(f[2])
	if du < 0 {
		return 0, 0, 0, false, false, ErrCopyPeakMalformed
	}
	size, perr := strconv.ParseInt(strings.TrimSpace(f[3]), 10, 64)
	if perr != nil || size < 0 || size > copyPeakMaxPacket {
		return 0, 0, 0, false, false, ErrCopyPeakMalformed
	}
	return d, du, size, strings.Contains(f[4], "K"), okDTS, nil
}

// parseSeconds converts ffprobe's decimal seconds into a Duration, rejecting
// N/A, NaN, Inf and values that overflow.
func parseSeconds(s string) (time.Duration, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "N/A" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > float64(math.MaxInt64/int64(time.Second))/2 {
		return 0, false
	}
	return time.Duration(math.Round(v * float64(time.Second))), true
}

func satAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

// ceilRate returns ceil(bits / span) per second, saturated at math.MaxInt64.
func ceilRate(b uint64, span time.Duration) int64 {
	if span <= 0 {
		return math.MaxInt64
	}
	hi, lo := bits.Mul64(b, uint64(time.Second))
	if hi >= uint64(span) {
		return math.MaxInt64
	}
	q, r := bits.Div64(hi, lo, uint64(span))
	if r != 0 {
		q++
	}
	if q > math.MaxInt64 || q == 0 && b > 0 {
		return math.MaxInt64
	}
	return int64(q)
}

// killOnWriteError kills the ffprobe group when the analyzer stops reading, so
// a rejected source does not leave the demux running against a closed pipe.
type killOnWriteError struct {
	w    io.Writer
	kill func()
}

func (k killOnWriteError) Write(b []byte) (int, error) {
	n, err := k.w.Write(b)
	if err != nil {
		k.kill()
	}
	return n, err
}

// ProbeCopyPeak demuxes src's first video stream once (nothing is decoded) and
// returns its copy-video peak evidence. The packet list is parsed as it
// streams, so memory stays constant for any file length, and a cancelled
// context kills the probe without leaving a partial result.
func (r *Runner) ProbeCopyPeak(ctx context.Context, src string) (CopyPeak, error) {
	if err := checkPath(src); err != nil {
		return CopyPeak{}, err
	}
	if err := ctx.Err(); err != nil {
		return CopyPeak{}, err
	}
	ffprobePath, err := r.resolveProbe(ctx)
	if err != nil {
		return CopyPeak{}, fmt.Errorf("ffprobe is not available: %w", err)
	}
	args := append(append([]string{
		"-v", "error",
		"-select_streams", "v:0",
		"-show_entries", "packet=pts_time,dts_time,duration_time,size,flags",
		"-of", "csv=p=1",
	}, inputProtocolArgs()...), "--", src)
	cmd := r.hardenedCommand(ctx, ffprobePath, readConfinement(src).ReadOnly, nil, args)
	group := newProcessGroup(cmd)
	pr, pw := io.Pipe()
	type result struct {
		peak CopyPeak
		err  error
	}
	done := make(chan result, 1)
	go func() {
		peak, aerr := AnalyzeCopyPeak(pr, CopyPeakSegmentTarget)
		_ = pr.CloseWithError(aerr) // unblock the writer if we stopped early
		done <- result{peak, aerr}
	}()
	stderr := &boundedBuffer{limit: captureLimitBytes, onOverflow: group.kill}
	runErr := superviseGroup(ctx, group, killOnWriteError{w: pw, kill: group.kill}, stderr)
	_ = pw.Close()
	res := <-done
	if stderr.overflowed() {
		return CopyPeak{}, overflowError(runErr)
	}
	if res.err != nil {
		return CopyPeak{}, errors.Join(res.err, survivedError(runErr))
	}
	if runErr != nil {
		if detail := captureDetail(nil, stderr.bytes(), nil); detail != "" {
			return CopyPeak{}, errors.Join(fmt.Errorf("ffprobe copy peak: %s", detail), survivedError(runErr))
		}
		return CopyPeak{}, fmt.Errorf("ffprobe copy peak: %w", runErr)
	}
	return res.peak, nil
}
