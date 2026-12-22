package ffmpeg

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func deviceDecodeRendition(accel HWAccel) Rendition {
	return Rendition{
		Height:              1080,
		VideoCodec:          "h264",
		ColorTransfer:       "smpte2084",
		ColorPrimaries:      "bt2020",
		SourceVideoCodec:    "hevc",
		SourceVideoBitDepth: 10,
		SourceVideoProfile:  "Main 10",
	}.withHWAccel(accel).withToneMapAccel(accel)
}

// TestDeviceDecodeChainKeepsEveryFrameOnTheDevice pins the argv a verified
// rendition emits: the hardware decoder before the input, one device chain, and
// no system-memory scale, upload or download.
func TestDeviceDecodeChainKeepsEveryFrameOnTheDevice(t *testing.T) {
	node := vaapiDevicePath()
	for accel, target := range map[HWAccel]string{HWAccelQSV: "qsv", HWAccelVAAPI: "vaapi"} {
		rendition := deviceDecodeRendition(accel).withDeviceDecode(true)

		wantInput := []string{"-init_hw_device", "vaapi=va:" + node}
		if accel == HWAccelQSV {
			wantInput = append(wantInput, "-init_hw_device", "qsv=qs@va")
		}
		wantInput = append(wantInput,
			"-init_hw_device", "opencl=ocl@va", "-filter_hw_device", "ocl",
			"-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi")
		if got := rendition.inputArgs(); !slices.Equal(got, wantInput) {
			t.Fatalf("%s inputArgs = %v, want %v", accel, got, wantInput)
		}

		wantFilters := []string{
			`scale_vaapi=w=-2:h=min(ih\,1080):format=p010`,
			"hwmap=derive_device=opencl",
			toneMapOpenCLFilter,
			"hwmap=derive_device=" + target + ":reverse=1",
			"format=" + target,
		}
		if got := rendition.videoFilters(); !slices.Equal(got, wantFilters) {
			t.Fatalf("%s videoFilters = %v, want %v", accel, got, wantFilters)
		}
	}
}

// TestDeviceDecodeLeavesIneligibleRenditionsUnchanged: a rendition the chain
// cannot serve emits exactly the argv it did before, even when the host's
// verdict is on.
func TestDeviceDecodeLeavesIneligibleRenditionsUnchanged(t *testing.T) {
	cases := map[string]func(Rendition) Rendition{
		"h264 source":     func(r Rendition) Rendition { r.SourceVideoCodec = "h264"; return r },
		"unknown codec":   func(r Rendition) Rendition { r.SourceVideoCodec = ""; return r },
		"8-bit source":    func(r Rendition) Rendition { r.SourceVideoBitDepth = 8; return r },
		"unknown depth":   func(r Rendition) Rendition { r.SourceVideoBitDepth = 0; return r },
		"unknown profile": func(r Rendition) Rendition { r.SourceVideoProfile = ""; return r },
		"hevc 4:2:2 10":   func(r Rendition) Rendition { r.SourceVideoProfile = "Main 4:2:2 10"; return r },
		"hevc 4:4:4 10":   func(r Rendition) Rendition { r.SourceVideoProfile = "Main 4:4:4 10"; return r },
		"dolby vision 7":  func(r Rendition) Rendition { r.DoViProfile = 7; return r },
		"dolby vision 5":  func(r Rendition) Rendition { r.DoViProfile = 5; r.ColorTransfer = ""; return r },
		"dolby vision 8 over an sdr base": func(r Rendition) Rendition {
			r.DoViProfile = 8
			r.ColorTransfer = "bt709"
			return r
		},
		"sdr source":      func(r Rendition) Rendition { r.ColorTransfer = "bt709"; return r },
		"burned subtitle": func(r Rendition) Rendition { return r.WithBurnSubtitle(2) },
		"interlaced":      func(r Rendition) Rendition { r.FieldOrder = "tt"; return r },
		"anamorphic":      func(r Rendition) Rendition { r.SampleAspectRatio = "4:3"; return r },
		"nvenc encoder":   func(r Rendition) Rendition { return r.withHWAccel(HWAccelNVENC).withToneMapAccel(HWAccelNVENC) },
		"software encode": func(r Rendition) Rendition { return r.withHWAccel("").withToneMapAccel("") },
	}
	for name, shape := range cases {
		before := shape(deviceDecodeRendition(HWAccelQSV))
		after := before.withDeviceDecode(true)
		// withDeviceDecode moves the tone-map onto the encoder's backend, which
		// these cases already use, so any difference is the device chain.
		if before.deviceDecodeEligible() {
			t.Fatalf("%s: eligible, want ineligible", name)
		}
		if !slices.Equal(before.inputArgs(), after.inputArgs()) || !slices.Equal(before.videoFilters(), after.videoFilters()) {
			t.Fatalf("%s: argv changed\n before %v %v\n after  %v %v", name,
				before.inputArgs(), before.videoFilters(), after.inputArgs(), after.videoFilters())
		}
	}
}

// TestDeviceDecodeIsOffUntilVerified: without the verdict the rendition keeps
// the software decode, and clearing the accelerators turns the chain off.
func TestDeviceDecodeIsOffUntilVerified(t *testing.T) {
	rendition := deviceDecodeRendition(HWAccelQSV)
	if slices.Contains(rendition.inputArgs(), "-hwaccel") {
		t.Fatalf("unverified inputArgs = %v, want no hardware decode", rendition.inputArgs())
	}
	if rendition.withDeviceDecode(false).usesDeviceDecode() {
		t.Fatal("withDeviceDecode(false) uses the device chain")
	}
	cleared := rendition.withDeviceDecode(true).withHWAccel("").withToneMapAccel("")
	if cleared.usesDeviceDecode() || slices.Contains(cleared.inputArgs(), "-hwaccel") {
		t.Fatalf("cleared accelerators still emit the device chain: %v", cleared.inputArgs())
	}
}

// TestSelectRenditionDeviceDecodeNeverProbesIneligibleRenditions keeps the
// probe off the spawn path of every rendition it could not serve.
func TestSelectRenditionDeviceDecodeNeverProbesIneligibleRenditions(t *testing.T) {
	sdr := deviceDecodeRendition(HWAccelQSV)
	sdr.ColorTransfer = "bt709"
	if selectRenditionDeviceDecode(context.Background(), sdr) {
		t.Fatal("SDR rendition selected the device chain")
	}
}

// TestDeviceDecodeServesADolbyVisionProfile8BaseLayer: a profile 8 source is
// classed by its base layer, so it takes the same chain and the same verdict
// as a plain PQ or HLG source.
func TestDeviceDecodeServesADolbyVisionProfile8BaseLayer(t *testing.T) {
	plain := deviceDecodeRendition(HWAccelQSV).withDeviceDecode(true)
	for transfer, want := range map[string]TransferClass{"smpte2084": TransferClassPQ, "arib-std-b67": TransferClassHLG} {
		dv := deviceDecodeRendition(HWAccelQSV)
		dv.DoViProfile = 8
		dv.ColorTransfer = transfer
		if class, ok := dv.deviceDecodeClass(); !ok || class != want {
			t.Fatalf("%s base: class %q ok=%v, want %q", transfer, class, ok, want)
		}
		dv = dv.withDeviceDecode(true)
		if !dv.usesDeviceDecode() {
			t.Fatalf("%s base: device chain not used", transfer)
		}
		if !slices.Equal(dv.inputArgs(), plain.inputArgs()) || !slices.Equal(dv.videoFilters(), plain.videoFilters()) {
			t.Fatalf("%s base: argv differs from the plain source\n %v %v", transfer, dv.inputArgs(), dv.videoFilters())
		}
	}
}

// deviceDecodeFakeRunner answers the sample encode and the three legs.
type deviceDecodeFakeRunner struct {
	calls     [][]string
	sampleErr error
	candidate byte
	control   byte
	failLeg   string
}

func (f *deviceDecodeFakeRunner) run(_ context.Context, args []string) ([]byte, error) {
	f.calls = append(f.calls, args)
	graph := args[slices.Index(args, "-vf")+1]
	switch {
	case slices.Contains(args, "libx265"):
		return []byte("hevc-sample"), f.sampleErr
	case strings.Contains(graph, "tonemap_opencl"):
		if f.failLeg == "candidate" {
			return nil, errors.New("exit status 1")
		}
		return flatFrame(toneMapProbeFrameBytes, f.candidate), nil
	case strings.Contains(graph, "scale_vaapi"):
		if f.failLeg == "control" {
			return nil, errors.New("exit status 1")
		}
		return flatFrame(toneMapProbeFrameBytes, f.control), nil
	default:
		return flatFrame(toneMapProbeFrameBytes, 176), nil
	}
}

func probeDeviceDecodeWith(fake *deviceDecodeFakeRunner, class TransferClass) ToneMapProbe {
	return ProbeDeviceDecode(context.Background(), DeviceDecodeOptions{
		ToneMapOptions: ToneMapOptions{
			Backend:       HWAccelQSV,
			Class:         class,
			GOOS:          "linux",
			DevicePresent: alwaysPresent,
		},
		Run: fake.run,
	})
}

// TestDeviceDecodeProbeRunsTheProductionChainAgainstADecodedControl pins the
// four commands and the verdict's baseline.
func TestDeviceDecodeProbeRunsTheProductionChainAgainstADecodedControl(t *testing.T) {
	fake := &deviceDecodeFakeRunner{candidate: 116, control: 176}
	probe := probeDeviceDecodeWith(fake, TransferClassPQ)
	if probe.Status != ToneMapWorking || probe.PassthroughControl != PassthroughControlFailedAsRequired {
		t.Fatalf("probe = %+v, want working with a failed control", probe)
	}
	if probe.BaselineHighlight != highlightSampleOf(176) || probe.ToneMappedHighlight != highlightSampleOf(116) {
		t.Fatalf("probe measured %v -> %v, want control 176 -> candidate 116", probe.BaselineHighlight, probe.ToneMappedHighlight)
	}
	if len(fake.calls) != 4 {
		t.Fatalf("commands = %d, want 4 (sample, candidate, control, plain)", len(fake.calls))
	}

	sample := fake.calls[0]
	if !slices.Contains(sample, "smpte2084") || !slices.Contains(sample, "nullsrc=s=128x128:r=1:d=0.1") {
		t.Fatalf("sample argv = %v, want a 128x128 PQ encode", sample)
	}

	want := BuildToneMapChain(ToneMapChainRequest{Backend: HWAccelQSV, DeviceDecode: true, Download: true, Height: deviceDecodeProbeHeight})
	candidate := fake.calls[1]
	input := slices.Index(candidate, "-i")
	for _, arg := range append(slices.Clone(want.InitArgs), want.InputArgs...) {
		if at := slices.Index(candidate, arg); at < 0 || at > input {
			t.Fatalf("candidate argv = %v, want %q before -i", candidate, arg)
		}
	}
	wantGraph := strings.Join(want.Filters, ",") + ",scale=16:16,format=gray"
	if got := candidate[slices.Index(candidate, "-vf")+1]; got != wantGraph {
		t.Fatalf("candidate graph = %q, want %q", got, wantGraph)
	}
	if got, wantControl := fake.calls[2][slices.Index(fake.calls[2], "-vf")+1],
		want.Filters[0]+",hwdownload,format=p010,scale=16:16,format=gray"; got != wantControl {
		t.Fatalf("control graph = %q, want %q", got, wantControl)
	}
	plain := fake.calls[3]
	if slices.Contains(plain, "-hwaccel") || plain[slices.Index(plain, "-vf")+1] != "scale=16:16,format=gray" {
		t.Fatalf("plain argv = %v, want a software decode and the readback only", plain)
	}
	if _, err := os.Stat(candidate[input+1]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("sample file %s left behind (err %v)", candidate[input+1], err)
	}
}

func TestDeviceDecodeProbeTagsAnHLGSample(t *testing.T) {
	fake := &deviceDecodeFakeRunner{candidate: 116, control: 176}
	if probe := probeDeviceDecodeWith(fake, TransferClassHLG); probe.Status != ToneMapWorking {
		t.Fatalf("probe = %+v, want working", probe)
	}
	if !slices.Contains(fake.calls[0], "arib-std-b67") {
		t.Fatalf("sample argv = %v, want an HLG transfer", fake.calls[0])
	}
}

// TestDeviceDecodeProbeFailsClosed covers every way the probe can end without
// proof.
func TestDeviceDecodeProbeFailsClosed(t *testing.T) {
	cases := map[string]struct {
		fake *deviceDecodeFakeRunner
		want ToneMapFailure
	}{
		"tone-map is a no-op":      {&deviceDecodeFakeRunner{candidate: 170, control: 176}, ToneMapFailureNoTransform},
		"tone-map crushes":         {&deviceDecodeFakeRunner{candidate: 10, control: 176}, ToneMapFailureCrushed},
		"chain does not run":       {&deviceDecodeFakeRunner{candidate: 116, control: 176, failLeg: "candidate"}, ToneMapFailureChainUnrunnable},
		"control does not run":     {&deviceDecodeFakeRunner{candidate: 116, control: 176, failLeg: "control"}, ToneMapFailureInconclusive},
		"decode alone darkens":     {&deviceDecodeFakeRunner{candidate: 80, control: 110}, ToneMapFailureInconclusive},
		"sample cannot be encoded": {&deviceDecodeFakeRunner{sampleErr: errors.New("exit status 1")}, ToneMapFailureInconclusive},
	}
	for name, tc := range cases {
		probe := probeDeviceDecodeWith(tc.fake, TransferClassPQ)
		if probe.Status != ToneMapUnsupported || probe.Failure != tc.want {
			t.Fatalf("%s: probe = %+v, want unsupported/%s", name, probe, tc.want)
		}
	}

	absent := ProbeDeviceDecode(context.Background(), DeviceDecodeOptions{ToneMapOptions: ToneMapOptions{
		Backend: HWAccelQSV, GOOS: "linux", DevicePresent: func(HWAccel, string) bool { return false },
	}})
	if absent.Failure != ToneMapFailureUnavailable {
		t.Fatalf("absent device probe = %+v, want unavailable", absent)
	}
	nvenc := ProbeDeviceDecode(context.Background(), DeviceDecodeOptions{ToneMapOptions: ToneMapOptions{
		Backend: HWAccelNVENC, GOOS: "linux", DevicePresent: alwaysPresent,
	}})
	if nvenc.Failure != ToneMapFailureChainUnrunnable {
		t.Fatalf("NVENC probe = %+v, want chain-unrunnable (no device-decode chain)", nvenc)
	}
}

// TestUploadChainControlDownloadsWhatWasUploaded: without the tone-map the
// device holds the uploaded format, and hwdownload returns no other.
func TestUploadChainControlDownloadsWhatWasUploaded(t *testing.T) {
	chain := BuildToneMapChain(ToneMapChainRequest{Backend: HWAccelVAAPI, Download: true})
	control := toneMapChainWithoutTransform(chain)
	spec := hwToneMapSpecs[HWAccelVAAPI]
	if got, want := control.Filters[len(control.Filters)-1], "format="+spec.uploadFormat; got != want {
		t.Fatalf("control ends in %q, want %q: %v", got, want, control.Filters)
	}
}

func sdrDecodeRendition(accel HWAccel, codec string) Rendition {
	return Rendition{
		Height:              720,
		VideoCodec:          "h264",
		VideoKbps:           3000,
		SourceVideoCodec:    codec,
		SourceVideoBitDepth: 8,
	}.withHWAccel(accel)
}

// TestSDRDeviceDecodeVerifiedVideoToolboxHEVCStaysOnDevice pins the argv of a
// verified (videotoolbox, hevc) class: the hardware decoder before -i, a
// VideoToolbox scale, and no system-memory format hop or upload.
func TestSDRDeviceDecodeVerifiedVideoToolboxHEVCStaysOnDevice(t *testing.T) {
	argv := hlsArgs("/media/in.mkv", "/tmp/out", sdrDecodeRendition(HWAccelVideoToolbox, "hevc").withSDRDeviceDecode(true))
	hw, in := slices.Index(argv, "-hwaccel"), slices.Index(argv, "-i")
	if hw < 0 || in < 0 || hw > in || argv[hw+1] != "videotoolbox" {
		t.Fatalf("argv = %v, want -hwaccel videotoolbox before -i", argv)
	}
	if got := argv[hw+2 : hw+4]; !slices.Equal(got, []string{"-hwaccel_output_format", "videotoolbox_vld"}) {
		t.Fatalf("argv = %v, want VideoToolbox output frames", argv)
	}
	vf := slices.Index(argv, "-vf")
	if vf < 0 || argv[vf+1] != `scale_vt=w=-2:h=min(ih\,720)` {
		t.Fatalf("argv = %v, want only the VideoToolbox scale", argv)
	}
	joined := strings.Join(argv, " ")
	for _, hop := range []string{"format=yuv420p", "format=nv12", "hwupload", "hwdownload"} {
		if strings.Contains(joined, hop) {
			t.Fatalf("argv = %v, has software hop %q", argv, hop)
		}
	}
}

// TestSDRDeviceDecodeUnverifiedClassKeepsTodaysArgv: without a verdict, and
// for a shape the chain cannot serve, the argv is the software-decode argv.
func TestSDRDeviceDecodeUnverifiedClassKeepsTodaysArgv(t *testing.T) {
	want := []string{"-vf", `scale=-2:min(ih\,720)`, "-profile:v", "high", "-realtime", "1", "-b:v"}
	got := sdrDecodeRendition(HWAccelVideoToolbox, "hevc").args()
	if !slices.Equal(got[:len(want)], want) {
		t.Fatalf("unverified VideoToolbox hevc args = %v, want prefix %v", got, want)
	}
	for _, accel := range []HWAccel{HWAccelVideoToolbox, HWAccelVAAPI, HWAccelQSV, HWAccelNVENC} {
		for _, codec := range []string{"h264", "hevc", "av1"} {
			off := sdrDecodeRendition(accel, codec)
			if argv := hlsArgs("/m/in.mkv", "/t", off); slices.Contains(argv, "-hwaccel") {
				t.Fatalf("unverified %s/%s argv = %v, want software decode", accel, codec, argv)
			}
		}
		ineligible := map[string]func(Rendition) Rendition{
			"10-bit":   func(r Rendition) Rendition { r.SourceVideoBitDepth = 10; return r },
			"mpeg2":    func(r Rendition) Rendition { r.SourceVideoCodec = "mpeg2video"; return r },
			"tempo":    func(r Rendition) Rendition { r.adjust.Tempo = 1.5; return r },
			"no accel": func(r Rendition) Rendition { return r.withHWAccel("") },
		}
		for name, shape := range ineligible {
			base := shape(sdrDecodeRendition(accel, "hevc"))
			if !slices.Equal(hlsArgs("/m/in.mkv", "/t", base.withSDRDeviceDecode(true)), hlsArgs("/m/in.mkv", "/t", base)) {
				t.Fatalf("%s/%s: a verdict changed the argv of an ineligible rendition", accel, name)
			}
		}
	}
}

// sdrDecodeFake plays FFmpeg for the SDR decode probe: the sample encode, the
// software leg and the device leg, told apart by their argv.
type sdrDecodeFake struct {
	sampleErr, softwareErr, deviceErr error
	device                            []byte // the device leg's frame; nil copies the software frame
	deviceArgv                        []string
	calls                             int
}

func sdrDecodePattern() []byte {
	frame := make([]byte, toneMapProbeFrameBytes)
	for i := range frame {
		frame[i] = byte(i % 251)
	}
	return frame
}

func (f *sdrDecodeFake) run(_ context.Context, args []string) ([]byte, error) {
	f.calls++
	switch {
	case slices.Contains(args, "lavfi"):
		return []byte("encoded sample"), f.sampleErr
	case !slices.Contains(args, "-hwaccel"):
		return sdrDecodePattern(), f.softwareErr
	}
	f.deviceArgv = args
	if sample := args[slices.Index(args, "-i")+1]; !fileExists(sample) {
		return nil, errors.New("sample missing")
	}
	if f.device == nil {
		return sdrDecodePattern(), f.deviceErr
	}
	return f.device, f.deviceErr
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// TestSDRDeviceDecodeProbeRunsTheProductionArgv: a matching frame certifies,
// and the device leg is the production input and graph over the real sample.
func TestSDRDeviceDecodeProbeRunsTheProductionArgv(t *testing.T) {
	near := sdrDecodePattern()
	for i := range near {
		near[i] += 2 // a different scaler, not a different picture
	}
	for _, accel := range []HWAccel{HWAccelVideoToolbox, HWAccelVAAPI, HWAccelQSV, HWAccelNVENC} {
		fake := &sdrDecodeFake{device: near}
		if got := probeSDRDeviceDecode(context.Background(), accel, "hevc", fake.run); got != HWAccelWorking {
			t.Fatalf("%s probe = %q, want working", accel, got)
		}
		r := sdrDecodeProbeRendition(accel, "hevc")
		input := r.sdrDeviceDecodeInputArgs()
		if !slices.Equal(fake.deviceArgv[4:4+len(input)], input) {
			t.Fatalf("%s device leg = %v, want production input %v", accel, fake.deviceArgv, input)
		}
		if fake.deviceArgv[slices.Index(fake.deviceArgv, "-f")+1] != "hevc" {
			t.Fatalf("%s device leg = %v, want the hevc demuxer", accel, fake.deviceArgv)
		}
		graph := fake.deviceArgv[slices.Index(fake.deviceArgv, "-vf")+1]
		if want := strings.Join(r.sdrDeviceDecodeFilters(), ",") + ",hwdownload,format=nv12,"; !strings.HasPrefix(graph, want) {
			t.Fatalf("%s device graph = %q, want prefix %q", accel, graph, want)
		}
	}
}

// TestSDRDeviceDecodeProbeFailsClosed: a device leg that errors, hangs or
// returns a wrong picture records configured-but-failed; a run that measured
// nothing records unavailable. Neither certifies.
func TestSDRDeviceDecodeProbeFailsClosed(t *testing.T) {
	blank := make([]byte, toneMapProbeFrameBytes)
	cases := map[string]struct {
		fake *sdrDecodeFake
		want HWAccelStatus
	}{
		"decode errors":        {&sdrDecodeFake{deviceErr: errors.New("exit status 234")}, HWAccelConfiguredFailed},
		"decode hangs":         {&sdrDecodeFake{deviceErr: context.DeadlineExceeded}, HWAccelConfiguredFailed},
		"blank picture":        {&sdrDecodeFake{device: blank}, HWAccelConfiguredFailed},
		"short frame":          {&sdrDecodeFake{device: blank[:10]}, HWAccelConfiguredFailed},
		"no ffmpeg":            {&sdrDecodeFake{deviceErr: exec.ErrNotFound}, HWAccelUnavailable},
		"sample cannot encode": {&sdrDecodeFake{sampleErr: errors.New("unknown encoder")}, HWAccelUnavailable},
		"software leg fails":   {&sdrDecodeFake{softwareErr: errors.New("exit status 1")}, HWAccelUnavailable},
	}
	for name, tc := range cases {
		if got := probeSDRDeviceDecode(context.Background(), HWAccelVAAPI, "h264", tc.fake.run); got != tc.want {
			t.Fatalf("%s: probe = %q, want %q", name, got, tc.want)
		}
	}
	for _, class := range [][2]string{{"mpeg2video", string(HWAccelVAAPI)}, {"hevc", string(HWAccelAMF)}, {"hevc", ""}} {
		fake := &sdrDecodeFake{}
		if got := probeSDRDeviceDecode(context.Background(), HWAccel(class[1]), class[0], fake.run); got != HWAccelUnavailable || fake.calls != 0 {
			t.Fatalf("%v: probe = %q after %d runs, want unavailable without running", class, got, fake.calls)
		}
	}
}

// TestSDRDeviceDecodeFailedVerdictFallsBackToSoftware: once the probe records
// configured-but-failed for a class, renditions of that class decode in
// software, and a working verdict for another class does not leak into it.
func TestSDRDeviceDecodeFailedVerdictFallsBackToSoftware(t *testing.T) {
	ctx := context.Background()
	identity, err := currentFFmpegIdentityKey(ctx)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	failed := probeSDRDeviceDecode(ctx, HWAccelVideoToolbox, "hevc", (&sdrDecodeFake{deviceErr: errors.New("exit status 234")}).run)
	if failed != HWAccelConfiguredFailed {
		t.Fatalf("probe = %q, want configured-but-failed", failed)
	}
	seed := map[string]HWAccelStatus{"hevc": failed, "h264": HWAccelWorking}
	for codec, status := range seed {
		key := sdrDecodeKey{backend: HWAccelVideoToolbox, codec: codec, identity: identity}
		sdrDeviceDecodeMu.Lock()
		previous, had := sdrDeviceDecodeVerdicts[key]
		sdrDeviceDecodeVerdicts[key] = &sharedResolution[HWAccelStatus]{resolve: func() (HWAccelStatus, error) { return status, nil }}
		sdrDeviceDecodeMu.Unlock()
		t.Cleanup(func() {
			sdrDeviceDecodeMu.Lock()
			defer sdrDeviceDecodeMu.Unlock()
			if had {
				sdrDeviceDecodeVerdicts[key] = previous
			} else {
				delete(sdrDeviceDecodeVerdicts, key)
			}
		})
	}

	hevc := sdrDecodeRendition(HWAccelVideoToolbox, "hevc")
	if selectRenditionSDRDeviceDecode(ctx, hevc) {
		t.Fatal("a configured-but-failed class selected device decode")
	}
	if got := sdrDeviceDecodeCapabilityFor(ctx, HWAccelVideoToolbox, "hevc"); got != HWAccelConfiguredFailed {
		t.Fatalf("recorded verdict = %q, want configured-but-failed", got)
	}
	fallback := hevc.withSDRDeviceDecode(selectRenditionSDRDeviceDecode(ctx, hevc))
	if !slices.Equal(hlsArgs("/m/in.mkv", "/t", fallback), hlsArgs("/m/in.mkv", "/t", hevc)) {
		t.Fatal("a failed class did not keep the software-decode argv")
	}
	if !selectRenditionSDRDeviceDecode(ctx, sdrDecodeRendition(HWAccelVideoToolbox, "h264")) {
		t.Fatal("a working class did not select device decode")
	}
}

func TestHEVCProbeUsesPixelFormatForMissingDepth(t *testing.T) {
	probe, err := parseProbe([]byte(`{"streams":[
 {"codec_type":"video","codec_name":"hevc","profile":"Main 10","pix_fmt":"yuv420p10le"},
 {"codec_type":"video","codec_name":"hevc","profile":"Main 10","pix_fmt":"yuv420p"},
 {"codec_type":"video","codec_name":"hevc","profile":"Main 10","pix_fmt":"yuv420p10le","bits_per_raw_sample":"8"},
 {"codec_type":"video","codec_name":"hevc","profile":"Main 4:2:2 10","pix_fmt":"yuv422p10le"}
 ]}`), "sample.mkv")
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, stream := range probe.Streams {
		got = append(got, stream.BitDepth)
	}
	if !slices.Equal(got, []int{10, 0, 8, 0}) {
		t.Fatalf("depths %v", got)
	}
}

func TestDeviceDecodeDepthProbeOnlyForEligibleHardware(t *testing.T) {
	var runner Runner
	r := deviceDecodeRendition(HWAccelQSV)
	r.SourceVideoBitDepth = 0
	if runner.NeedsVideoDepthProbe(r) {
		t.Fatal("software host requested depth probe")
	}
	runner.SetHardwareAccel(HWAccelQSV, true)
	if !runner.NeedsVideoDepthProbe(r) {
		t.Fatal("missing depth was not checked")
	}
	if runner.NeedsVideoDepthProbe(r.WithEncodePolicy(EncodePolicy{SoftwareOnly: true})) {
		t.Fatal("software-only policy requested depth probe")
	}
	r.SourceVideoProfile = "Main"
	if runner.NeedsVideoDepthProbe(r) {
		t.Fatal("ineligible profile requested depth probe")
	}
}
