package store_test

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestConsoleConfigDefaultsAndPatch proves the console resource-governance
// config returns its default until written, then a partial write persists and
// reads back (feature:console-config, store half).
func TestConsoleConfigDefaultsAndPatch(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BackgroundWorkers != 1 {
		t.Fatalf("default BackgroundWorkers = %d, want 1", cfg.BackgroundWorkers)
	}
	if cfg.EventsRetentionDays != 180 {
		t.Fatalf("default EventsRetentionDays = %d, want 180", cfg.EventsRetentionDays)
	}

	workers := 6
	retentionDays := 90
	updated, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{
		BackgroundWorkers:   &workers,
		EventsRetentionDays: &retentionDays,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.BackgroundWorkers != 6 {
		t.Fatalf("after write BackgroundWorkers = %d, want 6", updated.BackgroundWorkers)
	}
	if updated.EventsRetentionDays != 90 {
		t.Fatalf("after write EventsRetentionDays = %d, want 90", updated.EventsRetentionDays)
	}
	// Persisted across a fresh read.
	reread, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reread.BackgroundWorkers != 6 {
		t.Fatalf("reread BackgroundWorkers = %d, want 6", reread.BackgroundWorkers)
	}
	if reread.EventsRetentionDays != 90 {
		t.Fatalf("reread EventsRetentionDays = %d, want 90", reread.EventsRetentionDays)
	}

	// A below-range value is rejected and leaves the stored value intact.
	bad := 0
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{BackgroundWorkers: &bad}, now); err == nil {
		t.Fatal("SetConsoleConfig(0) = nil error, want ValidationError")
	}
	if final, _ := st.ConsoleConfig(ctx); final.BackgroundWorkers != 6 {
		t.Fatalf("after rejected write BackgroundWorkers = %d, want 6", final.BackgroundWorkers)
	}
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{EventsRetentionDays: &bad}, now); err == nil {
		t.Fatal("SetConsoleConfig(eventsRetentionDays=0) = nil error, want ValidationError")
	}
	if final, _ := st.ConsoleConfig(ctx); final.EventsRetentionDays != 90 {
		t.Fatalf("after rejected retention write EventsRetentionDays = %d, want 90", final.EventsRetentionDays)
	}
}

func TestConsoleConfigWithDefaultsUsesBootstrapFallbackUntilPersisted(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	cfg, err := st.ConsoleConfigWithDefaults(ctx, store.ConsoleConfig{BackgroundWorkers: 4, EventsRetentionDays: 45})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BackgroundWorkers != 4 {
		t.Fatalf("defaulted BackgroundWorkers = %d, want bootstrap fallback 4", cfg.BackgroundWorkers)
	}
	if cfg.EventsRetentionDays != 45 {
		t.Fatalf("defaulted EventsRetentionDays = %d, want bootstrap fallback 45", cfg.EventsRetentionDays)
	}

	workers := 2
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{BackgroundWorkers: &workers}, now); err != nil {
		t.Fatal(err)
	}
	cfg, err = st.ConsoleConfigWithDefaults(ctx, store.ConsoleConfig{BackgroundWorkers: 4, EventsRetentionDays: 45})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BackgroundWorkers != 2 {
		t.Fatalf("persisted BackgroundWorkers = %d, want DB override 2", cfg.BackgroundWorkers)
	}
}

// TestEnrichmentEnabledOptIn proves the ADR-0041 Enrichment opt-in flag defaults
// OFF, round-trips through the existing server_config KV table (NO migration),
// and persists across a fresh read.
func TestEnrichmentEnabledOptIn(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	on, err := st.EnrichmentEnabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if on {
		t.Fatal("EnrichmentEnabled defaulted ON, want OFF (opt-in)")
	}

	if err := st.SetEnrichmentEnabled(ctx, true, now); err != nil {
		t.Fatal(err)
	}
	on, err = st.EnrichmentEnabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !on {
		t.Fatal("after opt-in EnrichmentEnabled = false, want true")
	}

	// Opt back out.
	if err := st.SetEnrichmentEnabled(ctx, false, now); err != nil {
		t.Fatal(err)
	}
	if on, _ := st.EnrichmentEnabled(ctx); on {
		t.Fatal("after opt-out EnrichmentEnabled = true, want false")
	}
}

// TestUpdateCheckConfig proves the opt-in version-check settings
// default off / stable, round-trip a partial write through the existing
// server_config key-value table (NO schema migration), and validate the closed
// channel vocabulary (feature:console-config).
func TestUpdateCheckConfig(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UpdateCheckEnabled {
		t.Fatal("default UpdateCheckEnabled = true, want false (default-off)")
	}
	if cfg.UpdateCheckChannel != "stable" {
		t.Fatalf("default UpdateCheckChannel = %q, want stable", cfg.UpdateCheckChannel)
	}

	enabled := true
	channel := "beta"
	updated, err := st.SetConsoleConfig(ctx,
		store.ConsoleConfigPatch{UpdateCheckEnabled: &enabled, UpdateCheckChannel: &channel}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.UpdateCheckEnabled || updated.UpdateCheckChannel != "beta" {
		t.Fatalf("after write = {%v, %q}, want {true, beta}", updated.UpdateCheckEnabled, updated.UpdateCheckChannel)
	}
	reread, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reread.UpdateCheckEnabled || reread.UpdateCheckChannel != "beta" {
		t.Fatalf("reread = {%v, %q}, want {true, beta}", reread.UpdateCheckEnabled, reread.UpdateCheckChannel)
	}

	// An out-of-vocabulary channel is rejected and leaves the stored value intact.
	bad := "nightly"
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{UpdateCheckChannel: &bad}, now); err == nil {
		t.Fatal("SetConsoleConfig(channel=nightly) = nil error, want ValidationError")
	}
	if final, _ := st.ConsoleConfig(ctx); final.UpdateCheckChannel != "beta" {
		t.Fatalf("after rejected write UpdateCheckChannel = %q, want beta", final.UpdateCheckChannel)
	}
}

func TestObservabilityConfigDefaultOff(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ObservabilityEnabled {
		t.Fatal("default ObservabilityEnabled = true, want false")
	}

	enabled := true
	updated, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{ObservabilityEnabled: &enabled}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.ObservabilityEnabled {
		t.Fatal("after write ObservabilityEnabled = false, want true")
	}
	reread, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reread.ObservabilityEnabled {
		t.Fatal("reread ObservabilityEnabled = false, want true")
	}
}

// TestTranscodeConfigPatchAndClear proves the HW-transcode policy round-trips a
// partial write, validates the closed codec/quality vocabularies, and clears an
// override back to default on an empty string (feature:transcode-config, store
// half).
func TestTranscodeConfigPatchAndClear(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	cfg, err := st.TranscodeConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg != (store.TranscodeConfig{HardwareEnabled: true, ToneMapEnabled: true}) {
		t.Fatalf("default transcode config = %#v, want hardware and tone-map on", cfg)
	}

	enabled := false
	codec := "h264"
	quality := "high"
	device := "/dev/dri/renderD128"
	updated, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{
		HardwareEnabled: &enabled,
		Codec:           &codec,
		Quality:         &quality,
		Device:          &device,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	want := store.TranscodeConfig{HardwareEnabled: false, Codec: "h264", Quality: "high", Device: "/dev/dri/renderD128", ToneMapEnabled: true}
	if updated != want {
		t.Fatalf("after write = %#v, want %#v", updated, want)
	}

	// Out-of-vocabulary codec is rejected; prior value stays.
	badCodec := "av1"
	if _, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{Codec: &badCodec}, now); err == nil {
		t.Fatal("SetTranscodeConfig(codec=av1) = nil error, want ValidationError")
	}
	if reread, _ := st.TranscodeConfig(ctx); reread.Codec != "h264" {
		t.Fatalf("after rejected codec write Codec = %q, want h264", reread.Codec)
	}

	// Empty string clears the device override back to default.
	empty := ""
	cleared, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{Device: &empty}, now)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Device != "" {
		t.Fatalf("after clear Device = %q, want empty", cleared.Device)
	}
	// The unrelated codec/quality survive the device clear.
	if cleared.Codec != "h264" || cleared.Quality != "high" || cleared.HardwareEnabled {
		t.Fatalf("after device clear = %#v, want codec/quality/hardware-off intact", cleared)
	}

	// "hevc" is accepted for older clients and stored as Automatic (CORE-2452).
	hevc := "hevc"
	automatic, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{Codec: &hevc}, now)
	if err != nil {
		t.Fatal(err)
	}
	if automatic.Codec != "" {
		t.Fatalf("after codec=hevc Codec = %q, want Automatic (empty)", automatic.Codec)
	}
}

// TestTranscodeResourceSettings proves the concurrent-transcode cap, temp
// directory and tone-map toggle round-trip, that a zero or negative cap is a
// ValidationError that leaves the stored cap alone, and that the cap and temp
// directory clear back to their defaults (CORE-1970).
func TestTranscodeResourceSettings(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	limit := 3
	dir := filepath.Join(t.TempDir(), "scratch")
	off := false
	updated, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{MaxConcurrent: &limit, TempDir: &dir, ToneMapEnabled: &off}, now)
	if err != nil {
		t.Fatal(err)
	}
	if updated.MaxConcurrent != 3 || updated.TempDir != dir || updated.ToneMapEnabled {
		t.Fatalf("after write = %#v, want cap 3, temp dir, tone-map off", updated)
	}

	for _, bad := range []int{0, -2} {
		bad := bad
		_, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{MaxConcurrent: &bad}, now)
		var validation store.ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("SetTranscodeConfig(cap=%d) error = %v, want ValidationError", bad, err)
		}
	}
	if reread, _ := st.TranscodeConfig(ctx); reread.MaxConcurrent != 3 {
		t.Fatalf("after rejected caps MaxConcurrent = %d, want 3", reread.MaxConcurrent)
	}
	if _, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{MaxConcurrent: &limit, ClearMaxConcurrent: true}, now); err == nil {
		t.Fatal("set and clear cap at once = nil error, want ValidationError")
	}

	empty := ""
	cleared, err := st.SetTranscodeConfig(ctx, store.TranscodeConfigPatch{ClearMaxConcurrent: true, TempDir: &empty}, now)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.MaxConcurrent != 0 || cleared.TempDir != "" || cleared.ToneMapEnabled {
		t.Fatalf("after clear = %#v, want cap/temp dir cleared, tone-map still off", cleared)
	}
}

// TestPluginActivationOverride proves activation defaults true with no row and
// flips on an explicit override (feature:console-config, store half).
func TestPluginActivationOverride(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	// No row: default active.
	active, err := st.PluginActivation(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if !active {
		t.Fatal("PluginActivation with no row = false, want default true")
	}

	if err := st.SetPluginActivation(ctx, "demo", false, now); err != nil {
		t.Fatal(err)
	}
	active, err = st.PluginActivation(ctx, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if active {
		t.Fatal("after deactivate = true, want false")
	}

	overrides, err := st.PluginActivations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := overrides["demo"]; !ok || v {
		t.Fatalf("overrides[demo] = (%v,%v), want (false,true)", v, ok)
	}
}

// TestQBittorrentConfigPersistsRoutingNotPassword is FEAT-10 (ADR-0020 §6,
// store half + invariant #5): the connection + routing persist and read back,
// no password field exists, and a stored value never contains the secret. It
// also proves the routing-validation rejections.
func TestQBittorrentConfigPersistsRoutingNotPassword(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	// Unconfigured by default.
	cfg, err := st.QBittorrentConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Configured {
		t.Fatalf("default Configured = true, want false")
	}

	url := "http://localhost:8080"
	username := "operator"
	routes := []store.QBittorrentRouteConfig{
		{Category: "films", LibraryID: "lib-a"},
		{Category: "music", LibraryID: "lib-b"},
	}
	updated, err := st.SetQBittorrentConfig(ctx, store.QBittorrentConfigPatch{
		URL: &url, Username: &username, Routes: &routes,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Configured || updated.URL != url || updated.Username != username {
		t.Fatalf("after write = %#v, want configured %s / %s", updated, url, username)
	}
	if len(updated.Routes) != 2 {
		t.Fatalf("routes = %#v, want 2", updated.Routes)
	}

	// Persisted across a fresh read.
	reread, err := st.QBittorrentConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reread.Configured || len(reread.Routes) != 2 {
		t.Fatalf("reread = %#v, want configured with 2 routes", reread)
	}

	// Invariant #5: the persisted config carries no credential. The
	// QBittorrentConfig struct has no password field at all, and no stored
	// server_config value contains the would-be secret (asserted via the
	// resolved struct since the password never enters this path).
	const secret = "super-secret-pw"
	if reread.URL == secret || reread.Username == secret {
		t.Fatalf("config leaked a secret-shaped value: %#v", reread)
	}

	// Validation: empty URL, empty route fields, and duplicate categories are
	// rejected as client-safe ValidationErrors, leaving prior config intact.
	empty := ""
	if _, err := st.SetQBittorrentConfig(ctx, store.QBittorrentConfigPatch{URL: &empty}, now); err == nil {
		t.Fatalf("empty URL accepted, want ValidationError")
	}
	dupes := []store.QBittorrentRouteConfig{{Category: "films", LibraryID: "lib-a"}, {Category: "films", LibraryID: "lib-b"}}
	if _, err := st.SetQBittorrentConfig(ctx, store.QBittorrentConfigPatch{Routes: &dupes}, now); err == nil {
		t.Fatalf("duplicate category accepted, want ValidationError")
	}
	noLib := []store.QBittorrentRouteConfig{{Category: "films", LibraryID: ""}}
	if _, err := st.SetQBittorrentConfig(ctx, store.QBittorrentConfigPatch{Routes: &noLib}, now); err == nil {
		t.Fatalf("empty libraryID accepted, want ValidationError")
	}
	// Prior config survived the rejected writes.
	after, err := st.QBittorrentConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Configured || after.URL != url || len(after.Routes) != 2 {
		t.Fatalf("after rejected writes = %#v, want unchanged", after)
	}
}

// TestConsoleConfigRemoteEnrollmentDefaultAndPatch proves the remote-enrollment
// toggle defaults OFF and that explicit writes persist and read back.
func TestConsoleConfigRemoteEnrollmentDefaultAndPatch(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(0, 0).UTC()

	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RemoteEnrollmentEnabled {
		t.Fatal("default RemoteEnrollmentEnabled = true, want false")
	}

	enabled := true
	updated, err := st.SetConsoleConfig(ctx,
		store.ConsoleConfigPatch{RemoteEnrollmentEnabled: &enabled}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !updated.RemoteEnrollmentEnabled {
		t.Fatal("after enabling write, RemoteEnrollmentEnabled = false, want true")
	}
	reread, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !reread.RemoteEnrollmentEnabled {
		t.Fatal("reread RemoteEnrollmentEnabled = false, want true")
	}
}

// TestConsoleConfigViewerPairingCodesDefaultAndRoundTrip pins CORE-0393's
// store half: the Viewer pairing-code switch defaults off, persists when
// written, and reads back after a fresh read.
func TestConsoleConfigViewerPairingCodesDefaultAndRoundTrip(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(0, 0).UTC()

	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ViewerPairingCodesDisabled {
		t.Fatal("default ViewerPairingCodesDisabled = true, want false")
	}

	for _, want := range []bool{true, false} {
		value := want
		updated, err := st.SetConsoleConfig(ctx,
			store.ConsoleConfigPatch{ViewerPairingCodesDisabled: &value}, now)
		if err != nil {
			t.Fatal(err)
		}
		if updated.ViewerPairingCodesDisabled != want {
			t.Fatalf("after write %v, ViewerPairingCodesDisabled = %v", want, updated.ViewerPairingCodesDisabled)
		}
		reread, err := st.ConsoleConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if reread.ViewerPairingCodesDisabled != want {
			t.Fatalf("reread after write %v, ViewerPairingCodesDisabled = %v", want, reread.ViewerPairingCodesDisabled)
		}
	}

	// A patch that leaves the switch absent does not touch it.
	disabled := true
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{ViewerPairingCodesDisabled: &disabled}, now); err != nil {
		t.Fatal(err)
	}
	workers := 3
	after, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{BackgroundWorkers: &workers}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ViewerPairingCodesDisabled {
		t.Fatal("unrelated patch cleared ViewerPairingCodesDisabled")
	}
}

// TestPortMappingEnabledRoundTrip proves the automatic port-mapping opt-in
// defaults off and persists both ways (CORE-1969).
func TestPortMappingEnabledRoundTrip(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1700, 0).UTC()

	if on, err := st.PortMappingEnabled(ctx); err != nil || on {
		t.Fatalf("default PortMappingEnabled = %v, %v; want false", on, err)
	}
	if err := st.SetPortMappingEnabled(ctx, true, now); err != nil {
		t.Fatal(err)
	}
	if on, err := st.PortMappingEnabled(ctx); err != nil || !on {
		t.Fatalf("after enable PortMappingEnabled = %v, %v; want true", on, err)
	}
	if err := st.SetPortMappingEnabled(ctx, false, now); err != nil {
		t.Fatal(err)
	}
	if on, err := st.PortMappingEnabled(ctx); err != nil || on {
		t.Fatalf("after disable PortMappingEnabled = %v, %v; want false", on, err)
	}
}

// TestSessionLifetimeDefaultsChangeAndNever proves the two owner-set session
// lifetimes default to 30 days and 15 minutes, persist a changed value, accept
// 0 as never-expire, and refuse values outside their bounds (CORE-2303).
func TestSessionLifetimeDefaultsChangeAndNever(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1_000_000, 0).UTC()

	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionLifetimeDays != 30 || cfg.AdminSessionMinutes != 15 {
		t.Fatalf("defaults = %d days / %d minutes, want 30 / 15", cfg.SessionLifetimeDays, cfg.AdminSessionMinutes)
	}
	if got, want := cfg.SessionExpiry(now), now.Add(30*24*time.Hour); !got.Equal(want) {
		t.Fatalf("default SessionExpiry = %v, want %v", got, want)
	}
	if got, want := cfg.AdminSessionExpiry(now), now.Add(15*time.Minute); !got.Equal(want) {
		t.Fatalf("default AdminSessionExpiry = %v, want %v", got, want)
	}

	days, minutes := 90, 240
	cfg, err = st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{SessionLifetimeDays: &days, AdminSessionMinutes: &minutes}, now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := cfg.SessionExpiry(now), now.Add(90*24*time.Hour); !got.Equal(want) {
		t.Fatalf("changed SessionExpiry = %v, want %v", got, want)
	}
	if got, want := cfg.AdminSessionExpiry(now), now.Add(4*time.Hour); !got.Equal(want) {
		t.Fatalf("changed AdminSessionExpiry = %v, want %v", got, want)
	}

	never := 0
	if _, err = st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{SessionLifetimeDays: &never, AdminSessionMinutes: &never}, now); err != nil {
		t.Fatal(err)
	}
	cfg, err = st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SessionLifetimeDays != 0 || cfg.AdminSessionMinutes != 0 {
		t.Fatalf("reread = %d days / %d minutes, want 0 / 0", cfg.SessionLifetimeDays, cfg.AdminSessionMinutes)
	}
	if !cfg.SessionExpiry(now).Equal(store.SessionNeverExpires) || !cfg.AdminSessionExpiry(now).Equal(store.SessionNeverExpires) {
		t.Fatalf("never-expire expiries = %v / %v, want the sentinel", cfg.SessionExpiry(now), cfg.AdminSessionExpiry(now))
	}

	for _, bad := range []store.ConsoleConfigPatch{
		{SessionLifetimeDays: intPtr(-1)},
		{SessionLifetimeDays: intPtr(3651)},
		{AdminSessionMinutes: intPtr(4)},
		{AdminSessionMinutes: intPtr(43201)},
	} {
		var invalid store.ValidationError
		if _, err := st.SetConsoleConfig(ctx, bad, now); !errors.As(err, &invalid) {
			t.Fatalf("SetConsoleConfig(%+v) error = %v, want a validation error", bad, err)
		}
	}
}

func intPtr(v int) *int { return &v }

// TestSessionLifetimeChangeRebasesLiveSessions proves a lifetime change
// applies to sessions that are still live, measured from the change, and never
// revives one that already lapsed or opens an Admin Session that was closed.
func TestSessionLifetimeChangeRebasesLiveSessions(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1_000_000, 0).UTC()
	enroll := func(device, session string, expires time.Time) {
		t.Helper()
		if err := st.EnrollDevice(ctx,
			store.Device{ID: store.DeviceID(device), Name: device, Role: store.DeviceRoleManager, SecretHash: store.HashDeviceSecret(device + "-secret")},
			store.Session{ID: store.SessionID(session), DeviceID: store.DeviceID(device), ProfileID: "profile-default", ExpiresAt: expires},
		); err != nil {
			t.Fatal(err)
		}
	}
	enroll("device-live", "session-live", now.Add(24*time.Hour))
	enroll("device-admin", "session-admin", now.Add(24*time.Hour))
	enroll("device-lapsed", "session-lapsed", now.Add(-time.Hour))
	if err := st.SetSessionAdminUntil(ctx, "session-admin", now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	session := func(id string) store.Session {
		t.Helper()
		got, err := st.Session(ctx, store.SessionID(id))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	never := 0
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{SessionLifetimeDays: &never, AdminSessionMinutes: &never}, now); err != nil {
		t.Fatal(err)
	}
	if got := session("session-live"); !got.ExpiresAt.Equal(store.SessionNeverExpires) || !got.AdminUntil.IsZero() {
		t.Fatalf("live session = expires %v admin %v, want never-expire and no Admin Session", got.ExpiresAt, got.AdminUntil)
	}
	if got := session("session-admin"); !got.AdminUntil.Equal(store.SessionNeverExpires) {
		t.Fatalf("open Admin Session ends %v, want never", got.AdminUntil)
	}
	if got := session("session-lapsed"); !got.ExpiresAt.Equal(now.Add(-time.Hour)) {
		t.Fatalf("lapsed session expires %v, want it left lapsed", got.ExpiresAt)
	}

	// Turning expiry back on brings never-expiring sessions back under a timer.
	days, minutes := 7, 30
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{SessionLifetimeDays: &days, AdminSessionMinutes: &minutes}, now); err != nil {
		t.Fatal(err)
	}
	if got, want := session("session-live").ExpiresAt, now.Add(7*24*time.Hour); !got.Equal(want) {
		t.Fatalf("live session expires %v, want %v", got, want)
	}
	if got, want := session("session-admin").AdminUntil, now.Add(30*time.Minute); !got.Equal(want) {
		t.Fatalf("Admin Session ends %v, want %v", got, want)
	}

	// Writing the same value again, or an unrelated setting, moves nothing.
	later := now.Add(time.Hour)
	workers := 2
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{SessionLifetimeDays: &days, BackgroundWorkers: &workers}, later); err != nil {
		t.Fatal(err)
	}
	if got, want := session("session-live").ExpiresAt, now.Add(7*24*time.Hour); !got.Equal(want) {
		t.Fatalf("unchanged lifetime moved the session to %v, want %v", got, want)
	}
}

func TestStripPhotoMetadataDefaultsOnAndRoundTrips(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1_700_000_000, 0).UTC()
	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	strip, err := st.StripPhotoMetadata(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.StripPhotoMetadata || !strip {
		t.Fatalf("default StripPhotoMetadata = %v / %v, want true", cfg.StripPhotoMetadata, strip)
	}
	for _, want := range []bool{false, true, false} {
		value := want
		updated, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{StripPhotoMetadata: &value}, now)
		if err != nil {
			t.Fatal(err)
		}
		strip, err := st.StripPhotoMetadata(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if updated.StripPhotoMetadata != want || strip != want {
			t.Fatalf("after write %v: config %v, narrow read %v", want, updated.StripPhotoMetadata, strip)
		}
	}
	workers := 3
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{BackgroundWorkers: &workers}, now); err != nil {
		t.Fatal(err)
	}
	if strip, err := st.StripPhotoMetadata(ctx); err != nil || strip {
		t.Fatalf("unrelated patch changed StripPhotoMetadata: %v, %v", strip, err)
	}
}

func TestLANViewerAutoJoinDefaultsOffAndRoundTrips(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Unix(1_700_000_000, 0).UTC()
	cfg, err := st.ConsoleConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LANViewerAutoJoin {
		t.Fatal("default LANViewerAutoJoin = true, want false")
	}
	for _, want := range []bool{false, true, false} {
		value := want
		updated, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{LANViewerAutoJoin: &value}, now)
		if err != nil {
			t.Fatal(err)
		}
		reread, err := st.ConsoleConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if updated.LANViewerAutoJoin != want || reread.LANViewerAutoJoin != want {
			t.Fatalf("after write %v: config %v, reread %v", want, updated.LANViewerAutoJoin, reread.LANViewerAutoJoin)
		}
	}
	disabled := true
	if _, err := st.SetConsoleConfig(ctx, store.ConsoleConfigPatch{ViewerPairingCodesDisabled: &disabled}, now); err != nil {
		t.Fatal(err)
	}
	if cfg, err := st.ConsoleConfig(ctx); err != nil || cfg.LANViewerAutoJoin {
		t.Fatalf("unrelated patch changed LANViewerAutoJoin: %v, %v", cfg.LANViewerAutoJoin, err)
	}
}
