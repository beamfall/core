package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/beamfall/core/internal/ffmpeg"
)

// ffmpegShim is the hardening re-exec target for every ffmpeg/ffprobe spawn.
// internal/ffmpeg launches `beamfall ffmpeg-shim --ro <dir>...
// --rw <dir>... -- <binary> <args...>`; this process lowers its own resource
// limits (rlimits — portable), confines its filesystem reach to the allowed
// paths (landlock — Linux only), then execs the real binary in place via
// syscall.Exec. Because exec replaces the process image without forking, the
// ffmpeg/ffprobe process keeps this shim's PID, so the parent's Pdeathsig orphan
// guard still binds it.
//
// The shim is an internal hardening detail, not an operator-facing command; it
// is dispatched from run()'s switch but intentionally omitted from any help
// text. It writes nothing to stdout/stderr on the happy path — it execs and is
// gone — so it is transparent to the caller's CombinedOutput()/Output() capture
// of the real binary's streams.
//
// A shim that fails before exec exits with ffmpeg.ShimFailureExitCode rather
// than the server's generic status 1, so the parent never reads a refused
// confinement or a bad argv as FFmpeg's own verdict on the media (CORE-0700).
func ffmpegShim(_ context.Context, args []string) error {
	req, err := parseShimArgs(args)
	if err == nil {
		err = runFFmpegShim(req)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		shimFailureExit(ffmpeg.ShimFailureExitCode)
	}
	return err
}

// shimFailureExit ends a failed shim with the given status; a test seam, since
// a test that drives ffmpegShim in-process must not exit the test binary.
var shimFailureExit = os.Exit

// ffmpegShimRequest is one parsed shim invocation.
type ffmpegShimRequest struct {
	ro, rw []string // job directories, read-only and read-write
	argv   []string // the target binary and its arguments
	// requireLandlock makes kernel confinement a precondition.
	requireLandlock bool
	// gpu is the device grant the job's hardware needs, if any.
	gpu gpuGrant
	// fsize, when non-zero, lowers the per-file size ceiling (RLIMIT_FSIZE)
	// below ffmpeg.DefaultRlimits (CORE-2639).
	fsize uint64
}

// rlimits is the ceiling set the shim applies: the defaults, with the per-file
// size lowered to fsize when the job asked for a smaller one. fsize never
// raises a ceiling.
func (req ffmpegShimRequest) rlimits() ffmpeg.Rlimits {
	lim := ffmpeg.DefaultRlimits()
	if req.fsize > 0 && req.fsize < lim.FSizeBytes {
		lim.FSizeBytes = req.fsize
	}
	return lim
}

// gpuGrant selects the GPU device grants added to a confined job's ruleset.
// Each is requested only for a job, or the probe of a job, that runs on that
// hardware; the zero value grants no device.
type gpuGrant struct {
	// dri grants the DRM render nodes and the OpenCL ICD registry (QSV,
	// VA-API; CORE-2158).
	dri bool
	// nvidia grants the NVIDIA device nodes and driver paths (NVENC, CUDA;
	// CORE-2182).
	nvidia bool
}

// parseShimArgs splits the shim argv into the read-only paths, read-write paths,
// the target command (binary + its args), and the confinement flags. The
// grammar is:
//
//	[--require-landlock] [--dri] [--nvidia] [--fsize <bytes>] --ro <dir> ... --rw <dir> ... -- <binary> <args...>
//
// --require-landlock turns the best-effort Linux landlock confinement into a
// precondition: a kernel without landlock, or with a landlock ABI below 3 that
// cannot fence truncate(2), refuses the launch instead of running ffmpeg on
// rlimits or a partial ruleset. The encrypted-library pipe transcode sets it, because
// that child reads decrypted bytes over loopback and must never run unconfined.
// --dri adds the render-node and OpenCL registry grants a QSV or VA-API job
// needs (CORE-2158), and --nvidia the NVIDIA device and driver grants an NVENC
// or CUDA job needs (CORE-2182); internal/ffmpeg sets each only for such a job
// or its probe. --fsize lowers the per-file size ceiling to a positive byte
// count; a staged HLS run asks for it (CORE-2639). A bare "--" terminates the flag section; everything after it is the command,
// taken verbatim (so a media path that looks like a flag is never reinterpreted
// here). At least the binary must follow "--".
func parseShimArgs(args []string) (ffmpegShimRequest, error) {
	var req ffmpegShimRequest
	i := 0
	for i < len(args) {
		switch args[i] {
		case "--ro":
			if i+1 >= len(args) {
				return ffmpegShimRequest{}, errors.New("ffmpeg-shim: --ro requires a path")
			}
			req.ro = append(req.ro, args[i+1]) // #nosec G602 -- bounds checked just above
			i += 2
		case "--rw":
			if i+1 >= len(args) {
				return ffmpegShimRequest{}, errors.New("ffmpeg-shim: --rw requires a path")
			}
			req.rw = append(req.rw, args[i+1]) // #nosec G602 -- bounds checked just above
			i += 2
		case "--require-landlock":
			req.requireLandlock = true
			i++
		case "--dri":
			req.gpu.dri = true
			i++
		case "--nvidia":
			req.gpu.nvidia = true
			i++
		case "--fsize":
			if i+1 >= len(args) {
				return ffmpegShimRequest{}, errors.New("ffmpeg-shim: --fsize requires a byte count")
			}
			n, err := strconv.ParseUint(args[i+1], 10, 64) // #nosec G602 -- bounds checked just above
			if err != nil || n == 0 {
				return ffmpegShimRequest{}, fmt.Errorf("ffmpeg-shim: --fsize %q is not a positive byte count", args[i+1]) // #nosec G602 -- bounds checked above
			}
			req.fsize = n
			i += 2
		case "--":
			req.argv = args[i+1:]
			i = len(args)
		default:
			return ffmpegShimRequest{}, fmt.Errorf("ffmpeg-shim: unexpected argument %q", args[i])
		}
	}
	if len(req.argv) == 0 {
		return ffmpegShimRequest{}, errors.New("ffmpeg-shim: missing command after --")
	}
	return req, nil
}
