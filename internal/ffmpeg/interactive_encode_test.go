package ffmpeg

import (
	"slices"
	"strings"
	"testing"
)

func validInteractiveProfile() InteractiveEncodeProfile {
	return InteractiveEncodeProfile{
		Width: 1280, Height: 720, FPS: 60,
		VideoKbps: 8000, AudioKbps: 128, OpusFrameMS: 10,
		CaptureFormat: InteractiveCaptureSDRBT709Limited8Bit,
	}
}

func TestInteractiveEncodeProfileBounds(t *testing.T) {
	base := validInteractiveProfile()
	cases := map[string]InteractiveEncodeProfile{
		"width low":        withInteractive(base, func(p *InteractiveEncodeProfile) { p.Width = 638 }),
		"width high":       withInteractive(base, func(p *InteractiveEncodeProfile) { p.Width = 1922 }),
		"width odd":        withInteractive(base, func(p *InteractiveEncodeProfile) { p.Width = 1279 }),
		"height low":       withInteractive(base, func(p *InteractiveEncodeProfile) { p.Height = 358 }),
		"height high":      withInteractive(base, func(p *InteractiveEncodeProfile) { p.Height = 1082 }),
		"height odd":       withInteractive(base, func(p *InteractiveEncodeProfile) { p.Height = 719 }),
		"fps":              withInteractive(base, func(p *InteractiveEncodeProfile) { p.FPS = 120 }),
		"video low":        withInteractive(base, func(p *InteractiveEncodeProfile) { p.VideoKbps = 499 }),
		"video high":       withInteractive(base, func(p *InteractiveEncodeProfile) { p.VideoKbps = 20001 }),
		"audio low":        withInteractive(base, func(p *InteractiveEncodeProfile) { p.AudioKbps = 31 }),
		"audio high":       withInteractive(base, func(p *InteractiveEncodeProfile) { p.AudioKbps = 257 }),
		"Opus frame short": withInteractive(base, func(p *InteractiveEncodeProfile) { p.OpusFrameMS = 2 }),
		"Opus frame long":  withInteractive(base, func(p *InteractiveEncodeProfile) { p.OpusFrameMS = 20 }),
		"capture omitted":  withInteractive(base, func(p *InteractiveEncodeProfile) { p.CaptureFormat = "" }),
		"capture HDR":      withInteractive(base, func(p *InteractiveEncodeProfile) { p.CaptureFormat = "hdr-bt2020-10bit" }),
	}
	for name, profile := range cases {
		t.Run(name, func(t *testing.T) {
			plan, err := New().PlanInteractiveEncode(profile)
			if err == nil {
				t.Fatalf("PlanInteractiveEncode(%+v) = %+v, want error", profile, plan)
			}
			if plan.VideoEncoder() != "" || len(plan.PreInputArgs()) != 0 || len(plan.VideoArgs()) != 0 || len(plan.AudioArgs()) != 0 {
				t.Fatalf("refusal returned partial plan: %+v", plan)
			}
		})
	}
	for _, profile := range []InteractiveEncodeProfile{
		{Width: 640, Height: 360, FPS: 30, VideoKbps: 500, AudioKbps: 32, OpusFrameMS: 5, CaptureFormat: InteractiveCaptureSDRBT709Limited8Bit},
		{Width: 1920, Height: 1080, FPS: 60, VideoKbps: 20000, AudioKbps: 256, OpusFrameMS: 10, CaptureFormat: InteractiveCaptureSDRBT709Limited8Bit},
	} {
		if _, err := New().PlanInteractiveEncode(profile); err != nil {
			t.Errorf("boundary profile %+v: %v", profile, err)
		}
	}
}

func TestInteractiveEncodeSoftwarePlanIsTransportFree(t *testing.T) {
	profile := validInteractiveProfile()
	plan, err := New().PlanInteractiveEncode(profile)
	if err != nil {
		t.Fatal(err)
	}
	if plan.VideoEncoder() != "libx264" || plan.Hardware() {
		t.Fatalf("software plan encoder = %q hardware=%t", plan.VideoEncoder(), plan.Hardware())
	}
	wantVideo := append([]string{
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-tune", "zerolatency",
		"-pix_fmt", "yuv420p",
		"-x264-params", "bframes=0:rc-lookahead=0:sync-lookahead=0:keyint=60:min-keyint=60:scenecut=0",
	}, interactiveGoldenVideoTail()...)
	assertInteractiveGolden(t, plan, interactiveGoldenPreInput(), wantVideo, interactiveGoldenAudio())
	x264 := interactiveArgValue(t, plan.VideoArgs(), "-x264-params")
	for _, required := range []string{"bframes=0", "rc-lookahead=0", "sync-lookahead=0", "keyint=60", "min-keyint=60", "scenecut=0"} {
		if !strings.Contains(x264, required) {
			t.Errorf("x264 params %q lack %q", x264, required)
		}
	}
	assertInteractivePlanHasNoOutput(t, plan)
	if plan.Profile() != profile {
		t.Fatalf("plan profile = %+v, want %+v", plan.Profile(), profile)
	}
	if slices.Contains(plan.VideoArgs(), "-s:v") || slices.Contains(plan.VideoArgs(), "-r") {
		t.Fatalf("plan inserts a scaler/frame-rate converter: %v", plan.VideoArgs())
	}
}

func TestInteractiveEncodeUsesOnlyReviewedVerifiedHardware(t *testing.T) {
	const renderNode = "/dev/dri/renderD199"
	useRenderNode(t, renderNode)
	profile := validInteractiveProfile()
	cases := []struct {
		accel    HWAccel
		encoder  string
		preInput []string
		prefix   []string
	}{
		{
			accel: HWAccelNVENC, encoder: "h264_nvenc", preInput: interactiveGoldenPreInput(),
			prefix: []string{"-c:v", "h264_nvenc", "-preset", "p1", "-tune", "ull", "-rc", "cbr", "-zerolatency", "1", "-delay", "0", "-rc-lookahead", "0", "-forced-idr", "1"},
		},
		{
			accel: HWAccelQSV, encoder: "h264_qsv",
			preInput: []string{"-nostdin", "-fflags", "nobuffer", "-max_delay", "0", "-init_hw_device", "qsv=bfqsv:hw,child_device=" + renderNode, "-thread_queue_size", "1"},
			prefix:   []string{"-c:v", "h264_qsv", "-vf", "format=nv12", "-preset", "veryfast", "-look_ahead", "0", "-low_delay_brc", "1", "-async_depth", "1", "-forced_idr", "1"},
		},
		{
			accel: HWAccelVAAPI, encoder: "h264_vaapi",
			preInput: []string{"-nostdin", "-fflags", "nobuffer", "-max_delay", "0", "-vaapi_device", renderNode, "-thread_queue_size", "1"},
			prefix:   []string{"-c:v", "h264_vaapi", "-vf", "format=nv12,hwupload", "-rc_mode", "CBR", "-async_depth", "1"},
		},
		{
			accel: HWAccelVideoToolbox, encoder: "h264_videotoolbox", preInput: interactiveGoldenPreInput(),
			prefix: []string{"-c:v", "h264_videotoolbox", "-realtime", "1", "-prio_speed", "1", "-constant_bit_rate", "1"},
		},
		{
			accel: HWAccelAMF, encoder: "h264_amf", preInput: interactiveGoldenPreInput(),
			prefix: []string{"-c:v", "h264_amf", "-vf", "format=nv12", "-usage", "ultralowlatency", "-quality", "speed", "-rc", "cbr", "-preanalysis", "0", "-forced_idr", "1"},
		},
	}
	for _, tc := range cases {
		t.Run(string(tc.accel), func(t *testing.T) {
			runner := New()
			runner.hwAccel = tc.accel
			runner.interactiveHW = HardwareEncode{Accel: tc.accel}
			plan, err := runner.PlanInteractiveEncode(profile)
			if err != nil {
				t.Fatal(err)
			}
			if !plan.Hardware() || plan.VideoEncoder() != tc.encoder {
				t.Fatalf("plan encoder = %q hardware=%t, want %q hardware", plan.VideoEncoder(), plan.Hardware(), tc.encoder)
			}
			wantVideo := append(slices.Clone(tc.prefix), interactiveGoldenVideoTail()...)
			assertInteractiveGolden(t, plan, tc.preInput, wantVideo, interactiveGoldenAudio())
			assertInteractivePlanHasNoOutput(t, plan)
		})
	}
}

func TestInteractiveEncodeHonorsSoftwareOnlyAndPlanIsImmutable(t *testing.T) {
	runner := New()
	runner.hwAccel = HWAccelNVENC
	runner.interactiveHW = HardwareEncode{Accel: HWAccelNVENC}
	runner.SetEncodePolicy(EncodePolicy{SoftwareOnly: true, Quality: QualityHigh})
	plan, err := runner.PlanInteractiveEncode(validInteractiveProfile())
	if err != nil {
		t.Fatal(err)
	}
	if plan.VideoEncoder() != "libx264" || plan.Hardware() {
		t.Fatalf("software-only plan = encoder %q hardware=%t", plan.VideoEncoder(), plan.Hardware())
	}
	video := plan.VideoArgs()
	video[0] = "mutated"
	if plan.VideoArgs()[0] == "mutated" {
		t.Fatal("VideoArgs exposes mutable plan storage")
	}
	ordinary := runner.hardwareRendition(Rendition{Height: 720, VideoKbps: 8000})
	if slices.Contains(ordinary.videoArgs(), "zerolatency") || slices.Contains(ordinary.videoArgs(), "ull") {
		t.Fatalf("interactive tuning leaked into ordinary rendition: %v", ordinary.videoArgs())
	}
}

func TestInteractiveEncodeLowPowerAndUnknownAcceleratorPolicy(t *testing.T) {
	profile := validInteractiveProfile()
	qsv := New()
	qsv.hwAccel = HWAccelQSV
	qsv.hwLowPower = true
	qsv.interactiveHW = HardwareEncode{Accel: HWAccelQSV, LowPower: true}
	plan, err := qsv.PlanInteractiveEncode(profile)
	if err != nil {
		t.Fatal(err)
	}
	if got := interactiveArgValue(t, plan.VideoArgs(), "-low_power"); got != "1" {
		t.Errorf("QSV low_power = %q, want 1", got)
	}
	if !slices.Contains(plan.PreInputArgs(), "-init_hw_device") {
		t.Errorf("QSV plan lacks verified device initialization: %v", plan.PreInputArgs())
	}

	unknown := New()
	unknown.hwAccel = HWAccel("unreviewed")
	unknown.interactiveHW = HardwareEncode{Accel: HWAccel("unreviewed")}
	fallback, err := unknown.PlanInteractiveEncode(profile)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.VideoEncoder() != "libx264" || fallback.Hardware() {
		t.Fatalf("unreviewed accelerator plan = encoder %q hardware=%t", fallback.VideoEncoder(), fallback.Hardware())
	}
}

func TestInteractiveEncodeOrdinaryHardwareProbeIsInsufficient(t *testing.T) {
	runner := New()
	runner.hwAccel = HWAccelNVENC

	plan, err := runner.PlanInteractiveEncode(validInteractiveProfile())
	if err != nil {
		t.Fatal(err)
	}
	if plan.VideoEncoder() != "libx264" || plan.Hardware() {
		t.Fatalf("ordinary-only probe selected encoder %q hardware=%t", plan.VideoEncoder(), plan.Hardware())
	}
	assertInteractiveGolden(t, plan, interactiveGoldenPreInput(), append([]string{
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-tune", "zerolatency",
		"-pix_fmt", "yuv420p",
		"-x264-params", "bframes=0:rc-lookahead=0:sync-lookahead=0:keyint=60:min-keyint=60:scenecut=0",
	}, interactiveGoldenVideoTail()...), interactiveGoldenAudio())
}

func TestInteractiveEncodeRecipeVerdictMustMatchOrdinaryProbe(t *testing.T) {
	for name, configure := range map[string]func(*Runner){
		"accelerator": func(r *Runner) {
			r.hwAccel = HWAccelQSV
			r.interactiveHW = HardwareEncode{Accel: HWAccelNVENC}
		},
		"low-power mode": func(r *Runner) {
			r.hwAccel = HWAccelQSV
			r.hwLowPower = true
			r.interactiveHW = HardwareEncode{Accel: HWAccelQSV, LowPower: false}
		},
	} {
		t.Run(name, func(t *testing.T) {
			runner := New()
			configure(runner)
			plan, err := runner.PlanInteractiveEncode(validInteractiveProfile())
			if err != nil {
				t.Fatal(err)
			}
			if plan.VideoEncoder() != "libx264" || plan.Hardware() {
				t.Fatalf("mismatched verdict selected encoder %q hardware=%t", plan.VideoEncoder(), plan.Hardware())
			}
			assertInteractivePlanHasNoOutput(t, plan)
		})
	}
}

func interactiveGoldenPreInput() []string {
	return []string{"-nostdin", "-fflags", "nobuffer", "-max_delay", "0", "-thread_queue_size", "1"}
}

func interactiveGoldenVideoTail() []string {
	return []string{
		"-fps_mode", "passthrough",
		"-flags", "low_delay",
		"-profile:v", "high",
		"-level:v", "4.2",
		"-color_primaries", "bt709",
		"-color_trc", "bt709",
		"-colorspace", "bt709",
		"-color_range", "tv",
		"-g", "60",
		"-keyint_min", "60",
		"-sc_threshold", "0",
		"-bf", "0",
		"-b:v", "8000k",
		"-maxrate", "8000k",
		"-bufsize", "134k",
	}
}

func interactiveGoldenAudio() []string {
	return []string{
		"-c:a", "libopus",
		"-ar", "48000",
		"-ac", "2",
		"-b:a", "128k",
		"-application", "lowdelay",
		"-frame_duration", "10",
		"-vbr", "constrained",
		"-compression_level", "5",
	}
}

func assertInteractiveGolden(t *testing.T, plan InteractiveEncodePlan, preInput, video, audio []string) {
	t.Helper()
	for name, gotWant := range map[string][2][]string{
		"pre-input": {plan.PreInputArgs(), preInput},
		"video":     {plan.VideoArgs(), video},
		"audio":     {plan.AudioArgs(), audio},
	} {
		if got, want := gotWant[0], gotWant[1]; !slices.Equal(got, want) {
			t.Errorf("%s argv:\n got %q\nwant %q", name, got, want)
		}
	}
}

func withInteractive(profile InteractiveEncodeProfile, mutate func(*InteractiveEncodeProfile)) InteractiveEncodeProfile {
	mutate(&profile)
	return profile
}

func interactiveArgValue(t *testing.T, args []string, flag string) string {
	t.Helper()
	index := slices.Index(args, flag)
	if index < 0 || index+1 >= len(args) {
		t.Errorf("args lack %s value: %v", flag, args)
		return ""
	}
	return args[index+1]
}

func assertInteractivePlanHasNoOutput(t *testing.T, plan InteractiveEncodePlan) {
	t.Helper()
	preInput := plan.PreInputArgs()
	video := plan.VideoArgs()
	audio := plan.AudioArgs()
	all := append(append(slices.Clone(preInput), video...), audio...)
	for _, token := range all {
		switch token {
		case "-i", "-f", "-y", "-map", "-movflags", "-hls_time", "-segment_time", "-segment_format", "-dash_segment_type", "-":
			t.Errorf("interactive plan contains output token %q: %v", token, all)
		}
		lower := strings.ToLower(token)
		if strings.Contains(token, "://") || strings.HasPrefix(lower, "file:") || strings.HasPrefix(lower, "pipe:") || strings.Contains(lower, "cmaf") || strings.Contains(lower, "hls") {
			t.Errorf("interactive plan contains output/transport value %q: %v", token, all)
		}
	}
	for _, token := range append(slices.Clone(video), audio...) {
		if strings.HasPrefix(token, "/") || strings.HasPrefix(token, "./") || strings.HasPrefix(token, "../") || strings.Contains(token, `\`) {
			t.Errorf("interactive codec argv contains path-like value %q", token)
		}
	}
}
