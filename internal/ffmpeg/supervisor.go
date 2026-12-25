package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
)

// The bounded fail-closed FFmpeg supervisor. Every
// production ffmpeg/ffprobe spawn that captures output runs through Runner.run:
// it is the single choke point that (1) caps how much stdout/stderr a child can
// make the server buffer, killing the process tree the instant either stream
// overflows, (2) kills and reaps the whole process tree on context
// cancellation/timeout, and (3) always waits on the child so no zombie or orphan
// is left behind. Raw exec-and-capture (cmd.Output/CombinedOutput/Run) is
// forbidden in production code — a guard test enforces it — so a malicious media
// file can never drive an un-supervised spawn.

// captureLimitBytes bounds stdout and stderr each captured from an ffmpeg/
// ffprobe child. A well-formed probe JSON is a few KB and error logs a few
// lines, so the cap is generous for every legitimate use while fail-closing a
// decompression-bomb / runaway-log attempt: on overflow the supervisor kills the
// process tree and returns ErrOutputOverflow rather than buffering unbounded
// bytes into the server heap. 16 MiB per stream.
const captureLimitBytes = 16 << 20

// ErrOutputOverflow is returned when a supervised child's stdout or stderr
// exceeds captureLimitBytes; the child's process tree has been killed and reaped.
var ErrOutputOverflow = errors.New("ffmpeg: process output exceeded the bounded capture limit")

// errGroupSurvived reports a process group that still had a live member when
// the macOS kill sweep gave up.
var errGroupSurvived = errors.New("ffmpeg: process group survived SIGKILL")

// ErrGroupSurvived is errGroupSurvived for callers outside the package, which
// must not treat a leaked process group as an ordinary best-effort failure.
var ErrGroupSurvived = errGroupSurvived

// groupSurvivorReporter, when set, hears every process group that survived
// the kill sweep, so the host can log one whatever the caller made of the
// error: a capability probe reads a failed run as an unsupported feature.
var groupSurvivorReporter atomic.Pointer[func(error)]

// SetGroupSurvivorReporter registers report to hear each process group that
// survived the kill sweep (CORE-2757). It replaces any earlier reporter.
func SetGroupSurvivorReporter(report func(error)) {
	groupSurvivorReporter.Store(&report)
}

// reportGroupSurvivor passes err to the registered reporter and returns it.
func reportGroupSurvivor(err error) error {
	if report := groupSurvivorReporter.Load(); report != nil && *report != nil {
		(*report)(err)
	}
	return err
}

// survivedError returns err when it reports a surviving process group, else
// nil, so callers that replace err with a diagnostic keep that failure.
func survivedError(err error) error {
	if errors.Is(err, errGroupSurvived) {
		return err
	}
	return nil
}

// boundedBuffer captures up to limit bytes and, the first time a write would
// exceed the cap, marks itself overflowed and fires onOverflow exactly once
// (asynchronously, so a Write from an exec copy goroutine never blocks on the
// kill). Further writes are accepted and discarded so the child's own writes
// never error-loop while the supervisor tears it down.
type boundedBuffer struct {
	mu         sync.Mutex
	buf        bytes.Buffer
	limit      int
	over       bool
	onOverflow func()
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	var trigger func()
	if !b.over {
		room := b.limit - b.buf.Len()
		if len(p) <= room {
			b.buf.Write(p)
		} else {
			if room > 0 {
				b.buf.Write(p[:room])
			}
			b.over = true
			trigger = b.onOverflow
		}
	}
	b.mu.Unlock()
	if trigger != nil {
		go trigger()
	}
	return len(p), nil // always fully "consume": the supervisor, not backpressure, stops the child
}

func (b *boundedBuffer) bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

func (b *boundedBuffer) overflowed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.over
}

// run executes cmd under the bounded fail-closed supervisor and returns its
// captured (bounded) stdout and stderr. cmd must already be built for the target
// binary (via hardenedCommand/generationCommand/convertCommand) but must NOT
// have had its Stdout/Stderr or process attributes set — run owns those. It
// applies the parent-loss death signal (Linux) and puts the child in its own
// process group so a kill reaps the whole tree; on ctx cancel/timeout or an
// output overflow it kills the tree and always waits, so the supervisor never
// leaves an orphan. A start failure is wrapped; an overflow returns
// ErrOutputOverflow; otherwise the child's own exit error is returned.
func (r *Runner) run(ctx context.Context, cmd *exec.Cmd) (stdout, stderr []byte, err error) {
	group := newProcessGroup(cmd)
	out := &boundedBuffer{limit: captureLimitBytes, onOverflow: group.kill}
	errb := &boundedBuffer{limit: captureLimitBytes, onOverflow: group.kill}
	runErr := superviseGroup(ctx, group, out, errb)
	if out.overflowed() || errb.overflowed() {
		// Fail closed: the child overran the capture cap and its tree has been
		// killed; report the overflow regardless of the exit/kill error.
		return out.bytes(), errb.bytes(), overflowError(runErr)
	}
	return out.bytes(), errb.bytes(), runErr
}

// overflowError reports an output overflow, keeping a failed group kill
// visible to callers.
func overflowError(runErr error) error {
	return errors.Join(ErrOutputOverflow, survivedError(runErr))
}

// runWith is the core supervisor loop: it applies the parent-loss death signal
// (Linux) and a dedicated process group, streams the child's output into the
// caller-supplied writers (which own their own bounding — a boundedBuffer's
// head cap or a tailBuffer's rolling tail), and on ctx cancel/timeout kills the
// whole process tree and reaps it. It always waits on the child, so no orphan or
// zombie survives. A start failure is wrapped; otherwise the child's own exit
// error (or ctx.Err() on cancellation) is returned. Callers that want bounded
// byte slices back use run; callers with a custom bounded writer use this.
func (r *Runner) runWith(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) error {
	return supervise(ctx, cmd, stdout, stderr)
}

// processGroup serialises signals to a supervised child's process group
// against the reap of its leader. Once the leader is reaped its group ID may
// be reused, so a kill that arrives later, such as an overflow callback
// running after the supervisor returned, does nothing (CORE-2749).
type processGroup struct {
	cmd    *exec.Cmd
	mu     sync.Mutex
	reaped bool
}

func newProcessGroup(cmd *exec.Cmd) *processGroup {
	return &processGroup{cmd: cmd}
}

// signalProcessGroup is the group kill processGroup.kill sends; a test seam.
var signalProcessGroup = killProcessGroup

// kill SIGKILLs the group while its leader is still unreaped, and is a no-op
// before Start and after the reap.
func (g *processGroup) kill() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.reaped || g.cmd.Process == nil {
		return
	}
	signalProcessGroup(g.cmd)
}

// wait reaps the leader. It bars further kills first, so no kill can race
// with the reap.
func (g *processGroup) wait() error {
	g.mu.Lock()
	g.reaped = true
	g.mu.Unlock()
	return g.cmd.Wait()
}

// supervise is the package-level supervisor loop shared by Runner.run/runWith
// and the package-level hardware-accel probe. It applies the parent-loss death
// signal (Linux) and a dedicated process group, streams the child's output into
// the caller's bounded writers, and on ctx cancel/timeout kills the whole
// process tree and reaps it — always waiting on the child so no orphan or zombie
// survives. A start failure is wrapped; otherwise the child's own exit error (or
// ctx.Err() on cancellation) is returned.
func supervise(ctx context.Context, cmd *exec.Cmd, stdout, stderr io.Writer) error {
	return superviseGroup(ctx, newProcessGroup(cmd), stdout, stderr)
}

// superviseGroup is supervise for a caller that also kills group from its
// own callbacks, such as a bounded writer's overflow.
func superviseGroup(ctx context.Context, group *processGroup, stdout, stderr io.Writer) error {
	cmd := group.cmd
	applySysProcAttr(cmd)      // Linux Pdeathsig: reap the child if the server dies (parent loss)
	configureProcessGroup(cmd) // own process group: a kill takes the whole tree, not just the leader
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	probe, bound := ctx.Value(playbackProbeKey{}).(playbackProbe)
	if err := ctx.Err(); err != nil {
		return err
	}
	if bound {
		if err := probe.permit(); err != nil {
			return err
		}
		defer probe.finish()
	}
	pipes, err := newOutputPipes(cmd)
	if err != nil {
		return fmt.Errorf("ffmpeg: output pipes: %w", err)
	}
	if startErr := cmd.Start(); startErr != nil {
		pipes.abandon()
		return fmt.Errorf("ffmpeg: start failed: %w", startErr)
	}
	if bound && !probe.handoff() {
		group.kill()
		// reapGroup sweeps and reports a survivor, as a cancel does. The
		// output is unwanted, so no copy ever starts: where the kill takes
		// only the direct child, a helper holding a pipe would block a copy.
		reapErr := reapGroup(group)
		pipes.abandon()
		if errors.Is(reapErr, errGroupSurvived) {
			return errors.Join(context.Canceled, reapErr)
		}
		return context.Canceled
	}
	pipes.started()

	done := make(chan error, 1)
	go func() { done <- pipes.finish(reapGroup(group)) }()

	select {
	case <-ctx.Done():
		group.kill()
		// always reap: no orphaned transcode survives a cancel/timeout
		if reapErr := <-done; errors.Is(reapErr, errGroupSurvived) {
			return errors.Join(ctx.Err(), reapErr)
		}
		return ctx.Err()
	case waitErr := <-done:
		return waitErr
	}
}

// runDetail runs cmd under the supervisor for a spawn whose real output lands in
// files (transcode/extract/scale), so only a failure diagnostic is wanted. It
// returns the trimmed stderr (falling back to stdout, then the raw error) as the
// human-facing detail, or "" on success. Callers wrap the detail in their own
// operation-named error.
func (r *Runner) runDetail(ctx context.Context, cmd *exec.Cmd) (detail string, err error) {
	stdout, stderr, err := r.run(ctx, cmd)
	if err == nil {
		return "", nil
	}
	return captureDetail(stdout, stderr, err), err
}

// captureDetail folds a supervised child's bounded output into a single
// diagnostic string: stderr first (where ffmpeg logs at -v error), then stdout,
// then the process error itself if both streams were empty.
func captureDetail(stdout, stderr []byte, err error) string {
	if detail := strings.TrimSpace(string(stderr)); detail != "" {
		return detail
	}
	if detail := strings.TrimSpace(string(stdout)); detail != "" {
		return detail
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// productionProtocolAllowlist is the least-privilege set of I/O protocols an
// ffmpeg/ffprobe input demuxer may use for server-side media processing:
// local files only. It denies every network and remote protocol
// (http, https, tcp, udp, rtmp, rtp, srtp, …), so a crafted container can never
// coerce ffmpeg into opening a URL — SSRF and data-exfiltration through a
// malicious media file are closed. It is applied as an input option immediately
// before each -i, scoping the input demuxer without restricting a legitimate
// local output (pipe/file) muxer.
const productionProtocolAllowlist = "file"

// productionFormatAllowlist is the least-privilege set of FFmpeg input
// demuxers for single-resource local media, subtitle, and image processing.
// Multi-file/playlist/concat/subfile demuxers (hls, dash, webm_dash_manifest,
// concat, subfile, image2, image2pipe) are explicitly excluded so a crafted
// local file cannot trigger secondary file reads or playlist traversal.
const productionFormatAllowlist = "" +
	// Video / container formats
	"mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,avi,asf,flv,mpeg,mpegts,mpegtsraw,mpegvideo,mxf,ogg,rm,dv,wtv,3dostr,flic,gif,hevc,h264,av1,rawvideo,yuv4mpegpipe," +
	// Audio formats
	"mp3,flac,wav,aac,ac3,eac3,dts,dtshd,aiff,caf,ape,wv,mpc,mpc8,tak,dsf,amr,amrnb,amrwb,au,alaw,mulaw,f32be,f32le,f64be,f64le,s16be,s16le,s24be,s24le,s32be,s32le,u8,tta,opus,mlp,truehd,spdif,aa,aax,cdg," +
	// Subtitle formats
	"srt,ass,webvtt,subviewer,subviewer1,microdvd,jacosub,sami,realtext,stl,sup,vplayer,pjs,mpl2,lrc,scc,ttml," +
	// Single-image formats
	"png_pipe,jpeg_pipe,mjpeg,jpeg_mpf,webp_pipe,webp_anim,bmp_pipe,tiff_pipe,gif_pipe,apng,ico,psd_pipe,svg_pipe,jpegxl_pipe,jpegxl_anim"

// inputProtocolArgs returns the least-privilege format- and protocol-allowlist
// input options that MUST precede each -i (and the ffprobe input path). Keeping
// it a helper gives one source of truth for the allowlists and lets a guard test
// assert every input-reading spawn carries them.
func inputProtocolArgs() []string {
	return []string{
		"-format_whitelist", productionFormatAllowlist,
		"-protocol_whitelist", productionProtocolAllowlist,
	}
}

// syntheticInputArgs returns least-privilege input options strictly for
// internal synthetic lavfi sources. Production media inputs must use
// inputProtocolArgs(), which excludes lavfi so a media input can never invoke
// virtual filtergraphs.
func syntheticInputArgs() []string {
	return []string{
		"-format_whitelist", "lavfi",
		"-protocol_whitelist", productionProtocolAllowlist,
	}
}
