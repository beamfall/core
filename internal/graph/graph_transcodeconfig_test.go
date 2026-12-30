package graph

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// recordingCapSetter records the caps the resolver applies live.
type recordingCapSetter struct{ caps []int }

func (r *recordingCapSetter) SetTranscodeCap(limit int) { r.caps = append(r.caps, limit) }

// recordingPolicySetter records the encode policies the resolver applies live.
type recordingPolicySetter struct{ policies []ffmpeg.EncodePolicy }

func (r *recordingPolicySetter) SetEncodePolicy(policy ffmpeg.EncodePolicy) {
	r.policies = append(r.policies, policy)
}

const transcodeResourceSelection = `maxConcurrentTranscodes effectiveMaxConcurrentTranscodes maxConcurrentTranscodesEnvOverride maxConcurrentTranscodesRestartRequired tempDir effectiveTempDir tempDirEnvOverride tempDirRestartRequired toneMapEnabled`

func newTranscodeRuntimeHandler(t *testing.T, st *store.Store, runtime TranscodeRuntime) *Handler {
	t.Helper()
	handler := newConsoleHandler(t, st)
	handler.transcodeRuntime = runtime
	handler.liveTranscodeCap.Store(int64(runtime.StartupCap))
	t.Cleanup(func() { ffmpeg.SetToneMapEnabled(true) })
	openManagerAdminSession(t, st)
	return handler
}

func setTranscodeResources(t *testing.T, handler *Handler, variables string) (TranscodeConfigInfo, []graphError) {
	t.Helper()
	data, errs := post(t, handler,
		`{"query":"mutation T($maxConcurrentTranscodes: Int, $clearMaxConcurrentTranscodes: Boolean, $tempDir: String, $toneMapEnabled: Boolean){ setTranscodeConfig(maxConcurrentTranscodes:$maxConcurrentTranscodes, clearMaxConcurrentTranscodes:$clearMaxConcurrentTranscodes, tempDir:$tempDir, toneMapEnabled:$toneMapEnabled){ `+transcodeResourceSelection+` } }","variables":`+variables+`}`,
		authorizeManager)
	var info TranscodeConfigInfo
	if len(errs) == 0 {
		mustUnmarshal(t, data["setTranscodeConfig"], &info)
	}
	return info, errs
}

func TestTranscodeResourceSettingsPreserveSymlinkParentPath(t *testing.T) {
	st := storetest.Open(t)
	a, b := t.TempDir(), t.TempDir()
	child := filepath.Join(b, "child")
	for _, dir := range []string{child, filepath.Join(a, "scratch"), filepath.Join(b, "scratch")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(a, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	dir := link + "/../scratch"
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{ActiveTempDir: filepath.Join(a, "scratch")})
	variables, err := json.Marshal(map[string]string{"tempDir": dir})
	if err != nil {
		t.Fatal(err)
	}
	info, errs := setTranscodeResources(t, handler, string(variables))
	if len(errs) != 0 || info.TempDir != dir || !info.TempDirRestartRequired {
		t.Errorf("setTranscodeConfig = (%+v, %v), want %q pending restart", info, errs, dir)
	}
	stored, err := st.TranscodeConfig(t.Context())
	if err != nil || stored.TempDir != dir {
		t.Fatalf("stored tempDir = (%q, %v), want %q", stored.TempDir, err, dir)
	}
}

func TestTranscodeResourceSettingsEquivalentScratchNeedsNoRestart(t *testing.T) {
	active, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "scratch")
	if err := os.Symlink(active, alias); err != nil {
		t.Fatal(err)
	}
	activeInfo, err := os.Stat(active)
	if err != nil {
		t.Fatal(err)
	}
	st := storetest.Open(t)
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{ActiveTempDir: active, ActiveTempDirInfo: activeInfo, StartupTempDir: active})
	for _, dir := range []string{active + "/", alias} {
		variables, err := json.Marshal(map[string]string{"tempDir": dir})
		if err != nil {
			t.Fatal(err)
		}
		info, errs := setTranscodeResources(t, handler, string(variables))
		if len(errs) != 0 || info.TempDir != dir || info.EffectiveTempDir != active || info.TempDirRestartRequired {
			t.Errorf("setTranscodeConfig = (%+v, %v), want %q stored and %q active", info, errs, dir, active)
		}
	}
}

func TestTranscodeResourceSettingsCaseOnlyScratchSelection(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(parent, "Scratch")
	if err := os.Mkdir(active, 0o700); err != nil {
		t.Fatal(err)
	}
	activeInfo, err := os.Stat(active)
	if err != nil {
		t.Fatal(err)
	}
	selected := filepath.Join(parent, "scratch")
	wantRestart := false
	if _, err := os.Stat(selected); os.IsNotExist(err) {
		// On a case-sensitive volume the alternate spelling can be a second directory.
		if err := os.Mkdir(selected, 0o700); err != nil {
			t.Fatal(err)
		}
		wantRestart = true
	} else if err != nil {
		t.Fatal(err)
	}
	st := storetest.Open(t)
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{ActiveTempDir: active, ActiveTempDirInfo: activeInfo, StartupTempDir: active})
	variables, err := json.Marshal(map[string]string{"tempDir": selected})
	if err != nil {
		t.Fatal(err)
	}
	info, errs := setTranscodeResources(t, handler, string(variables))
	if len(errs) != 0 || info.TempDir != selected || info.EffectiveTempDir != active || info.TempDirRestartRequired != wantRestart {
		t.Errorf("setTranscodeConfig = (%+v, %v), want %q stored, %q active and restart required = %v", info, errs, selected, active, wantRestart)
	}
}

// TestTranscodeResourceSettingsApplyLiveAndAudit proves the CORE-1970 settings
// round-trip through the wire: the cap and tone-map switch apply live, the temp
// directory reports restart-required, effective values sit beside the stored
// ones, and the mutation is audited like every transcode-config write.
func TestTranscodeResourceSettingsApplyLiveAndAudit(t *testing.T) {
	st := storetest.Open(t)
	setter := &recordingCapSetter{}
	active := t.TempDir()
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{
		CapSetter: setter, StartupCap: 1, AutoCap: 1,
		ActiveTempDir: active,
	})

	data, errs := post(t, handler, `{"query":"query { transcodeConfig { `+transcodeResourceSelection+` } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("transcodeConfig errors = %#v", errs)
	}
	var before TranscodeConfigInfo
	mustUnmarshal(t, data["transcodeConfig"], &before)
	if before.MaxConcurrentTranscodes != 0 || before.EffectiveMaxConcurrentTranscodes != 1 || before.EffectiveTempDir != active ||
		!before.ToneMapEnabled || before.TempDirRestartRequired || before.MaxConcurrentTranscodesRestartRequired {
		t.Fatalf("default transcodeConfig = %#v, want automatic cap 1, active temp dir, tone-map on", before)
	}

	newDir := t.TempDir()
	after, errs := setTranscodeResources(t, handler, `{"maxConcurrentTranscodes":3,"tempDir":"`+newDir+`","toneMapEnabled":false}`)
	if len(errs) != 0 {
		t.Fatalf("setTranscodeConfig errors = %#v", errs)
	}
	if after.MaxConcurrentTranscodes != 3 || after.EffectiveMaxConcurrentTranscodes != 3 || after.MaxConcurrentTranscodesRestartRequired {
		t.Fatalf("cap after write = %#v, want 3 applied live", after)
	}
	if len(setter.caps) != 1 || setter.caps[0] != 3 {
		t.Fatalf("live caps applied = %v, want [3]", setter.caps)
	}
	if after.TempDir != newDir || after.EffectiveTempDir != active || !after.TempDirRestartRequired {
		t.Fatalf("temp dir after write = %#v, want stored %q, active %q, restart required", after, newDir, active)
	}
	if after.ToneMapEnabled || ffmpeg.ToneMapEnabled() {
		t.Fatalf("tone-map after write = %v (live %v), want off live", after.ToneMapEnabled, ffmpeg.ToneMapEnabled())
	}

	cleared, errs := setTranscodeResources(t, handler, `{"clearMaxConcurrentTranscodes":true,"tempDir":"","toneMapEnabled":true}`)
	if len(errs) != 0 {
		t.Fatalf("clear setTranscodeConfig errors = %#v", errs)
	}
	if cleared.MaxConcurrentTranscodes != 0 || cleared.EffectiveMaxConcurrentTranscodes != 1 || cleared.TempDir != "" ||
		cleared.TempDirRestartRequired || !cleared.ToneMapEnabled || !ffmpeg.ToneMapEnabled() {
		t.Fatalf("after clear = %#v, want automatic cap 1, default temp dir, tone-map on", cleared)
	}

	entries, err := st.ActivityEntriesAfter(context.Background(), 0, []string{store.ActivityConfigUpdate}, 0)
	if err != nil {
		t.Fatal(err)
	}
	audited := 0
	for _, entry := range entries {
		if entry.TargetType == "transcode" {
			audited++
		}
	}
	if audited != 2 {
		t.Fatalf("audited transcode writes = %d, want 2", audited)
	}
}

// TestTranscodeResourceSettingsRejectInvalidValues proves a zero, negative or
// fractional cap and a nonexistent, relative or unwritable temp directory are
// client errors that leave the stored settings and the live cap unchanged.
func TestTranscodeResourceSettingsRejectInvalidValues(t *testing.T) {
	st := storetest.Open(t)
	setter := &recordingCapSetter{}
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{CapSetter: setter, StartupCap: 2, AutoCap: 2})

	for _, tc := range []struct{ name, variables, want string }{
		{"zero cap", `{"maxConcurrentTranscodes":0}`, "maxConcurrentTranscodes must be at least 1"},
		{"negative cap", `{"maxConcurrentTranscodes":-1}`, "maxConcurrentTranscodes must be at least 1"},
		{"fractional cap", `{"maxConcurrentTranscodes":1.5}`, "maxConcurrentTranscodes must be a whole number"},
		{"nonexistent temp dir", `{"tempDir":"` + filepath.Join(t.TempDir(), "missing") + `"}`, "tempDir must be an existing, writable directory"},
		{"relative temp dir", `{"tempDir":"scratch"}`, "tempDir must be an absolute path"},
	} {
		if _, errs := setTranscodeResources(t, handler, tc.variables); len(errs) == 0 || !strings.Contains(errs[0].Message, tc.want) {
			t.Fatalf("%s errors = %#v, want %q", tc.name, errs, tc.want)
		}
	}

	if os.Geteuid() != 0 {
		readOnly := t.TempDir()
		if err := os.Chmod(readOnly, 0o500); err != nil { // #nosec G302 -- a read-only test directory
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(readOnly, 0o700) }) // #nosec G302 -- restores the test directory for removal
		if _, errs := setTranscodeResources(t, handler, `{"tempDir":"`+readOnly+`"}`); len(errs) == 0 || !strings.Contains(errs[0].Message, "tempDir must be an existing, writable directory") {
			t.Fatalf("unwritable temp dir errors = %#v, want writability client error", errs)
		}
	}

	cfg, err := st.TranscodeConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxConcurrent != 0 || cfg.TempDir != "" {
		t.Fatalf("stored config after rejected writes = %#v, want untouched", cfg)
	}
	if len(setter.caps) != 0 {
		t.Fatalf("live caps applied after rejected writes = %v, want none", setter.caps)
	}
}

// TestTranscodeResourceSettingsEnvOverride proves an env/flag cap or temp dir
// wins over the stored value: the response flags the override, the live cap is
// not touched, and storing a value is still allowed for when the override goes.
func TestTranscodeResourceSettingsEnvOverride(t *testing.T) {
	st := storetest.Open(t)
	setter := &recordingCapSetter{}
	envDir := t.TempDir()
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{
		CapSetter: setter, StartupCap: 6, AutoCap: 1, EnvCap: 6,
		ActiveTempDir: envDir, EnvTempDir: true,
	})

	stored := t.TempDir()
	info, errs := setTranscodeResources(t, handler, `{"maxConcurrentTranscodes":2,"tempDir":"`+stored+`"}`)
	if len(errs) != 0 {
		t.Fatalf("setTranscodeConfig errors = %#v", errs)
	}
	if !info.MaxConcurrentTranscodesEnvOverride || info.MaxConcurrentTranscodes != 2 || info.EffectiveMaxConcurrentTranscodes != 6 || info.MaxConcurrentTranscodesRestartRequired {
		t.Fatalf("cap under env override = %#v, want stored 2, effective 6, override flagged", info)
	}
	if len(setter.caps) != 0 {
		t.Fatalf("live caps applied under env override = %v, want none", setter.caps)
	}
	if !info.TempDirEnvOverride || info.TempDir != stored || info.EffectiveTempDir != envDir || info.TempDirRestartRequired {
		t.Fatalf("temp dir under env override = %#v, want stored %q, effective %q, override flagged", info, stored, envDir)
	}
}

// TestResolveTranscodeCapPrecedence pins the startup cap precedence the app
// shares with the resolver: env/flag, then stored, then the automatic cap for
// the encoder in use — the software cap when the hardware switch is off.
func TestResolveTranscodeCapPrecedence(t *testing.T) {
	t.Parallel()
	hardware := store.TranscodeConfig{HardwareEnabled: true}
	if got := ResolveTranscodeCap(store.TranscodeConfig{MaxConcurrent: 3}, 5, 1, 2); got != 5 {
		t.Fatalf("env cap = %d, want 5", got)
	}
	if got := ResolveTranscodeCap(store.TranscodeConfig{MaxConcurrent: 3}, 0, 1, 2); got != 3 {
		t.Fatalf("stored cap = %d, want 3", got)
	}
	if got := ResolveTranscodeCap(hardware, 0, 4, 2); got != 4 {
		t.Fatalf("automatic cap with hardware on = %d, want 4", got)
	}
	if got := ResolveTranscodeCap(store.TranscodeConfig{}, 0, 4, 2); got != 2 {
		t.Fatalf("automatic cap with hardware off = %d, want the software cap 2", got)
	}
	if got := ResolveTranscodeCap(store.TranscodeConfig{}, 0, 4, 0); got != 4 {
		t.Fatalf("automatic cap with no software cap = %d, want 4", got)
	}
}

// TestTranscodeEncodePolicyAppliesLive pins CORE-2452: a Console save hands
// the hardware switch, codec and quality to the encoder for new sessions, and
// turning hardware off moves the automatic cap to the software cap.
func TestTranscodeEncodePolicyAppliesLive(t *testing.T) {
	st := storetest.Open(t)
	caps := &recordingCapSetter{}
	policies := &recordingPolicySetter{}
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{
		CapSetter: caps, EncodePolicy: policies, StartupCap: 4, AutoCap: 4, SoftwareAutoCap: 2,
	})

	data, errs := post(t, handler,
		`{"query":"mutation { setTranscodeConfig(hardwareEnabled:false, codec:\"h264\", quality:\"high\"){ hardwareEnabled codec quality effectiveMaxConcurrentTranscodes } }"}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("setTranscodeConfig errors = %#v", errs)
	}
	var info TranscodeConfigInfo
	mustUnmarshal(t, data["setTranscodeConfig"], &info)
	if info.HardwareEnabled || info.Codec != "h264" || info.Quality != "high" || info.EffectiveMaxConcurrentTranscodes != 2 {
		t.Fatalf("after hardware off = %#v, want software, h264, high, software cap 2", info)
	}
	want := ffmpeg.EncodePolicy{SoftwareOnly: true, H264Only: true, Quality: "high"}
	if len(policies.policies) != 1 || policies.policies[0] != want {
		t.Fatalf("applied policies = %#v, want [%#v]", policies.policies, want)
	}

	data, errs = post(t, handler,
		`{"query":"mutation { setTranscodeConfig(hardwareEnabled:true, codec:\"hevc\", quality:\"\"){ hardwareEnabled codec quality effectiveMaxConcurrentTranscodes } }"}`,
		authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("second setTranscodeConfig errors = %#v", errs)
	}
	mustUnmarshal(t, data["setTranscodeConfig"], &info)
	if !info.HardwareEnabled || info.Codec != "" || info.Quality != "" || info.EffectiveMaxConcurrentTranscodes != 4 {
		t.Fatalf("after hardware on = %#v, want hardware, Automatic codec, default quality, cap 4", info)
	}
	if got := policies.policies[len(policies.policies)-1]; got != (ffmpeg.EncodePolicy{}) {
		t.Fatalf("last applied policy = %#v, want the zero (hardware, automatic) policy", got)
	}
}

// TestTranscodeConfigOverlappingSavesApplyInStoredOrder proves overlapping
// saves leave the running transcoder on the stored value: each write and its
// live apply happen under one lock, so an older save cannot apply last.
func TestTranscodeConfigOverlappingSavesApplyInStoredOrder(t *testing.T) {
	st := storetest.Open(t)
	setter := &recordingCapSetter{}
	active := t.TempDir()
	handler := newTranscodeRuntimeHandler(t, st, TranscodeRuntime{
		CapSetter: setter, StartupCap: 1, AutoCap: 1,
		ActiveTempDir: active,
	})

	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 1; i <= 16; i++ {
		limit, toneMap := i, i%2 == 0
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := handler.saveAndApplyTranscodeConfig(context.Background(),
				store.TranscodeConfigPatch{MaxConcurrent: &limit, ToneMapEnabled: &toneMap})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	stored, err := st.TranscodeConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(setter.caps) != 16 || setter.caps[len(setter.caps)-1] != stored.MaxConcurrent ||
		int(handler.liveTranscodeCap.Load()) != stored.MaxConcurrent {
		t.Fatalf("live caps %v (live %d), stored %d: the last applied cap must be the stored one",
			setter.caps, handler.liveTranscodeCap.Load(), stored.MaxConcurrent)
	}
	if ffmpeg.ToneMapEnabled() != stored.ToneMapEnabled {
		t.Fatalf("live tone-map %v, stored %v", ffmpeg.ToneMapEnabled(), stored.ToneMapEnabled)
	}
}
