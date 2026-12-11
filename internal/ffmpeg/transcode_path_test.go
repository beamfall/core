package ffmpeg

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// GCR-005-B: one per-path transcode suite. Every hardware encode path the
// probe can select is driven end to end through the injected probe seam —
// probe verdict, selection, the runner's encode policy, and the argv a
// rendition spawns with — and each path is asserted three ways: the path
// passes (its encoder, device and upload arguments are emitted), it fails
// (the rendition falls back to libx264 with nothing of the accelerator left
// in its argv), and H.264 passes while HEVC fails (only the HEVC rendition
// falls back). No real hardware is needed.

// transcodePath is one hardware encode path: the host it is probed on, the
// encoders its H.264 and HEVC renditions take, and the argv tokens only that
// path emits.
type transcodePath struct {
	name    string
	goos    string
	dri     bool
	accel   HWAccel
	h264    string
	hevc    string
	markers []string
}

var transcodePaths = []transcodePath{
	{name: "qsv-linux", goos: "linux", dri: true, accel: HWAccelQSV, h264: "h264_qsv", hevc: "hevc_qsv",
		markers: []string{"-init_hw_device", "child_device=", "format=nv12"}},
	{name: "vaapi-linux", goos: "linux", dri: true, accel: HWAccelVAAPI, h264: "h264_vaapi", hevc: "hevc_vaapi",
		markers: []string{"-vaapi_device", "format=nv12,hwupload"}},
	{name: "nvenc-linux", goos: "linux", accel: HWAccelNVENC, h264: "h264_nvenc", hevc: "hevc_nvenc"},
	{name: "videotoolbox-darwin", goos: "darwin", accel: HWAccelVideoToolbox, h264: "h264_videotoolbox", hevc: "hevc_videotoolbox"},
	{name: "nvenc-windows", goos: "windows", accel: HWAccelNVENC, h264: "h264_nvenc", hevc: "hevc_nvenc"},
	{name: "qsv-windows", goos: "windows", accel: HWAccelQSV, h264: "h264_qsv", hevc: "hevc_qsv",
		markers: []string{"-init_hw_device", "child_device_type=d3d11va", "format=nv12"}},
	{name: "amf-windows", goos: "windows", accel: HWAccelAMF, h264: "h264_amf", hevc: "hevc_amf",
		markers: []string{"format=nv12"}},
}

// hardwareArgvTokens appear only in a hardware encode's argv. A software
// fallback carrying any of them would launch, or half-launch, the accelerator
// it was supposed to drop.
var hardwareArgvTokens = []string{
	"_qsv", "_vaapi", "_nvenc", "_videotoolbox", "_amf",
	"-init_hw_device", "-vaapi_device", "hwupload", "format=nv12", "-low_power",
}

// setTranscodeHostOS builds encode argv as if on goos for the rest of the test.
func setTranscodeHostOS(t *testing.T, goos string) {
	t.Helper()
	prev := hostOS
	hostOS = goos
	t.Cleanup(func() { hostOS = prev })
}

// probePath runs the startup probe on the path's host with exactly the named
// encoders working.
func probePath(path transcodePath, working ...string) HWAccelResult {
	results := map[string]error{}
	for _, encoder := range working {
		results[encoder] = nil
	}
	stub := &stubHWAccelRunner{results: results}
	return ProbeHardwareAccel(context.Background(), HWAccelOptions{
		Runner:               stub.runStrict,
		GOOS:                 path.goos,
		DRIPresent:           func() bool { return path.dri },
		ConfiguredPreference: path.accel,
	})
}

// runnerFor applies a probe result to a fresh runner the way server startup
// does: select, then hand the selected accelerator's verified encode over.
func runnerFor(result HWAccelResult, preferred HWAccel) *Runner {
	runner := New()
	runner.SetHardwareEncode(result.HardwareEncode(SelectHWAccel(result, preferred)))
	return runner
}

// renditionArgv is the encode-side argv a rendition spawns with: device
// initialisation, the filter graph and rate control, and the encoder.
func renditionArgv(runner *Runner, codec string) (Rendition, string) {
	rendition := runner.hardwareRendition(Rendition{Height: 720, VideoKbps: 4000, VideoCodec: codec})
	argv := slices.Concat(rendition.inputArgs(), rendition.args(), rendition.videoArgs())
	return rendition, strings.Join(argv, " ")
}

func assertHardwareEncode(t *testing.T, path transcodePath, runner *Runner, codec, encoder string) {
	t.Helper()
	rendition, argv := renditionArgv(runner, codec)
	if rendition.hwAccel != path.accel {
		t.Fatalf("%s rendition accel = %q, want %q", codecName(codec), rendition.hwAccel, path.accel)
	}
	if got := rendition.videoArgs(); len(got) < 2 || got[1] != encoder {
		t.Fatalf("%s videoArgs = %v, want encoder %s", codecName(codec), got, encoder)
	}
	for _, marker := range path.markers {
		if !strings.Contains(argv, marker) {
			t.Fatalf("%s argv = %q, want %q", codecName(codec), argv, marker)
		}
	}
}

func assertSoftwareFallback(t *testing.T, runner *Runner, codec string) {
	t.Helper()
	rendition, argv := renditionArgv(runner, codec)
	if rendition.hwAccel != "" || rendition.hwLowPower {
		t.Fatalf("%s fallback rendition = accel %q lowPower %v, want software", codecName(codec), rendition.hwAccel, rendition.hwLowPower)
	}
	if got := rendition.videoArgs(); len(got) < 2 || got[1] != "libx264" {
		t.Fatalf("%s fallback videoArgs = %v, want libx264", codecName(codec), got)
	}
	for _, token := range hardwareArgvTokens {
		if strings.Contains(argv, token) {
			t.Fatalf("%s fallback argv = %q carries hardware token %q", codecName(codec), argv, token)
		}
	}
}

func codecName(codec string) string {
	if codec == "" {
		return "h264"
	}
	return codec
}

func TestTranscodePathPassesOnItsVerifiedEncoder(t *testing.T) {
	for _, path := range transcodePaths {
		t.Run(path.name, func(t *testing.T) {
			setTranscodeHostOS(t, path.goos)
			result := probePath(path, path.h264, path.hevc)
			if !result.Supports(path.accel) || !result.SupportsHEVC(path.accel) {
				t.Fatalf("probe = %+v, want %s working with HEVC", result.Results, path.accel)
			}
			if got := SelectHWAccel(result, path.accel); got != path.accel {
				t.Fatalf("SelectHWAccel = %q, want %q", got, path.accel)
			}
			runner := runnerFor(result, path.accel)
			assertHardwareEncode(t, path, runner, "", path.h264)
			assertHardwareEncode(t, path, runner, "hevc", path.hevc)
			if !runner.SupportsTranscodeCodec("hevc") {
				t.Fatal("SupportsTranscodeCodec(hevc) = false on a verified HEVC path")
			}
		})
	}
}

func TestTranscodePathFallsBackToSoftwareWhenItsProbeFails(t *testing.T) {
	for _, path := range transcodePaths {
		t.Run(path.name, func(t *testing.T) {
			setTranscodeHostOS(t, path.goos)
			result := probePath(path)
			if got := statusByAccel(result)[path.accel]; got != HWAccelConfiguredFailed {
				t.Fatalf("status = %q, want %q for the configured, failing path", got, HWAccelConfiguredFailed)
			}
			if !result.SoftwareOnly() {
				t.Fatalf("Working = %v, want software-only", result.Working)
			}
			if got := SelectHWAccel(result, path.accel); got != "" {
				t.Fatalf("SelectHWAccel = %q, want software", got)
			}
			runner := runnerFor(result, path.accel)
			assertSoftwareFallback(t, runner, "")
			assertSoftwareFallback(t, runner, "hevc")
			if runner.SupportsTranscodeCodec("hevc") {
				t.Fatal("SupportsTranscodeCodec(hevc) = true with software transcode")
			}
		})
	}
}

func TestTranscodePathFallsBackOnlyForTheUnverifiedCodec(t *testing.T) {
	for _, path := range transcodePaths {
		t.Run(path.name, func(t *testing.T) {
			setTranscodeHostOS(t, path.goos)
			result := probePath(path, path.h264)
			if !result.Supports(path.accel) || result.SupportsHEVC(path.accel) {
				t.Fatalf("probe = %+v, want %s working without HEVC", result.Results, path.accel)
			}
			runner := runnerFor(result, path.accel)
			assertHardwareEncode(t, path, runner, "", path.h264)
			assertSoftwareFallback(t, runner, "hevc")
			if runner.SupportsTranscodeCodec("hevc") {
				t.Fatal("SupportsTranscodeCodec(hevc) = true with HEVC unverified")
			}
		})
	}
}

// GCR-005-E: the probe reports capability truthfully. For every host and
// every combination of working H.264 and HEVC encoders among its candidates,
// the report claims exactly what works — no more, no less — and what the
// report claims is exactly what the transcoder then does: a path reported
// working is the one renditions encode on, a codec reported unverified is
// neither advertised nor encoded on the device.
func TestHWAccelProbeReportIsTruthful(t *testing.T) {
	for _, host := range []struct {
		goos string
		dri  bool
	}{{"linux", true}, {"linux", false}, {"darwin", false}, {"windows", false}} {
		candidates := hwAccelCandidates(host.goos, host.dri)
		var encoders []string
		for _, accel := range candidates {
			encoders = append(encoders, hwAccelEncoder[accel], hwAccelHEVCEncoder[accel])
		}
		for mask := range 1 << len(encoders) {
			working := map[string]bool{}
			var names []string
			for i, encoder := range encoders {
				if mask&(1<<i) != 0 {
					working[encoder] = true
					names = append(names, encoder)
				}
			}
			t.Run(fmt.Sprintf("%s-dri=%v/%s", host.goos, host.dri, strings.Join(append([]string{"none"}, names...), "+")), func(t *testing.T) {
				setTranscodeHostOS(t, host.goos)
				result := probePath(transcodePath{goos: host.goos, dri: host.dri}, names...)
				assertProbeReportTruthful(t, host.goos, candidates, working, result)
			})
		}
	}
}

func assertProbeReportTruthful(t *testing.T, goos string, candidates []HWAccel, working map[string]bool, result HWAccelResult) {
	t.Helper()
	var reported, wantWorking []HWAccel
	for _, probe := range result.Results {
		reported = append(reported, probe.Accelerator)
		h264Works := slices.Contains(candidates, probe.Accelerator) && working[hwAccelEncoder[probe.Accelerator]]
		wantStatus := HWAccelUnavailable
		if h264Works {
			wantStatus = HWAccelWorking
			wantWorking = append(wantWorking, probe.Accelerator)
		}
		if probe.Status != wantStatus {
			t.Fatalf("%s status = %q, want %q", probe.Accelerator, probe.Status, wantStatus)
		}
		if wantHEVC := h264Works && working[hwAccelHEVCEncoder[probe.Accelerator]]; probe.HEVC != wantHEVC {
			t.Fatalf("%s HEVC = %v, want %v (an HEVC verdict is never inferred)", probe.Accelerator, probe.HEVC, wantHEVC)
		}
		if probe.AV1 || probe.LowPower {
			t.Fatalf("%s reports AV1 %v / low-power %v, but neither was proven", probe.Accelerator, probe.AV1, probe.LowPower)
		}
	}
	if !slices.Equal(reported, reportedHWAccels(goos)) {
		t.Fatalf("reported rows = %v, want %v", reported, reportedHWAccels(goos))
	}
	if !slices.Equal(result.Working, wantWorking) {
		t.Fatalf("Working = %v, want %v", result.Working, wantWorking)
	}

	selected := SelectHWAccel(result, "")
	if (selected == "") != result.SoftwareOnly() || (selected != "" && !result.Supports(selected)) {
		t.Fatalf("selected %q disagrees with the report %+v", selected, result.Results)
	}
	runner := runnerFor(result, "")
	h264, _ := renditionArgv(runner, "")
	if h264.hwAccel != selected {
		t.Fatalf("H.264 renditions encode on %q, but the report selected %q", h264.hwAccel, selected)
	}
	hevcReported := selected != "" && result.SupportsHEVC(selected)
	if runner.SupportsTranscodeCodec("hevc") != hevcReported {
		t.Fatalf("SupportsTranscodeCodec(hevc) = %v, report says %v", runner.SupportsTranscodeCodec("hevc"), hevcReported)
	}
	hevc, _ := renditionArgv(runner, "hevc")
	if wantAccel := map[bool]HWAccel{true: selected, false: ""}[hevcReported]; hevc.hwAccel != wantAccel {
		t.Fatalf("HEVC renditions encode on %q, want %q from the report", hevc.hwAccel, wantAccel)
	}
}
