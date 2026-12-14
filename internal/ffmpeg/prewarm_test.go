package ffmpeg

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestEncodeThreadsForCPU(t *testing.T) {
	cases := []struct {
		cpus int
		hw   HWAccel
		want string
	}{
		{0, "", "1"},
		{1, "", "1"},
		{2, "", "2"},
		{4, "", "4"},
		{8, "", "4"},
		{16, "", "8"},
		{32, "", "8"},
		{1, HWAccelVideoToolbox, "1"},
		{2, HWAccelVideoToolbox, "1"},
		{4, HWAccelVideoToolbox, "2"},
		{8, HWAccelNVENC, "4"},
		{16, HWAccelVAAPI, "4"},
	}
	for _, tc := range cases {
		if got := encodeThreadsForCPU(tc.hw, tc.cpus); got != tc.want {
			t.Errorf("encodeThreadsForCPU(%q, %d) = %q, want %q", tc.hw, tc.cpus, got, tc.want)
		}
	}
}

func TestPrewarmHardwareProbesIncludesHLG(t *testing.T) {
	orig := defaultPrewarmHooks
	t.Cleanup(func() {
		defaultPrewarmHooks = orig
	})

	var mu sync.Mutex
	var deviceClasses []TransferClass
	var toneClasses []TransferClass
	var sdrCodecs []string
	done := make(chan struct{})

	defaultPrewarmHooks = prewarmHooks{
		identityKey: func(context.Context) (string, error) {
			return "test-prewarm-identity", nil
		},
		probeDevice: func(_ context.Context, opts DeviceDecodeOptions) ToneMapProbe {
			mu.Lock()
			deviceClasses = append(deviceClasses, opts.Class)
			mu.Unlock()
			return ToneMapProbe{Status: ToneMapWorking}
		},
		probeToneMap: func(_ context.Context, opts ToneMapOptions) ToneMapProbe {
			mu.Lock()
			toneClasses = append(toneClasses, opts.Class)
			mu.Unlock()
			return ToneMapProbe{Status: ToneMapWorking}
		},
		probeSDRDecode: func(_ context.Context, _ HWAccel, codec string) HWAccelStatus {
			mu.Lock()
			sdrCodecs = append(sdrCodecs, codec)
			mu.Unlock()
			return HWAccelWorking
		},
		onDone: func() {
			close(done)
		},
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	PrewarmHardwareProbes(ctx, HardwareEncode{Accel: HWAccelVAAPI}, EncodePolicy{})

	select {
	case <-done:
	case <-ctx.Done():
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("timed out waiting for prewarm probes: device=%v tone=%v sdr=%v", deviceClasses, toneClasses, sdrCodecs)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(deviceClasses, TransferClassPQ) || !slices.Contains(deviceClasses, TransferClassHLG) {
		t.Fatalf("device decode prewarm classes = %v, want PQ and HLG", deviceClasses)
	}
	if !slices.Contains(toneClasses, TransferClassPQ) || !slices.Contains(toneClasses, TransferClassHLG) {
		t.Fatalf("tone-map prewarm classes = %v, want PQ and HLG", toneClasses)
	}
	for _, codec := range []string{"h264", "hevc", "av1"} {
		if !slices.Contains(sdrCodecs, codec) {
			t.Fatalf("sdr decode prewarm codecs = %v, want %q", sdrCodecs, codec)
		}
	}
}
