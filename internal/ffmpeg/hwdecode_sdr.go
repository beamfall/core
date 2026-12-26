package ffmpeg

// SDR device decode (CORE-0024, ADR-0075 Amendment 2026-07-26 D4): an 8-bit
// H.264, HEVC or AV1 source is decoded and scaled on the encoder's device only
// after this process's FFmpeg decoded a real sample of that codec class there
// and returned the picture a software decode returns. Every other class, and
// every class whose probe failed, keeps today's software decode.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

func encodeThreads(hw HWAccel) string {
	return encodeThreadsForCPU(hw, runtime.NumCPU())
}

func encodeThreadsForCPU(hw HWAccel, cpus int) string {
	if cpus < 1 {
		cpus = 1
	}
	if hw == "" {
		return strconv.Itoa(min(max(cpus/2, min(cpus, 4)), 8))
	}
	return strconv.Itoa(max(1, min(cpus/2, 4)))
}

func (r Rendition) withSDRDeviceDecode(on bool) Rendition {
	r.sdrDeviceDecode = on
	return r
}

// sdrDeviceDecodeEligible reports whether this rendition's shape allows the
// SDR device-decode chain: an 8-bit source in a codec class the decode probe
// certifies, re-encoded on a hardware backend with no system-memory filter. It
// says nothing about the host; the probe decides that.
func (r Rendition) sdrDeviceDecodeEligible() bool {
	switch r.hwAccel {
	case HWAccelNVENC, HWAccelVAAPI, HWAccelQSV, HWAccelVideoToolbox:
	default:
		return false
	}
	if r.CopyVideo || r.AudioOnly || r.needsToneMap() {
		return false
	}
	if !r.adjust.IsZero() && r.adjust.Tempo != 0 && r.adjust.Tempo != 1 {
		return false
	}
	if r.burnSubtitleIndex != 0 || interlacedFieldOrder(r.FieldOrder) || nonSquareSampleAspect(r.SampleAspectRatio) {
		return false
	}
	if _, composed := r.Picture(); composed {
		return false
	}
	// scale_vt preserves the input depth. A missing bits_per_raw_sample
	// can hide Main 10, so only keep known 8-bit HEVC output on device.
	if r.hwAccel == HWAccelVideoToolbox && r.VideoCodec == "hevc" && r.SourceVideoBitDepth != 8 {
		return false
	}
	if r.SourceVideoBitDepth > 8 {
		return false
	}
	_, probed := sdrDecodeSamples[r.SourceVideoCodec]
	return probed
}

func (r Rendition) usesSDRDeviceDecode() bool {
	return r.sdrDeviceDecode && r.sdrDeviceDecodeEligible()
}

func (r Rendition) sdrDeviceDecodeInputArgs() []string {
	switch r.hwAccel {
	case HWAccelNVENC:
		return []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}
	case HWAccelVAAPI:
		return []string{"-hwaccel", "vaapi", "-hwaccel_device", vaapiDevicePath(), "-hwaccel_output_format", "vaapi"}
	case HWAccelQSV:
		node := vaapiDevicePath()
		return []string{
			"-init_hw_device", "vaapi=va:" + node,
			"-init_hw_device", "qsv=qs@va",
			"-hwaccel", "vaapi",
			"-hwaccel_device", "va",
			"-hwaccel_output_format", "vaapi",
		}
	case HWAccelVideoToolbox:
		// Frames stay in VideoToolbox surfaces through scale_vt and into the
		// VideoToolbox encoder, which consumes them directly.
		return []string{"-hwaccel", "videotoolbox", "-hwaccel_output_format", "videotoolbox_vld"}
	default:
		return nil
	}
}

func (r Rendition) sdrDeviceDecodeFilters() []string {
	switch r.hwAccel {
	case HWAccelNVENC:
		if r.Height > 0 {
			return []string{fmt.Sprintf("scale_cuda=-2:min(ih\\,%d):format=nv12", r.Height)}
		}
		return []string{"scale_cuda=format=nv12"}
	case HWAccelVAAPI:
		if r.Height > 0 {
			return []string{fmt.Sprintf("scale_vaapi=w=-2:h=min(ih\\,%d):format=nv12", r.Height)}
		}
		return []string{"scale_vaapi=format=nv12"}
	case HWAccelQSV:
		scale := "scale_vaapi=format=nv12"
		if r.Height > 0 {
			scale = fmt.Sprintf("scale_vaapi=w=-2:h=min(ih\\,%d):format=nv12", r.Height)
		}
		return []string{scale, "hwmap=derive_device=qsv:reverse=1", "format=qsv"}
	case HWAccelVideoToolbox:
		if r.Height > 0 {
			return []string{fmt.Sprintf("scale_vt=w=-2:h=min(ih\\,%d)", r.Height)}
		}
		return nil
	default:
		return nil
	}
}

const (
	// sdrDecodeSampleSize is the edge of the encoded sample. Hardware decoders
	// refuse very small pictures, and the sample is twice the probe height so
	// the device scaler has to resize rather than pass frames through.
	sdrDecodeSampleSize  = 128
	sdrDecodeProbeHeight = 64
	// sdrDecodeMaxMeanDelta bounds the mean absolute luma difference between
	// the device leg and the software leg on the 16x16 readback. Decoding is
	// bit-exact for every class probed, so only the scalers differ (about 2.5
	// on VideoToolbox); a blank, green or corrupt picture misses by far more.
	sdrDecodeMaxMeanDelta = 8.0

	sdrDecodeRenderTimeout = 8 * time.Second
	// Three renders: the sample encode, the software leg and the device leg.
	sdrDecodeProbeTimeout = 30 * time.Second
)

// sdrDecodeSample is how the probe encodes one codec class's sample in
// software, and the raw format both legs demux it with.
type sdrDecodeSample struct {
	encoder string
	params  []string
	format  string
}

// sdrDecodeSamples lists the SDR codec classes the probe certifies.
var sdrDecodeSamples = map[string]sdrDecodeSample{
	"h264": {encoder: "libx264", format: "h264"},
	"hevc": {encoder: "libx265", params: []string{"-x265-params", "log-level=error"}, format: "hevc"},
	"av1":  {encoder: "libsvtav1", params: []string{"-preset", "12"}, format: "ivf"},
}

// sdrDecodeKey keys one decode verdict: the encoder backend, the source codec
// class and the FFmpeg build that was probed.
type sdrDecodeKey struct {
	backend  HWAccel
	codec    string
	identity string
}

var (
	sdrDeviceDecodeMu       sync.Mutex
	sdrDeviceDecodeVerdicts = map[sdrDecodeKey]*sharedResolution[HWAccelStatus]{}
)

func sdrDecodeVerdictEntry(key sdrDecodeKey) *sharedResolution[HWAccelStatus] {
	sdrDeviceDecodeMu.Lock()
	defer sdrDeviceDecodeMu.Unlock()
	entry, cached := sdrDeviceDecodeVerdicts[key]
	if !cached {
		entry = &sharedResolution[HWAccelStatus]{}
		sdrDeviceDecodeVerdicts[key] = entry
	}
	return entry
}

// selectRenditionSDRDeviceDecode decides at spawn time whether one SDR
// rendition decodes on its encoder's device. It is a variable so a test can
// pin the decision rather than probe whatever hardware the host has.
var selectRenditionSDRDeviceDecode = func(ctx context.Context, r Rendition) bool {
	if !r.sdrDeviceDecodeEligible() {
		return false
	}
	return sdrDeviceDecodeCapabilityFor(ctx, r.hwAccel, r.SourceVideoCodec) == HWAccelWorking
}

// sdrDeviceDecodeCapabilityFor returns this runtime's decode verdict for one
// (backend, codec class) pair, probing on first use. Like the tone-map
// verdicts it is kept in memory only, per FFmpeg identity, so a new build is
// probed again. Anything short of a verdict reads as unavailable.
func sdrDeviceDecodeCapabilityFor(ctx context.Context, backend HWAccel, codec string) HWAccelStatus {
	identity, err := currentFFmpegIdentityKey(ctx)
	if err != nil {
		return HWAccelUnavailable
	}
	entry := sdrDecodeVerdictEntry(sdrDecodeKey{backend: backend, codec: codec, identity: identity})
	status, err := entry.wait(ctx, func() (HWAccelStatus, error) {
		return ProbeSDRDeviceDecode(context.Background(), backend, codec), nil
	})
	if err != nil {
		return HWAccelUnavailable
	}
	return status
}

// ProbeSDRDeviceDecode certifies hardware decode of one 8-bit codec class on
// backend. It encodes a small sample in software, then decodes and scales it
// twice: with the production device argv, and in software. It returns
// working only when the device frame matches the software one,
// configured-but-failed when the device leg errors, hangs or returns a wrong
// picture, and unavailable when nothing could be measured. It has no branch
// that assumes support.
func ProbeSDRDeviceDecode(ctx context.Context, backend HWAccel, codec string) HWAccelStatus {
	return probeSDRDeviceDecode(ctx, backend, codec, nil)
}

// probeSDRDeviceDecode is ProbeSDRDeviceDecode with an injectable runner; nil
// runs FFmpeg confined to the sample's directory with the backend's GPU grant.
func probeSDRDeviceDecode(ctx context.Context, backend HWAccel, codec string, run DeviceDecodeRunner) HWAccelStatus {
	sample, known := sdrDecodeSamples[codec]
	r := sdrDecodeProbeRendition(backend, codec)
	if !known || !r.usesSDRDeviceDecode() {
		return HWAccelUnavailable
	}
	dir, err := os.MkdirTemp("", "beamfall-sdr-decode-*")
	if err != nil {
		return HWAccelUnavailable
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if run == nil {
		run = confinedDeviceDecodeRunner(confinement{ReadOnly: []string{dir}}.withGPU(backend))
	}
	ctx, cancel := context.WithTimeout(ctx, sdrDecodeProbeTimeout)
	defer cancel()

	encoded, err := sdrDecodeRender(ctx, run, sdrDecodeSampleArgs(sample))
	if err != nil || len(encoded) == 0 {
		// No sample (a build without the software encoder): nothing measured.
		return HWAccelUnavailable
	}
	path := filepath.Join(dir, "sample."+sample.format)
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		return HWAccelUnavailable
	}
	software := []string{fmt.Sprintf("scale=-2:min(ih\\,%d)", sdrDecodeProbeHeight)}
	control, err := sdrDecodeRender(ctx, run, sdrDecodeLegArgs(nil, sample.format, path, software))
	if err != nil || len(control) != toneMapProbeFrameBytes {
		return HWAccelUnavailable
	}
	device, err := sdrDecodeRender(ctx, run, sdrDecodeLegArgs(r.sdrDeviceDecodeInputArgs(), sample.format, path, r.sdrDeviceDecodeProbeFilters()))
	if err != nil {
		if failure := classifyToneMapRenderError(err); failure == ToneMapFailureChainUnrunnable || failure == ToneMapFailureTimeout {
			return HWAccelConfiguredFailed
		}
		return HWAccelUnavailable
	}
	if len(device) != toneMapProbeFrameBytes || meanAbsDelta(device, control) > sdrDecodeMaxMeanDelta {
		return HWAccelConfiguredFailed
	}
	return HWAccelWorking
}

// sdrDecodeProbeRendition is the smallest rendition that emits the
// production device-decode argv for one class.
func sdrDecodeProbeRendition(backend HWAccel, codec string) Rendition {
	return Rendition{
		Height:              sdrDecodeProbeHeight,
		VideoCodec:          "h264",
		SourceVideoCodec:    codec,
		SourceVideoBitDepth: 8,
		hwAccel:             backend,
		sdrDeviceDecode:     true,
	}
}

// sdrDeviceDecodeProbeFilters is the production device graph, then the
// download a readback needs because every backend's graph ends on device
// frames.
func (r Rendition) sdrDeviceDecodeProbeFilters() []string {
	return append(r.sdrDeviceDecodeFilters(), "hwdownload", "format=nv12")
}

func sdrDecodeRender(ctx context.Context, run DeviceDecodeRunner, args []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, sdrDecodeRenderTimeout)
	defer cancel()
	return run(ctx, args)
}

// sdrDecodeSampleArgs encodes one 8-bit 4:2:0 frame of a busy test pattern,
// so a decoder that returns a blank or shifted picture cannot match.
func sdrDecodeSampleArgs(sample sdrDecodeSample) []string {
	args := []string{"-hide_banner", "-nostdin", "-v", "error", "-f", "lavfi"}
	args = append(args, syntheticInputArgs()...)
	args = append(args,
		"-i", fmt.Sprintf("testsrc2=s=%[1]dx%[1]d:r=1:d=1", sdrDecodeSampleSize),
		"-frames:v", "1",
		"-pix_fmt", "yuv420p",
		"-c:v", sample.encoder,
	)
	args = append(args, sample.params...)
	return append(args, "-f", sample.format, "-")
}

// sdrDecodeLegArgs renders one leg: the decoder options, the sample, then the
// leg's filters and the readback to the 16x16 probe frame.
func sdrDecodeLegArgs(input []string, format, sample string, filters []string) []string {
	graph := append(append([]string(nil), filters...),
		fmt.Sprintf("scale=%d:%d", toneMapProbeWidth, toneMapProbeHeight), toneMapProbeReadback)
	args := []string{"-hide_banner", "-nostdin", "-v", "error"}
	args = append(args, input...)
	args = append(args, "-f", format)
	args = append(args, inputProtocolArgs()...)
	return append(args, "-i", sample, "-frames:v", "1", "-vf", strings.Join(graph, ","), "-f", "rawvideo", "-")
}

// meanAbsDelta is the mean absolute difference of two equal-length frames.
func meanAbsDelta(a, b []byte) float64 {
	var total int
	for i := range a {
		d := int(a[i]) - int(b[i])
		if d < 0 {
			d = -d
		}
		total += d
	}
	return float64(total) / float64(len(a))
}
