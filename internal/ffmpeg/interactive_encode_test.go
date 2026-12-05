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
		{Width: 640, Height: 360, FPS: 30, VideoKbps: 500, AudioKbps: 32, OpusFrameMS: 5},
		{Width: 1920, Height: 1080, FPS: 60, VideoKbps: 20000, AudioKbps: 256, OpusFrameMS: 10},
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
	assertArgPairs(t, plan.PreInputArgs(), [][2]string{{"-fflags", "nobuffer"}, {"-max_delay", "0"}, {"-thread_queue_size", "1"}})
	assertArgPairs(t, plan.VideoArgs(), [][2]string{
		{"-c:v", "libx264"}, {"-preset", "veryfast"}, {"-tune", "zerolatency"},
		{"-pix_fmt", "yuv420p"}, {"-flags", "low_delay"},
		{"-fps_mode", "passthrough"},
		{"-g", "60"}, {"-keyint_min", "60"}, {"-bf", "0"},
		{"-b:v", "8000k"}, {"-maxrate", "8000k"}, {"-bufsize", "134k"},
	})
	x264 := interactiveArgValue(t, plan.VideoArgs(), "-x264-params")
	for _, required := range []string{"bframes=0", "rc-lookahead=0", "sync-lookahead=0", "keyint=60", "min-keyint=60", "scenecut=0"} {
		if !strings.Contains(x264, required) {
			t.Errorf("x264 params %q lack %q", x264, required)
		}
	}
	assertArgPairs(t, plan.AudioArgs(), [][2]string{
		{"-c:a", "libopus"}, {"-ar", "48000"}, {"-ac", "2"}, {"-b:a", "128k"},
		{"-application", "lowdelay"}, {"-frame_duration", "10"}, {"-vbr", "constrained"},
	})
	assertInteractivePlanHasNoOutput(t, plan)
	if plan.Profile() != profile {
		t.Fatalf("plan profile = %+v, want %+v", plan.Profile(), profile)
	}
	if slices.Contains(plan.VideoArgs(), "-s:v") || slices.Contains(plan.VideoArgs(), "-r") {
		t.Fatalf("plan inserts a scaler/frame-rate converter: %v", plan.VideoArgs())
	}
}

func TestInteractiveEncodeUsesOnlyReviewedVerifiedHardware(t *testing.T) {
	profile := validInteractiveProfile()
	cases := []struct {
		accel    HWAccel
		encoder  string
		required [][2]string
	}{
		{HWAccelNVENC, "h264_nvenc", [][2]string{{"-tune", "ull"}, {"-rc-lookahead", "0"}, {"-delay", "0"}}},
		{HWAccelQSV, "h264_qsv", [][2]string{{"-look_ahead", "0"}, {"-async_depth", "1"}}},
		{HWAccelVAAPI, "h264_vaapi", [][2]string{{"-rc_mode", "CBR"}, {"-async_depth", "1"}}},
		{HWAccelVideoToolbox, "h264_videotoolbox", [][2]string{{"-realtime", "1"}, {"-prio_speed", "1"}}},
		{HWAccelAMF, "h264_amf", [][2]string{{"-usage", "ultralowlatency"}, {"-preanalysis", "0"}}},
	}
	for _, tc := range cases {
		t.Run(string(tc.accel), func(t *testing.T) {
			runner := New()
			runner.hwAccel = tc.accel
			plan, err := runner.PlanInteractiveEncode(profile)
			if err != nil {
				t.Fatal(err)
			}
			if !plan.Hardware() || plan.VideoEncoder() != tc.encoder {
				t.Fatalf("plan encoder = %q hardware=%t, want %q hardware", plan.VideoEncoder(), plan.Hardware(), tc.encoder)
			}
			assertArgPairs(t, plan.VideoArgs(), tc.required)
			for _, forbidden := range []string{"-rc-lookahead 20", "-preanalysis 1", "-bf 1", "-bf 2", "-bf 3"} {
				if strings.Contains(strings.Join(plan.VideoArgs(), " "), forbidden) {
					t.Errorf("plan contains buffered option %q: %v", forbidden, plan.VideoArgs())
				}
			}
			assertInteractivePlanHasNoOutput(t, plan)
		})
	}
}

func TestInteractiveEncodeHonorsSoftwareOnlyAndPlanIsImmutable(t *testing.T) {
	runner := New()
	runner.hwAccel = HWAccelNVENC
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
	fallback, err := unknown.PlanInteractiveEncode(profile)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.VideoEncoder() != "libx264" || fallback.Hardware() {
		t.Fatalf("unreviewed accelerator plan = encoder %q hardware=%t", fallback.VideoEncoder(), fallback.Hardware())
	}
}

func withInteractive(profile InteractiveEncodeProfile, mutate func(*InteractiveEncodeProfile)) InteractiveEncodeProfile {
	mutate(&profile)
	return profile
}

func assertArgPairs(t *testing.T, args []string, pairs [][2]string) {
	t.Helper()
	for _, pair := range pairs {
		if got := interactiveArgValue(t, args, pair[0]); got != pair[1] {
			t.Errorf("%s = %q, want %q in %v", pair[0], got, pair[1], args)
		}
	}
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
	all := append(append(plan.PreInputArgs(), plan.VideoArgs()...), plan.AudioArgs()...)
	for _, token := range all {
		switch token {
		case "-f", "-y", "-movflags", "-hls_time", "-segment_time", "pipe:1":
			t.Errorf("interactive plan contains output token %q: %v", token, all)
		}
		if strings.Contains(token, "://") || strings.Contains(strings.ToLower(token), "cmaf") || strings.Contains(strings.ToLower(token), "hls") {
			t.Errorf("interactive plan contains output/transport value %q: %v", token, all)
		}
	}
}
