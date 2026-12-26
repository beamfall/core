package ffmpeg

// Hardware-acceleration probe: the server test-drives each
// candidate accelerator with a short, time-boxed trivial encode and reports
// only the ones that ACTUALLY worked, instead of presenting a faith-based
// dropdown. The NAS-majority Intel path (QSV/VAAPI via /dev/dri) is the reason
// this is launch-blocking: an operator must be able to trust that the
// accelerator the server claims is real on their box, not merely compiled into
// the FFmpeg build.
//
// This file does NOT spawn FFmpeg itself — the command runner is injected (the
// HWAccelRunner seam) so the probe is testable with a stub that records which
// encodes were attempted and returns canned success/failure, with no real
// hardware required. The default runner (DefaultHWAccelRunner) wires the seam
// to a real time-boxed ffmpeg invocation.

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// HWAccel identifies a hardware video encoder Beamfall may use for transcode.
// The set is closed and named by mechanism, not vendor product line.
type HWAccel string

const (
	// HWAccelQSV is Intel Quick Sync Video (Linux, via /dev/dri).
	HWAccelQSV HWAccel = "qsv"
	// HWAccelVAAPI is the VA-API path (Linux, via /dev/dri) — the generic Intel
	// (and AMD) GPU encode path that the NAS majority relies on.
	HWAccelVAAPI HWAccel = "vaapi"
	// HWAccelNVENC is NVIDIA's NVENC (Linux/Windows, via the NVIDIA runtime).
	HWAccelNVENC HWAccel = "nvenc"
	// HWAccelVideoToolbox is Apple's VideoToolbox encoder (macOS hosts).
	HWAccelVideoToolbox HWAccel = "videotoolbox"
	// HWAccelAMF is AMD's Advanced Media Framework encoder (Windows hosts;
	// AMD GPUs on Linux encode through VA-API) (CORE-2091).
	HWAccelAMF HWAccel = "amf"
)

var allHWAccels = []HWAccel{HWAccelQSV, HWAccelVAAPI, HWAccelNVENC, HWAccelVideoToolbox}

// windowsHWAccels are the accelerators that exist only on Windows hosts. They
// are probed, and listed in the report, only there, so the Linux and macOS
// reports keep their rows (CORE-2091).
var windowsHWAccels = []HWAccel{HWAccelAMF}

// vocabularyHWAccels is the whole closed accelerator vocabulary.
var vocabularyHWAccels = slices.Concat(allHWAccels, windowsHWAccels)

// reportedHWAccels lists the accelerators a probe on goos reports, in order.
func reportedHWAccels(goos string) []HWAccel {
	if goos == "windows" {
		return vocabularyHWAccels
	}
	return allHWAccels
}

// hostOS is the platform encode argv is built for. Tests override it to build
// Windows argv on any host.
var hostOS = runtime.GOOS

// HWAccelFromString resolves s against the closed accelerator vocabulary.
func HWAccelFromString(s string) (HWAccel, bool) {
	for _, a := range vocabularyHWAccels {
		if string(a) == s {
			return a, true
		}
	}
	return "", false
}

// HWAccelStatus describes what the probe actually proved for one accelerator.
type HWAccelStatus string

const (
	HWAccelUnavailable      HWAccelStatus = "unavailable"
	HWAccelConfiguredFailed HWAccelStatus = "configured-but-failed"
	HWAccelWorking          HWAccelStatus = "working"
)

// HWAccelProbe is the sanitized probe result for one accelerator. It never
// includes FFmpeg stderr or local paths.
type HWAccelProbe struct {
	Accelerator HWAccel
	// Status is the H.264 probe verdict, which decides whether the accelerator
	// is usable at all.
	Status HWAccelStatus
	// HEVC reports that the accelerator's HEVC encoder also passed its own
	// trivial encode. It is probed only after the H.264 encode works: a GPU
	// that encodes H.264 does not necessarily encode HEVC (older NVENC, QSV
	// before Skylake, Macs without an HEVC media engine), so HEVC is never
	// inferred from the H.264 verdict (CORE-2088, ADR-0013 §4).
	HEVC bool
	// AV1 reports that the accelerator's AV1 encoder passed its own trivial
	// encode, probed like HEVC only after H.264 passed (CORE-2094).
	// VideoToolbox has no AV1 encoder, so it never reports AV1.
	AV1 bool
	// LowPower reports that H.264 passed only in low-power mode
	// (`-low_power 1`, Intel's VDENC path on QSV and VA-API) after the normal
	// encode failed. The HEVC and AV1 probes and every real encode on this
	// accelerator then run in low-power mode too (CORE-2094).
	LowPower bool
}

// hwAccelEncoder maps an accelerator to the ffmpeg encoder name its trivial
// probe encode targets. Probing the encoder is what verifies the full path
// (driver + device + ffmpeg build), which a mere `-hwaccels` listing does not.
var hwAccelEncoder = map[HWAccel]string{
	HWAccelQSV:          "h264_qsv",
	HWAccelVAAPI:        "h264_vaapi",
	HWAccelNVENC:        "h264_nvenc",
	HWAccelVideoToolbox: "h264_videotoolbox",
	HWAccelAMF:          "h264_amf",
}

var hwAccelHEVCEncoder = map[HWAccel]string{
	HWAccelQSV:          "hevc_qsv",
	HWAccelVAAPI:        "hevc_vaapi",
	HWAccelNVENC:        "hevc_nvenc",
	HWAccelVideoToolbox: "hevc_videotoolbox",
	HWAccelAMF:          "hevc_amf",
}

// hwAccelAV1Encoder lists the hardware AV1 encoders. FFmpeg has no
// av1_videotoolbox, so VideoToolbox is absent.
var hwAccelAV1Encoder = map[HWAccel]string{
	HWAccelQSV:   "av1_qsv",
	HWAccelVAAPI: "av1_vaapi",
	HWAccelNVENC: "av1_nvenc",
	HWAccelAMF:   "av1_amf",
}

func hwAccelVideoEncoder(accel HWAccel, codec string) string {
	switch codec {
	case "hevc":
		return hwAccelHEVCEncoder[accel]
	case "av1":
		return hwAccelAV1Encoder[accel]
	default:
		return hwAccelEncoder[accel]
	}
}

// hwAccelLowPowerCapable lists the accelerators whose encoders take
// `-low_power 1`: Intel's VDENC path, reached through QSV or VA-API. Some Intel
// parts (Jasper Lake, Alder Lake-N, and Gen12+ with the HuC firmware loaded)
// encode only in low-power mode, so their normal probe fails.
func hwAccelLowPowerCapable(accel HWAccel) bool {
	return accel == HWAccelQSV || accel == HWAccelVAAPI
}

// hwAccelOfEncoder names the accelerator an encoder belongs to.
func hwAccelOfEncoder(encoder string) HWAccel {
	for _, encoders := range []map[HWAccel]string{hwAccelEncoder, hwAccelHEVCEncoder, hwAccelAV1Encoder} {
		for accel, name := range encoders {
			if name == encoder {
				return accel
			}
		}
	}
	return ""
}

// HWAccelEncode is one probe encode: the ffmpeg encoder and whether it runs in
// low-power mode.
type HWAccelEncode struct {
	Encoder  string
	LowPower bool
}

// HWAccelRunner runs one trivial probe encode and returns nil only if the
// encode succeeded. The injected seam: the real
// implementation execs a time-boxed ffmpeg; tests pass a stub that returns
// canned results and records which encoders were attempted, so the probe is
// exercised without real hardware. The probe calls it concurrently for
// different accelerators, so it must be safe for concurrent use.
type HWAccelRunner func(ctx context.Context, encode HWAccelEncode) error

// HWAccelOptions configures a probe run. The zero value is a valid production
// probe: a real time-boxed ffmpeg runner, the host's real GOOS, and a real
// /dev/dri check. Tests override the fields to drive every branch.
type HWAccelOptions struct {
	// Runner test-drives one encoder. nil uses DefaultHWAccelRunner.
	Runner HWAccelRunner
	// GOOS overrides the platform the candidate set is chosen for. "" uses
	// runtime.GOOS. Tests set it to exercise the macOS vs Linux split without
	// the host's real platform leaking in.
	GOOS string
	// DRIPresent reports whether /dev/dri exists (the Intel passthrough that
	// QSV and VAAPI require). nil uses the real filesystem check. When it
	// reports false, QSV and VAAPI are skipped entirely — not even attempted —
	// so a box without GPU passthrough degrades cleanly to NVENC/software.
	DRIPresent func() bool
	// PerProbeTimeout time-boxes each candidate's encode (ADR-0013 §4: a
	// ~5-second probe). Zero uses defaultHWAccelProbeTimeout.
	PerProbeTimeout time.Duration
	// TotalTimeout bounds the entire hardware probe run by construction.
	// Candidates probe concurrently, so zero uses one candidate chain's worth
	// of per-probe budgets (hwAccelProbeChainLength × PerProbeTimeout): the
	// default startup probe costs about that much however many accelerators
	// are attempted.
	TotalTimeout time.Duration
	// ConfiguredPreference is the operator-selected accelerator, when the stored
	// preference exactly matches the closed vocabulary. Failed probes for this
	// accelerator report configured-but-failed instead of unavailable.
	ConfiguredPreference HWAccel
}

// defaultHWAccelProbeTimeout is the startup probe budget (ADR-0013 §4: the
// "5-second probe transcode"). A hung or absent encoder is abandoned here and
// reported as not-working rather than blocking startup.
const defaultHWAccelProbeTimeout = 5 * time.Second

// HWAccelResult is what the probe verified: the accelerators whose trivial
// encode actually succeeded, in closed-vocabulary order. Software transcode is always
// available and is never listed here (it is the implicit fallback).
type HWAccelResult struct {
	// Results has one entry per known accelerator, in closed-vocabulary order.
	Results []HWAccelProbe
	// Working lists the accelerators whose probe encode succeeded, in
	// closed-vocabulary order. Empty means software-only — a normal, non-error
	// outcome on a box with no usable hardware encoder.
	Working []HWAccel
}

// Supports reports whether the probe verified the given accelerator works.
func (r HWAccelResult) Supports(a HWAccel) bool {
	for _, probe := range r.Results {
		if probe.Accelerator == a && probe.Status == HWAccelWorking {
			return true
		}
	}
	return false
}

// SupportsHEVC reports whether the probe verified the given accelerator's HEVC
// encoder works.
func (r HWAccelResult) SupportsHEVC(a HWAccel) bool {
	for _, probe := range r.Results {
		if probe.Accelerator == a && probe.Status == HWAccelWorking && probe.HEVC {
			return true
		}
	}
	return false
}

// HardwareEncode is what the probe verified for accel, ready for
// Runner.SetHardwareEncode. An accelerator that is not working yields the zero
// value (software).
func (r HWAccelResult) HardwareEncode(accel HWAccel) HardwareEncode {
	for _, probe := range r.Results {
		if probe.Accelerator == accel && probe.Status == HWAccelWorking {
			return HardwareEncode{Accel: accel, HEVC: probe.HEVC, AV1: probe.AV1, LowPower: probe.LowPower}
		}
	}
	return HardwareEncode{}
}

// HardwareEncode is the verified hardware encode path the runner transcodes
// on: the accelerator, which codecs beyond H.264 its probe verified, and
// whether its encoders run in low-power mode.
type HardwareEncode struct {
	Accel    HWAccel
	HEVC     bool
	AV1      bool
	LowPower bool
}

// SoftwareOnly reports whether no hardware accelerator was verified working, so
// the server will fall back to software (libx264) transcode. Not an error —
// software is always available.
func (r HWAccelResult) SoftwareOnly() bool {
	return len(r.Working) == 0
}

// SelectHWAccel picks the hardware encoder realtime/background HLS should use.
// The configured preference wins only when the probe verified it; otherwise the
// first verified accelerator is used, with software as the empty fallback.
func SelectHWAccel(result HWAccelResult, preferred HWAccel) HWAccel {
	if preferred != "" && result.Supports(preferred) {
		return preferred
	}
	for _, accel := range result.Working {
		if _, ok := hwAccelEncoder[accel]; ok {
			return accel
		}
	}
	return ""
}

// Automatic concurrent-transcode cap inputs (CORE-2093). The cap is what the
// server admits when no operator cap is set; an env/flag or Console cap always
// wins (graph.ResolveTranscodeCap).
const (
	// softwareCoresPerTranscode: a libx264 veryfast 1080p encode needs about
	// four modern cores to stay comfortably ahead of realtime once decode,
	// audio and the server itself take their share, so a 4-core NAS keeps
	// the single session it always had.
	softwareCoresPerTranscode = 4
	// softwareTranscodeCapMax bounds a large host: beyond eight concurrent
	// software encodes, memory bandwidth rather than cores is the limit.
	softwareTranscodeCapMax = 8
	// hardwareTranscodeCapMin: the hardware pipeline still decodes, scales,
	// mixes audio and muxes on the CPU (frames are uploaded to the encoder),
	// so a hardware session costs about one core, but any verified hardware
	// encoder carries at least two sessions.
	hardwareTranscodeCapMin = 2
	// nvencSessionLimit is the NVIDIA consumer driver's concurrent NVENC
	// session limit on current drivers (raised to 8 in the 550 series; it was
	// 5, and 3 before that). An encode past it fails to open, so this is a
	// hard ceiling rather than a throughput guess. An older driver with a
	// lower limit needs an operator cap.
	nvencSessionLimit = 8
	// integratedGPUTranscodeCap covers QSV and VA-API. Intel and AMD
	// integrated GPUs have no session limit; six realtime 1080p encodes is a
	// conservative throughput figure for a current Quick Sync or VCN engine,
	// leaving room for HEVC and 4K sessions, which cost more.
	integratedGPUTranscodeCap = 6
	// videoToolboxTranscodeCap assumes the one media engine of a base Apple
	// silicon chip; Max and Ultra parts have more and can take an operator
	// cap.
	videoToolboxTranscodeCap = 4
)

// hardwareTranscodeCapMax is each backend's ceiling on the automatic cap.
var hardwareTranscodeCapMax = map[HWAccel]int{
	HWAccelQSV:          integratedGPUTranscodeCap,
	HWAccelVAAPI:        integratedGPUTranscodeCap,
	HWAccelNVENC:        nvencSessionLimit,
	HWAccelVideoToolbox: videoToolboxTranscodeCap,
	// AMF drives AMD's VCN engine, integrated or discrete, with no session
	// limit, so it takes the integrated-GPU throughput figure.
	HWAccelAMF: integratedGPUTranscodeCap,
}

// DefaultTranscodeCap derives the automatic realtime admission capacity from
// the selected encoder path and the host's usable cores. accel is the
// accelerator the server selected ("" is software). Usable cores are
// runtime.GOMAXPROCS(0), which honours CPU affinity and cgroup CPU limits.
func DefaultTranscodeCap(accel HWAccel) int {
	return transcodeCapFor(accel, runtime.GOMAXPROCS(0))
}

func transcodeCapFor(accel HWAccel, cpus int) int {
	limit, hardware := hardwareTranscodeCapMax[accel]
	if !hardware {
		return min(max(cpus/softwareCoresPerTranscode, 1), softwareTranscodeCapMax)
	}
	return min(max(cpus, hardwareTranscodeCapMin), limit)
}

// hwAccelCandidates returns the accelerators worth probing on goos, gated by
// /dev/dri presence for the Intel passthrough path. The order is the report
// order; it does not imply a selection preference.
func hwAccelCandidates(goos string, driPresent bool) []HWAccel {
	switch goos {
	case "darwin":
		return []HWAccel{HWAccelVideoToolbox}
	case "linux":
		var c []HWAccel
		if driPresent {
			// QSV and VAAPI both ride /dev/dri; without it neither device node
			// exists, so attempting them only wastes a probe and logs a scary
			// failure. Skip them entirely (graceful degradation).
			c = append(c, HWAccelQSV, HWAccelVAAPI)
		}
		// NVENC uses the NVIDIA runtime, not /dev/dri, so it is always a
		// candidate on Linux; its probe encode is what tells us whether a GPU
		// is actually present.
		c = append(c, HWAccelNVENC)
		return c
	case "windows":
		// NVENC, Intel QSV on D3D11, and AMD AMF (CORE-2091). There is no
		// /dev/dri gate: each probe encode tells us whether its GPU is present.
		return []HWAccel{HWAccelNVENC, HWAccelQSV, HWAccelAMF}
	default:
		// Other platforms advertise no accelerator: probe nothing, fall back
		// to software.
		return nil
	}
}

// ProbeHardwareAccel test-drives each platform-appropriate accelerator with a
// short, time-boxed trivial encode and returns the ones that worked (ADR-0013
// §4). It never returns an error: a candidate that fails (no device, no driver,
// timeout) is simply omitted, and an empty result means software-only — both
// normal outcomes.
//
// Candidates are probed concurrently, each on its own chain of time-boxed
// encodes, so one hung accelerator cannot starve the others: a QSV probe that
// wedges until its PerProbeTimeout leaves VAAPI and NVENC their full budgets
// (CORE-2090). Within a candidate the encodes stay sequential, because HEVC and
// AV1 are only worth probing once H.264 passed (CORE-2088), in the mode H.264
// passed in (CORE-2094). The context and
// TotalTimeout bound the whole run, and the report keeps closed-vocabulary
// order whatever order the probes finish in.
func ProbeHardwareAccel(ctx context.Context, opts HWAccelOptions) HWAccelResult {
	timeout := opts.PerProbeTimeout
	if timeout <= 0 {
		timeout = defaultHWAccelProbeTimeout
	}
	totalTimeout := opts.TotalTimeout
	if totalTimeout <= 0 {
		totalTimeout = hwAccelProbeChainLength * timeout
	}
	var cancel context.CancelFunc
	ctx, cancel = context.WithTimeout(ctx, totalTimeout)
	defer cancel()
	// A probe whose process group survived the kill sweep stops every chain:
	// no further encode starts beside it (CORE-2757).
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)

	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	driPresent := opts.DRIPresent
	if driPresent == nil {
		driPresent = devDRIPresent
	}
	runner := opts.Runner
	if runner == nil {
		runner = DefaultHWAccelRunner
	}

	candidates := hwAccelCandidates(goos, driPresent())
	reported := reportedHWAccels(goos)
	probes := make([]HWAccelProbe, len(reported))
	var wg sync.WaitGroup
	for i, candidate := range reported {
		probes[i] = HWAccelProbe{Accelerator: candidate, Status: HWAccelUnavailable}
		if !slices.Contains(candidates, candidate) || ctx.Err() != nil {
			continue
		}
		wg.Go(func() {
			probes[i] = probeHWAccelCandidate(ctx, stopOnSurvivor(runner, stop), candidate, timeout, opts.ConfiguredPreference == candidate)
		})
	}
	wg.Wait()

	result := HWAccelResult{Results: probes}
	for _, probe := range probes {
		if probe.Status == HWAccelWorking {
			result.Working = append(result.Working, probe.Accelerator)
		}
	}
	return result
}

// hwAccelProbeChainLength is the most encodes one candidate's chain runs in
// sequence: H.264, H.264 in low-power mode, HEVC, AV1. Candidates run
// concurrently, so the default TotalTimeout is one chain's worth of per-probe
// budgets: enough for the slowest candidate to finish, and still a fixed bound
// on boot.
const hwAccelProbeChainLength = 4

// probeHWAccelCandidate runs one accelerator's chain. The H.264 encode decides
// whether the accelerator works at all; on QSV and VA-API a failed normal
// encode is retried in low-power mode (CORE-2094). Only then are the HEVC and
// AV1 encoders probed, in the mode H.264 passed in.
func probeHWAccelCandidate(ctx context.Context, runner HWAccelRunner, candidate HWAccel, timeout time.Duration, configured bool) HWAccelProbe {
	probe := HWAccelProbe{Accelerator: candidate, Status: HWAccelUnavailable}
	encode := HWAccelEncode{Encoder: hwAccelEncoder[candidate]}
	err := probeOneHWAccel(ctx, runner, encode, timeout)
	if err != nil && hwAccelLowPowerCapable(candidate) && ctx.Err() == nil {
		encode.LowPower = true
		err = probeOneHWAccel(ctx, runner, encode, timeout)
	}
	if err != nil {
		if configured {
			probe.Status = HWAccelConfiguredFailed
		}
		return probe
	}
	probe.Status = HWAccelWorking
	probe.LowPower = encode.LowPower
	probe.HEVC = probeFollowUpEncoder(ctx, runner, hwAccelHEVCEncoder[candidate], encode.LowPower, timeout)
	probe.AV1 = probeFollowUpEncoder(ctx, runner, hwAccelAV1Encoder[candidate], encode.LowPower, timeout)
	return probe
}

// probeFollowUpEncoder probes a codec beyond H.264 on an accelerator whose
// H.264 encode passed. An accelerator with no such encoder reports false.
func probeFollowUpEncoder(ctx context.Context, runner HWAccelRunner, encoder string, lowPower bool, timeout time.Duration) bool {
	if encoder == "" || ctx.Err() != nil {
		return false
	}
	return probeOneHWAccel(ctx, runner, HWAccelEncode{Encoder: encoder, LowPower: lowPower}, timeout) == nil
}

// stopOnSurvivor wraps runner so a run that leaves a surviving process group
// cancels the whole probe with it as the cause.
func stopOnSurvivor(runner HWAccelRunner, stop context.CancelCauseFunc) HWAccelRunner {
	return func(ctx context.Context, encode HWAccelEncode) error {
		err := runner(ctx, encode)
		if errors.Is(err, errGroupSurvived) {
			stop(err)
		}
		return err
	}
}

func probeOneHWAccel(ctx context.Context, runner HWAccelRunner, encode HWAccelEncode, timeout time.Duration) error {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return runner(probeCtx, encode)
}

func init() {
	for _, encoders := range []map[HWAccel]string{hwAccelEncoder, hwAccelHEVCEncoder, hwAccelAV1Encoder} {
		for accel, encoder := range encoders {
			if !slices.Contains(vocabularyHWAccels, accel) {
				panic("ffmpeg: hwAccelEncoder contains accelerator outside closed vocabulary")
			}
			if encoder == "" {
				panic("ffmpeg: hwAccelEncoder contains empty encoder")
			}
		}
	}
}

// devDRIPresent reports whether /dev/dri exists — the render/card device tree
// QSV and VAAPI need. Absent on a host without GPU passthrough (and on
// non-Linux), in which case the Intel accelerators are not even attempted.
func devDRIPresent() bool {
	info, err := os.Stat("/dev/dri")
	return err == nil && info.IsDir()
}

// nvidiaDevDir holds the NVIDIA driver's device nodes; a test points it at a
// fixture.
var nvidiaDevDir = "/dev"

// NVENCUnavailableReason names the cause of a failed NVENC probe when the host
// shows one the server can diagnose, and is "" otherwise (CORE-2186). The
// driver is loaded (/dev/nvidiactl exists) but /dev/nvidia-uvm does not: CUDA
// creates that node on first use through the setuid nvidia-modprobe, which a
// confined job, running with no_new_privs, cannot do, so the first confined
// NVENC job on a fresh boot fails. The server does not create the node itself;
// the reason tells the operator to load it before the server starts. The text
// names only fixed device paths, never host data.
func NVENCUnavailableReason(result HWAccelResult) string {
	if result.Supports(HWAccelNVENC) {
		return ""
	}
	if _, err := os.Stat(filepath.Join(nvidiaDevDir, "nvidiactl")); err != nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(nvidiaDevDir, "nvidia-uvm")); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	return "/dev/nvidia-uvm does not exist and a confined job cannot create it; " +
		"run nvidia-modprobe -u -c=0 (or load nvidia-uvm and create its node) before the server starts"
}

// DefaultHWAccelRunner is the production HWAccelRunner: it runs a trivial
// time-boxed ffmpeg encode against the given encoder over a synthetic 1-frame
// source (testsrc → null muxer) so success means the full driver+device+build
// path works, with no real media file. ctx (already time-boxed by the probe)
// bounds the run. A missing ffmpeg binary or any non-zero exit reports the
// accelerator as not working. Through the probe shim it runs under the
// confinement of a transcode on the same encoder, so a device the confined
// job cannot open fails here too.
func DefaultHWAccelRunner(ctx context.Context, encode HWAccelEncode) error {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		return err
	}
	args := hwAccelProbeArgs(encode)
	conf := confinement{}.withGPU(hwAccelOfEncoder(encode.Encoder))
	cmd := probeCommand(ctx, ffmpegPath, conf, args)
	// Under the bounded supervisor (tree kill + reap on the probe's time-box)
	// with output discarded: the probe's verdict is the exit status alone.
	return supervise(ctx, cmd, io.Discard, io.Discard)
}

// probeSource is the probe's synthetic input. 256x256 clears AMF's minimum
// frame width (192 for HEVC, 256 for AV1), and NV12 keeps encoders on 4:2:0:
// testsrc's RGB24 would negotiate to GBRP, which NVENC treats as 4:4:4 and
// refuses for AV1 on hardware that encodes 4:2:0 AV1 fine.
const probeSource = "testsrc=duration=0.1:size=256x256:rate=10,format=nv12"

func hwAccelProbeArgs(encode HWAccelEncode) []string {
	encoder := encode.Encoder
	accel := hwAccelOfEncoder(encoder)
	// A 1-frame synthetic source encoded to the null muxer: the cheapest way to
	// force ffmpeg to initialize the hardware encoder. -v error keeps the probe
	// quiet; a real failure still returns a non-zero exit.
	args := []string{
		"-v", "error",
		"-f", "lavfi",
	}
	args = append(args, syntheticInputArgs()...)
	args = append(args,
		"-i", probeSource,
		"-frames:v", "1",
	)
	if accel == HWAccelQSV {
		// The probe initialises QSV on the selected node exactly as the encode
		// does (CORE-2092), so a pass proves the GPU the encode will use.
		args = append(qsvInitArgs(), args...)
	}
	if accel == HWAccelVAAPI {
		args = []string{
			"-v", "error",
			"-vaapi_device", vaapiDevicePath(),
			"-f", "lavfi",
		}
		args = append(args, syntheticInputArgs()...)
		args = append(args,
			"-i", probeSource,
			"-frames:v", "1",
			"-vf", "format=nv12,hwupload",
		)
	}
	args = append(args, "-c:v", encoder)
	if encode.LowPower && hwAccelLowPowerCapable(accel) {
		args = append(args, lowPowerArgs...)
	}
	// The probe encodes with the rate control real encodes use (CORE-2089):
	// Intel's low-power path needs HuC firmware for VBR but not for CQP, so a
	// probe without a bitrate could pass where every real encode fails.
	probe := Rendition{hwAccel: accel, VideoCodec: encoderCodec(encoder), VideoKbps: probeVideoKbps}
	if probe.VideoCodec == "hevc" {
		args = append(args, "-profile:v", "main")
	}
	args = append(args, probe.rateControlArgs()...)
	return append(args, "-f", "null", "-")
}

// probeVideoKbps is the bitrate target of the probe encode.
const probeVideoKbps = 1000

// encoderCodec is the codec an FFmpeg encoder name encodes ("hevc_qsv" →
// "hevc").
func encoderCodec(encoder string) string {
	codec, _, _ := strings.Cut(encoder, "_")
	return codec
}

// lowPowerArgs selects the low-power (VDENC) encode on QSV and VA-API.
var lowPowerArgs = []string{"-low_power", "1"}

// vaapiDevicePath is the render node QSV and VA-API use: the node installed by
// SetRenderNode (CORE-2092), else the first sorted /dev/dri/renderD*.
func vaapiDevicePath() string {
	if selected := selectedRenderNode.Load(); selected != nil {
		return *selected
	}
	entries, err := os.ReadDir("/dev/dri")
	if err != nil {
		return "/dev/dri/renderD128"
	}
	renderNodes := make([]string, 0, len(entries))
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "renderD") {
			renderNodes = append(renderNodes, filepath.Join("/dev/dri", entry.Name()))
		}
	}
	if len(renderNodes) == 0 {
		return "/dev/dri/renderD128"
	}
	slices.Sort(renderNodes)
	return renderNodes[0]
}
