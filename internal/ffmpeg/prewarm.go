package ffmpeg

import (
	"context"
)

type prewarmHooks struct {
	identityKey    func(context.Context) (string, error)
	probeDevice    func(context.Context, DeviceDecodeOptions) ToneMapProbe
	probeToneMap   func(context.Context, ToneMapOptions) ToneMapProbe
	probeSDRDecode func(context.Context, HWAccel, string) HWAccelStatus
	onDone         func()
}

var defaultPrewarmHooks = prewarmHooks{
	identityKey:    currentFFmpegIdentityKey,
	probeDevice:    ProbeDeviceDecode,
	probeToneMap:   ProbeToneMap,
	probeSDRDecode: ProbeSDRDeviceDecode,
}

// PrewarmHardwareProbes populates the in-memory tone-map and device-decode
// capability caches asynchronously after startup so the first live playback
// request does not pay cold-start probe latency. All probes run under ctx so a
// server shutdown cancels any in-flight subprocesses cleanly.
func PrewarmHardwareProbes(ctx context.Context, hw HardwareEncode, policy EncodePolicy) {
	if !ToneMapEnabled() || policy.SoftwareOnly || hw.Accel == "" {
		return
	}
	// Snapshot hooks before launching the goroutine so tests restoring
	// defaultPrewarmHooks in t.Cleanup never race with background probes.
	hooks := defaultPrewarmHooks
	go func() {
		if hooks.onDone != nil {
			defer hooks.onDone()
		}
		if ctx.Err() != nil {
			return
		}
		identity, err := hooks.identityKey(ctx)
		if err != nil || ctx.Err() != nil {
			return
		}
		if hw.Accel == HWAccelVAAPI || hw.Accel == HWAccelQSV {
			prewarmDeviceDecode(ctx, hooks.probeDevice, hw.Accel, TransferClassPQ, identity)
			prewarmDeviceDecode(ctx, hooks.probeDevice, hw.Accel, TransferClassHLG, identity)
		}
		prewarmToneMap(ctx, hooks.probeToneMap, hw.Accel, TransferClassPQ, identity)
		prewarmToneMap(ctx, hooks.probeToneMap, hw.Accel, TransferClassHLG, identity)
		prewarmSDRDecode(ctx, hooks.probeSDRDecode, hw.Accel, "h264", identity)
		prewarmSDRDecode(ctx, hooks.probeSDRDecode, hw.Accel, "hevc", identity)
		prewarmSDRDecode(ctx, hooks.probeSDRDecode, hw.Accel, "av1", identity)
	}()
}

func prewarmDeviceDecode(
	ctx context.Context,
	probe func(context.Context, DeviceDecodeOptions) ToneMapProbe,
	backend HWAccel,
	class TransferClass,
	identity string,
) {
	if ctx.Err() != nil {
		return
	}
	verdict := probe(ctx, DeviceDecodeOptions{
		ToneMapOptions: ToneMapOptions{Backend: backend, Class: class},
	})
	if ctx.Err() != nil {
		return
	}
	key := toneMapVerdictKey{backend: backend, class: class, identity: identity}
	deviceDecodeVerdictMu.Lock()
	entry, cached := deviceDecodeVerdicts[key]
	if !cached {
		entry = &toneMapVerdictEntry{}
		deviceDecodeVerdicts[key] = entry
	}
	deviceDecodeVerdictMu.Unlock()
	_, _ = entry.wait(ctx, func() (ToneMapProbe, error) { return verdict, nil })
}

func prewarmToneMap(
	ctx context.Context,
	probe func(context.Context, ToneMapOptions) ToneMapProbe,
	backend HWAccel,
	class TransferClass,
	identity string,
) {
	if ctx.Err() != nil {
		return
	}
	verdict := probe(ctx, ToneMapOptions{Backend: backend, Class: class})
	if ctx.Err() != nil {
		return
	}
	entry := toneMapVerdictEntryFor(toneMapVerdictKey{backend: backend, class: class, identity: identity})
	_, _ = entry.wait(ctx, func() (ToneMapProbe, error) { return verdict, nil })
}

func prewarmSDRDecode(
	ctx context.Context,
	probe func(context.Context, HWAccel, string) HWAccelStatus,
	backend HWAccel,
	codec, identity string,
) {
	if ctx.Err() != nil {
		return
	}
	status := probe(ctx, backend, codec)
	if ctx.Err() != nil {
		return
	}
	entry := sdrDecodeVerdictEntry(sdrDecodeKey{backend: backend, codec: codec, identity: identity})
	_, _ = entry.wait(ctx, func() (HWAccelStatus, error) { return status, nil })
}
