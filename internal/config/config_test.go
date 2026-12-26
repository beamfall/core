package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOfflinePackStorageLimits(t *testing.T) {
	env := map[string]string{}
	load := func() (Config, error) {
		return Load([]string{"--data-dir", t.TempDir()}, func(key string) (string, bool) {
			value, ok := env[key]
			return value, ok
		})
	}
	cfg, err := load()
	if err != nil || cfg.OfflinePackGlobalBytes != 0 || cfg.OfflinePackProfileBytes != 0 || cfg.OfflinePackDeviceBytes != 0 || cfg.OfflinePackMinFreeBytes != 0 {
		t.Fatalf("offline pack defaults must be unlimited: %v", err)
	}
	env["BEAMFALL_OFFLINE_PACK_GLOBAL_BYTES"] = "1000"
	env["BEAMFALL_OFFLINE_PACK_PROFILE_BYTES"] = "200"
	env["BEAMFALL_OFFLINE_PACK_DEVICE_BYTES"] = "0"
	env["BEAMFALL_OFFLINE_PACK_MIN_FREE_BYTES"] = "10"
	cfg, err = load()
	if err != nil || cfg.OfflinePackGlobalBytes != 1000 || cfg.OfflinePackProfileBytes != 200 || cfg.OfflinePackDeviceBytes != 0 || cfg.OfflinePackMinFreeBytes != 10 {
		t.Fatalf("offline pack configuration mismatch: %v", err)
	}
	env["BEAMFALL_OFFLINE_PACK_DEVICE_BYTES"] = "-1"
	if _, err := load(); err == nil {
		t.Fatal("negative device quota accepted")
	}
}

func TestLoadCreatesStreamTokenKeyFile0600(t *testing.T) {
	dataDir := t.TempDir()

	cfg, err := Load([]string{"--data-dir", dataDir}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if len(cfg.StreamTokenKey) != 32 {
		t.Fatalf("len(StreamTokenKey) = %d, want 32", len(cfg.StreamTokenKey))
	}
	info, err := os.Stat(filepath.Join(dataDir, "stream-token.key"))
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestJellyfinCompatDefaultsOffAndValidatesCIDRs(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JellyfinCompat.Enabled {
		t.Fatal("Jellyfin compatibility mode defaulted on")
	}
	if len(cfg.JellyfinCompat.AllowedCIDRs) != 2 {
		t.Fatalf("default allowed CIDRs = %v", cfg.JellyfinCompat.AllowedCIDRs)
	}
	cfg, err = Load([]string{
		"--data-dir", t.TempDir(), "--jellyfin-compat-enabled",
		"--jellyfin-compat-cidrs=10.0.0.0/8", "--jellyfin-compat-trusted-proxies=127.0.0.0/8",
	}, func(string) (string, bool) { return "", false })
	if err != nil || !cfg.JellyfinCompat.Enabled || !reflect.DeepEqual(cfg.JellyfinCompat.AllowedCIDRs, []string{"10.0.0.0/8"}) {
		t.Fatalf("compat config = %+v, %v", cfg.JellyfinCompat, err)
	}
	if _, err := Load([]string{"--data-dir", t.TempDir(), "--jellyfin-compat-cidrs=not-a-cidr"}, func(string) (string, bool) { return "", false }); err == nil {
		t.Fatal("invalid compatibility CIDR accepted")
	}
}

func TestLoadRejectsWeakEnvStreamTokenKey(t *testing.T) {
	_, err := Load(nil, func(key string) (string, bool) {
		if key == "BEAMFALL_STREAM_TOKEN_KEY" {
			return base64.RawStdEncoding.EncodeToString([]byte("short")), true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted weak stream token key")
	}
}

func TestHardwareAccelReportJSONIsSanitized(t *testing.T) {
	report := HardwareAccelReport{
		Working: []string{"qsv"},
		Results: []HardwareAccelProbe{
			{Accelerator: "qsv", Status: "working"},
			{Accelerator: "vaapi", Status: "configured-but-failed"},
			{Accelerator: "nvenc", Status: "unavailable"},
		},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	for _, forbidden := range []string{"/dev/dri", "/Users/", "movie.mkv", "ffmpeg failed"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("hardware acceleration report leaked %q in %s", forbidden, body)
		}
	}
}

func TestLoadUsesEnvStreamTokenKey(t *testing.T) {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	cfg, err := Load(nil, func(name string) (string, bool) {
		if name == "BEAMFALL_STREAM_TOKEN_KEY" {
			return base64.RawStdEncoding.EncodeToString(key), true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if string(cfg.StreamTokenKey) != string(key) {
		t.Fatal("Load did not use env stream token key")
	}
}

func TestLoadDevelopmentSeedDefaultsOff(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SeedDevelopmentData {
		t.Fatal("SeedDevelopmentData defaulted true")
	}
}

func TestLoadDiscoveryDefaultsOn(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.Discovery.Enabled {
		t.Fatal("Discovery.Enabled defaulted false")
	}
}

func TestLoadDiscoveryCanBeDisabled(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--discovery-enabled=false"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.Discovery.Enabled {
		t.Fatal("Discovery.Enabled = true, want false")
	}
}

func TestLoadPublicMetricsDefaultsOffAndCanBeEnabled(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.PublicMetrics {
		t.Fatal("PublicMetrics defaulted true")
	}

	cfg, err = Load([]string{"--data-dir", t.TempDir(), "--public-metrics"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load flag returned error: %v", err)
	}
	if !cfg.PublicMetrics {
		t.Fatal("PublicMetrics flag = false, want true")
	}

	cfg, err = Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_PUBLIC_METRICS" {
			return "true", true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Load env returned error: %v", err)
	}
	if !cfg.PublicMetrics {
		t.Fatal("PublicMetrics env = false, want true")
	}
}

func TestLoadResourceGovernanceLowPowerDefaultsAndOverrides(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.GenerationWorkers != 1 || cfg.BackgroundCPUBudget != 1 || cfg.GenerationNiceness != 10 {
		t.Fatalf("resource defaults = workers %d budget %d niceness %d, want 1/1/10",
			cfg.GenerationWorkers, cfg.BackgroundCPUBudget, cfg.GenerationNiceness)
	}

	cfg, err = Load([]string{
		"--data-dir", t.TempDir(),
		"--generation-workers=3",
		"--background-cpu-budget=2",
		"--generation-niceness=7",
	}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load overrides returned error: %v", err)
	}
	if cfg.GenerationWorkers != 3 || cfg.BackgroundCPUBudget != 2 || cfg.GenerationNiceness != 7 {
		t.Fatalf("resource overrides = workers %d budget %d niceness %d, want 3/2/7",
			cfg.GenerationWorkers, cfg.BackgroundCPUBudget, cfg.GenerationNiceness)
	}
}

func TestLoadTranscodeScratchDirAndOperatorLogLevel(t *testing.T) {
	scratchDir := t.TempDir()
	cfg, err := Load([]string{
		"--data-dir", t.TempDir(),
		"--transcode-tmp", scratchDir,
		"--log-level", "debug",
	}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load flags returned error: %v", err)
	}
	if cfg.TranscodeScratchDir != scratchDir {
		t.Fatalf("TranscodeScratchDir = %q", cfg.TranscodeScratchDir)
	}
	if cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("LogLevel = %v, want DEBUG", cfg.LogLevel)
	}

	dataDir := t.TempDir()
	envScratchDir := t.TempDir()
	cfg, err = Load([]string{"--data-dir", dataDir}, func(name string) (string, bool) {
		switch name {
		case "BEAMFALL_TRANSCODE_TMP":
			return envScratchDir, true
		case "BEAMFALL_LOG_LEVEL":
			return "warn", true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatalf("Load env returned error: %v", err)
	}
	if cfg.TranscodeScratchDir != envScratchDir {
		t.Fatalf("env TranscodeScratchDir = %q", cfg.TranscodeScratchDir)
	}
	if cfg.LogLevel != slog.LevelWarn {
		t.Fatalf("env LogLevel = %v, want WARN", cfg.LogLevel)
	}
}

func TestLoadTranscodeScratchBudget(t *testing.T) {
	t.Parallel()
	cfg, err := Load([]string{
		"--transcode-scratch-max-bytes", "104857600",
		"--transcode-scratch-headroom-bytes", "20971520",
	}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscodeScratchMaxBytes != 104857600 || cfg.TranscodeScratchHeadroomBytes != 20971520 {
		t.Fatalf("scratch budget = %d/%d", cfg.TranscodeScratchMaxBytes, cfg.TranscodeScratchHeadroomBytes)
	}
	if _, err := Load([]string{"--transcode-scratch-max-bytes", "-1"}, func(string) (string, bool) { return "", false }); err == nil {
		t.Fatal("negative scratch maximum was accepted")
	}
	if _, err := Load(nil, func(key string) (string, bool) {
		if key == "BEAMFALL_TRANSCODE_SCRATCH_HEADROOM_BYTES" {
			return "not-a-number", true
		}
		return "", false
	}); err == nil {
		t.Fatal("invalid scratch headroom environment value was accepted")
	}
}

func TestLoadTranscodeSegmentStore(t *testing.T) {
	t.Parallel()
	noEnv := func(string) (string, bool) { return "", false }
	cfg, err := Load(nil, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscodeSegmentStore != "auto" || cfg.TranscodeMemoryMaxBytes != 0 {
		t.Fatalf("default segment store = %q/%d, want auto/0", cfg.TranscodeSegmentStore, cfg.TranscodeMemoryMaxBytes)
	}
	cfg, err = Load([]string{"--transcode-segment-store", " Memory ", "--transcode-memory-max-bytes", "536870912"}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscodeSegmentStore != "memory" || cfg.TranscodeMemoryMaxBytes != 536870912 {
		t.Fatalf("flag segment store = %q/%d", cfg.TranscodeSegmentStore, cfg.TranscodeMemoryMaxBytes)
	}
	cfg, err = Load(nil, func(key string) (string, bool) {
		switch key {
		case "BEAMFALL_TRANSCODE_SEGMENT_STORE":
			return "disk", true
		case "BEAMFALL_TRANSCODE_MEMORY_MAX_BYTES":
			return "1048576", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscodeSegmentStore != "disk" || cfg.TranscodeMemoryMaxBytes != 1048576 {
		t.Fatalf("env segment store = %q/%d", cfg.TranscodeSegmentStore, cfg.TranscodeMemoryMaxBytes)
	}
	if _, err := Load([]string{"--transcode-segment-store", "tmpfs"}, noEnv); err == nil {
		t.Fatal("unknown segment store was accepted")
	}
	if _, err := Load(nil, func(key string) (string, bool) {
		if key == "BEAMFALL_TRANSCODE_MEMORY_MAX_BYTES" {
			return "lots", true
		}
		return "", false
	}); err == nil {
		t.Fatal("invalid memory cap environment value was accepted")
	}
}

func TestLoadDefaultsTranscodeScratchDirUnderDataDir(t *testing.T) {
	dataDir := t.TempDir()
	cfg, err := Load([]string{"--data-dir", dataDir}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if want := filepath.Join(dataDir, "transcode"); cfg.TranscodeScratchDir != want {
		t.Fatalf("TranscodeScratchDir = %q, want %q", cfg.TranscodeScratchDir, want)
	}
}

// TestLoadRecordsExplicitTranscodeOverrides proves Load marks a cap or temp
// directory set by env var or flag as explicit, so it overrides the Console-
// stored value, and leaves defaults unmarked (CORE-1970).
func TestLoadRecordsExplicitTranscodeOverrides(t *testing.T) {
	none := func(string) (string, bool) { return "", false }
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, none)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscodeCapExplicit || cfg.TranscodeScratchDirExplicit {
		t.Fatalf("defaults explicit = cap %v dir %v, want neither", cfg.TranscodeCapExplicit, cfg.TranscodeScratchDirExplicit)
	}

	cfg, err = Load([]string{"--data-dir", t.TempDir(), "--transcode-cap", "4", "--transcode-tmp", t.TempDir()}, none)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.TranscodeCapExplicit || !cfg.TranscodeScratchDirExplicit {
		t.Fatalf("flags explicit = cap %v dir %v, want both", cfg.TranscodeCapExplicit, cfg.TranscodeScratchDirExplicit)
	}

	envDir := t.TempDir()
	cfg, err = Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		switch name {
		case "BEAMFALL_TRANSCODE_CAP":
			return "2", true
		case "BEAMFALL_TRANSCODE_TMP":
			return envDir, true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.TranscodeCapExplicit || !cfg.TranscodeScratchDirExplicit || cfg.TranscodeCap != 2 {
		t.Fatalf("env explicit = cap %v (%d) dir %v, want both with cap 2", cfg.TranscodeCapExplicit, cfg.TranscodeCap, cfg.TranscodeScratchDirExplicit)
	}

	cfg, err = Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		return "", name == "BEAMFALL_TRANSCODE_TMP"
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TranscodeScratchDirExplicit {
		t.Fatal("empty BEAMFALL_TRANSCODE_TMP marked explicit, want default")
	}
}

func TestLoadRejectsInvalidOperatorLogLevelEnv(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_LOG_LEVEL" {
			return "verbose", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_LOG_LEVEL")
	}
}

func TestLoadPrewarmModeEnv(t *testing.T) {
	none := func(string) (string, bool) { return "", false }
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, none)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PrewarmMode != "" {
		t.Fatalf("default PrewarmMode = %q, want empty", cfg.PrewarmMode)
	}

	for _, want := range []string{"off", "metadata", "transcode"} {
		cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
			if name == "BEAMFALL_PREWARM_MODE" {
				return " " + strings.ToUpper(want) + " ", true
			}
			return "", false
		})
		if err != nil {
			t.Fatalf("valid %q: %v", want, err)
		}
		if cfg.PrewarmMode != want {
			t.Fatalf("PrewarmMode = %q, want %q", cfg.PrewarmMode, want)
		}
	}

	_, err = Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_PREWARM_MODE" {
			return "bogus", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_PREWARM_MODE")
	}
}

func TestLoadRejectsInvalidTranscodeScratchDir(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir(), "--transcode-tmp", filepath.Join(t.TempDir(), "missing")}, func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("Load accepted nonexistent --transcode-tmp")
	}

	unwritable := t.TempDir()
	if err := os.Chmod(unwritable, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unwritable, 0o700) })
	_, err = Load([]string{"--data-dir", t.TempDir(), "--transcode-tmp", unwritable}, func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("Load accepted unwritable --transcode-tmp")
	}
}

func TestLoadRejectsInvalidDiscoveryEnabledEnv(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_DISCOVERY_ENABLED" {
			return "not-bool", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_DISCOVERY_ENABLED")
	}
}

func TestLoadRejectsNegativeCacheBudgetFlags(t *testing.T) {
	for _, flag := range []string{"--playback-cache-budget-bytes=-1", "--hot-segment-cache-bytes=-1"} {
		t.Run(flag, func(t *testing.T) {
			_, err := Load([]string{"--data-dir", t.TempDir(), flag}, func(string) (string, bool) { return "", false })
			if err == nil {
				t.Fatalf("Load accepted %s", flag)
			}
		})
	}
}

func TestLoadDevelopmentSeedCanBeEnabled(t *testing.T) {
	// --seed-development-data plants known dev credentials, so it is gated behind
	// the test/dev-only --allow-test-seed gate (ATEST-CORE-1 production refusal).
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--seed-development-data", "--allow-test-seed"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.SeedDevelopmentData {
		t.Fatal("SeedDevelopmentData = false, want true")
	}
}

func TestLoadDevelopmentSeedRefusedWithoutAllowTestSeed(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir(), "--seed-development-data"}, func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("Load accepted --seed-development-data without --allow-test-seed")
	}
}

func TestLoadAcceptanceSeedRequiresAllowTestSeed(t *testing.T) {
	if _, err := Load([]string{"--data-dir", t.TempDir(), "--seed-profile=acceptance"}, func(string) (string, bool) { return "", false }); err == nil {
		t.Fatal("Load accepted --seed-profile=acceptance without --allow-test-seed")
	}
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--seed-profile=acceptance", "--allow-test-seed"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SeedProfile != "acceptance" {
		t.Fatalf("SeedProfile = %q, want acceptance", cfg.SeedProfile)
	}
}

func TestLoadSeedProfileFlagAndEnvPrecedence(t *testing.T) {
	// --seed-profile is the contract-named flag; it parses into SeedProfile.
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--seed-profile=demo"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SeedProfile != "demo" {
		t.Fatalf("--seed-profile: SeedProfile = %q, want demo", cfg.SeedProfile)
	}
	// BEAMFALL_SEED_PROFILE wins over BEAMFALL_SEED when both are set.
	env := map[string]string{"BEAMFALL_SEED": "development", "BEAMFALL_SEED_PROFILE": "demo"}
	cfg, err = Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SeedProfile != "demo" {
		t.Fatalf("env precedence: SeedProfile = %q, want demo (BEAMFALL_SEED_PROFILE wins)", cfg.SeedProfile)
	}
}

func TestLoadDemoSeedCanBeSelected(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--seed=demo"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SeedProfile != "demo" {
		t.Fatalf("SeedProfile = %q, want demo", cfg.SeedProfile)
	}
	if cfg.SeedDevelopmentData {
		t.Fatal("SeedDevelopmentData = true for named demo seed")
	}
}

func TestLoadReviewDemoEnrollmentMetadata(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--review-demo-enrollment-enabled", "--review-demo-profile-id=profile-custom"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.ReviewDemoEnrollment.Enabled {
		t.Fatal("ReviewDemoEnrollment.Enabled = false, want true")
	}
	if cfg.ReviewDemoEnrollment.ProfileID != "profile-custom" {
		t.Fatalf("ReviewDemoEnrollment.ProfileID = %q, want profile-custom", cfg.ReviewDemoEnrollment.ProfileID)
	}
}

func TestLoadReviewDemoEnrollmentDefaultsProfile(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--review-demo-enrollment-enabled"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.ReviewDemoEnrollment.ProfileID != "profile-demo-default" {
		t.Fatalf("ReviewDemoEnrollment.ProfileID = %q, want profile-demo-default", cfg.ReviewDemoEnrollment.ProfileID)
	}
}

func TestLoadRejectsInvalidReviewDemoEnrollmentEnv(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_REVIEW_DEMO_ENROLLMENT_ENABLED" {
			return "not-bool", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_REVIEW_DEMO_ENROLLMENT_ENABLED")
	}
}

func TestLoadRejectsUnknownSeedProfile(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir(), "--seed=nope"}, func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("Load accepted unknown seed profile")
	}
}

func TestLoadRejectsConformanceSeedWithoutGate(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir(), "--seed=conformance"}, func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("Load accepted conformance seed without --allow-conformance-seed (must stay test/dev-only)")
	}
}

func TestLoadAcceptsConformanceSeedWithFlag(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--seed=conformance", "--allow-conformance-seed"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.SeedProfile != "conformance" {
		t.Fatalf("SeedProfile = %q, want conformance", cfg.SeedProfile)
	}
	if !cfg.AllowConformanceSeed {
		t.Fatal("AllowConformanceSeed = false after --allow-conformance-seed")
	}
}

// TestPodcastIndexCredentialsAbsentFromConfig proves the Podcast Index API key
// and secret have left argv/env/config entirely (invariant 5: they live in 0600
// secret files, read at use time). It asserts three migration facts that each
// fail if a field, flag, or env binding is re-added:
//   - the Config struct has no PodcastIndexKey / PodcastIndexSecret field
//     (reflection — a re-added field is caught here, not silently tolerated);
//   - Load rejects the removed --podcast-index-key / --podcast-index-secret
//     flags ("flag provided but not defined");
//   - a BEAMFALL_PODCAST_INDEX_SECRET env value is ignored, Load still succeeds.
func TestPodcastIndexCredentialsAbsentFromConfig(t *testing.T) {
	configType := reflect.TypeOf(Config{})
	for _, field := range []string{"PodcastIndexKey", "PodcastIndexSecret"} {
		if _, ok := configType.FieldByName(field); ok {
			t.Fatalf("Config.%s still exists; Podcast Index credentials must live in a 0600 secret file, not config", field)
		}
	}

	noEnv := func(string) (string, bool) { return "", false }
	for _, flag := range []string{"--podcast-index-key", "--podcast-index-secret"} {
		_, err := Load([]string{"--data-dir", t.TempDir(), flag, "x"}, noEnv)
		if err == nil {
			t.Fatalf("Load accepted removed flag %s; it must be undefined", flag)
		}
		if !strings.Contains(err.Error(), "not defined") {
			t.Fatalf("Load(%s) error = %q, want 'flag provided but not defined'", flag, err)
		}
	}

	ignoredEnv := func(key string) (string, bool) {
		if key == "BEAMFALL_PODCAST_INDEX_KEY" || key == "BEAMFALL_PODCAST_INDEX_SECRET" {
			return "leaked-secret", true
		}
		return "", false
	}
	if _, err := Load([]string{"--data-dir", t.TempDir()}, ignoredEnv); err != nil {
		t.Fatalf("Load with podcast-index env set returned error: %v; env must be ignored, not consumed", err)
	}
}

func TestLoadAcceptsConformanceSeedViaEnvGate(t *testing.T) {
	env := func(key string) (string, bool) {
		if key == "BEAMFALL_ALLOW_CONFORMANCE_SEED" {
			return "1", true
		}
		return "", false
	}
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--seed=conformance"}, env)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.AllowConformanceSeed {
		t.Fatal("AllowConformanceSeed = false after BEAMFALL_ALLOW_CONFORMANCE_SEED=1")
	}
}

func TestLoadAllowNetworkDataDirCanBeEnabled(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--allow-network-data-dir"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.AllowNetworkDataDir {
		t.Fatal("AllowNetworkDataDir = false, want true")
	}
}

func TestLoadRejectsInvalidAllowNetworkDataDirEnv(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_ALLOW_NETWORK_DATA_DIR" {
			return "not-bool", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_ALLOW_NETWORK_DATA_DIR")
	}
}

func TestLoadCoreOnlyDefaultFlagAndEnv(t *testing.T) {
	def, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil || def.CoreOnly {
		t.Fatalf("default CoreOnly = (%v, %v), want (false, nil)", def.CoreOnly, err)
	}
	byEnv, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_CORE_ONLY" {
			return "true", true
		}
		return "", false
	})
	if err != nil || !byEnv.CoreOnly {
		t.Fatalf("env CoreOnly = (%v, %v), want (true, nil)", byEnv.CoreOnly, err)
	}
	byFlag, err := Load([]string{"--data-dir", t.TempDir(), "--core-only"}, func(string) (string, bool) { return "", false })
	if err != nil || !byFlag.CoreOnly {
		t.Fatalf("flag CoreOnly = (%v, %v), want (true, nil)", byFlag.CoreOnly, err)
	}
	if _, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_CORE_ONLY" {
			return "not-bool", true
		}
		return "", false
	}); err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_CORE_ONLY")
	}
}

func TestLoadRejectsInvalidDevelopmentSeedEnv(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_SEED_DEVELOPMENT_DATA" {
			return "not-bool", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_SEED_DEVELOPMENT_DATA")
	}
}

func TestLoadTrashEnabledDefaultsOn(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.TrashEnabled {
		t.Fatal("TrashEnabled defaulted false; hard invariant 6 requires trash ON by default")
	}
}

func TestLoadTrashCanBeDisabledByEnv(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_TRASH_ENABLED" {
			return "false", true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.TrashEnabled {
		t.Fatal("TrashEnabled = true with BEAMFALL_TRASH_ENABLED=false")
	}
}

func TestLoadTrashCanBeDisabledByFlag(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir(), "--trash-enabled=false"}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.TrashEnabled {
		t.Fatal("TrashEnabled = true with --trash-enabled=false")
	}
}

func TestLoadRejectsInvalidTrashEnabledEnv(t *testing.T) {
	_, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_TRASH_ENABLED" {
			return "not-bool", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("Load accepted invalid BEAMFALL_TRASH_ENABLED")
	}
}

func TestLoadPodcastAppleChartDefaultsOn(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if !cfg.PodcastAppleChart {
		t.Fatal("PodcastAppleChart defaulted false; want true")
	}
}

func TestLoadPodcastAppleChartCanBeDisabledByEnv(t *testing.T) {
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
		if name == "BEAMFALL_PODCAST_APPLE_CHART" {
			return "false", true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.PodcastAppleChart {
		t.Fatal("PodcastAppleChart = true with BEAMFALL_PODCAST_APPLE_CHART=false")
	}
}

func TestLoadRejectsStreamTokenKeyFileNot0600(t *testing.T) {
	dataDir := t.TempDir()
	key := make([]byte, 32)
	path := filepath.Join(dataDir, "stream-token.key")
	if err := os.WriteFile(path, []byte(base64.RawStdEncoding.EncodeToString(key)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Load([]string{"--data-dir", dataDir}, func(string) (string, bool) { return "", false })
	if err == nil {
		t.Fatal("Load accepted stream token key file with broad permissions")
	}
}

func TestLoadQBittorrentRoutingFromFlag(t *testing.T) {
	cfg, err := Load(
		[]string{"--data-dir", t.TempDir(), "--qbittorrent-routing", "inbox=lib-a, archive = lib-b "},
		func(string) (string, bool) { return "", false },
	)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := cfg.QBittorrentRouting["inbox"]; got != "lib-a" {
		t.Errorf("inbox route: got %q want lib-a", got)
	}
	if got := cfg.QBittorrentRouting["archive"]; got != "lib-b" {
		t.Errorf("archive route (whitespace-trimmed): got %q want lib-b", got)
	}
}

func TestQBittorrentRoutingHelpUsesNeutralExamples(t *testing.T) {
	help := strings.ToLower(qbittorrentRoutingHelp)
	for _, forbidden := range []string{"film", "movie", "music", "show", "series"} {
		if strings.Contains(help, forbidden) {
			t.Fatalf("qbittorrent-routing help contains domain example %q: %s", forbidden, qbittorrentRoutingHelp)
		}
	}
	for _, want := range []string{"inbox=lib-a", "archive=lib-b"} {
		if !strings.Contains(help, want) {
			t.Fatalf("qbittorrent-routing help missing neutral example %q: %s", want, qbittorrentRoutingHelp)
		}
	}
}

func TestLoadQBittorrentRoutingRejectsMalformedPair(t *testing.T) {
	_, err := Load(
		[]string{"--data-dir", t.TempDir(), "--qbittorrent-routing", "inbox"},
		func(string) (string, bool) { return "", false },
	)
	if err == nil {
		t.Fatal("Load accepted a routing entry with no '=' separator")
	}
}

func TestLoadQBittorrentRoutingRejectsConflict(t *testing.T) {
	_, err := Load(
		[]string{"--data-dir", t.TempDir(), "--qbittorrent-routing", "inbox=lib-a,inbox=lib-b"},
		func(string) (string, bool) { return "", false },
	)
	if err == nil {
		t.Fatal("Load accepted conflicting routes for the same category")
	}
}

func TestPlaybackCacheBudgetDefaultsOnAndZeroDisables(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	cfg, err := Load([]string{"--data-dir", t.TempDir()}, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PlaybackCacheBudgetBytes != DefaultPlaybackCacheBudgetBytes || DefaultPlaybackCacheBudgetBytes <= 0 {
		t.Fatalf("default budget = %d, want %d", cfg.PlaybackCacheBudgetBytes, DefaultPlaybackCacheBudgetBytes)
	}
	cfg, err = Load([]string{"--data-dir", t.TempDir(), "--playback-cache-budget-bytes=0"}, noEnv)
	if err != nil || cfg.PlaybackCacheBudgetBytes != 0 {
		t.Fatalf("flag 0: budget = %d err %v, want 0", cfg.PlaybackCacheBudgetBytes, err)
	}
	cfg, err = Load([]string{"--data-dir", t.TempDir()}, func(key string) (string, bool) {
		if key == "BEAMFALL_PLAYBACK_CACHE_BUDGET_BYTES" {
			return "0", true
		}
		return "", false
	})
	if err != nil || cfg.PlaybackCacheBudgetBytes != 0 {
		t.Fatalf("env 0: budget = %d err %v, want 0", cfg.PlaybackCacheBudgetBytes, err)
	}
}

// TestPublicMetricsHelpStatesNoCredential (CORE-1059): --public-metrics serves
// /metrics to every caller with no scrape credential, so its help text must say
// that, not the withdrawn "non-loopback clients" carve-out.
func TestPublicMetricsHelpStatesNoCredential(t *testing.T) {
	var help bytes.Buffer
	_, _ = LoadWithOutput([]string{"--help"}, func(string) (string, bool) { return "", false }, &help)
	text := help.String()
	if !strings.Contains(text, "serve /metrics to any caller with no scrape credential (default false)") {
		t.Fatalf("--public-metrics help does not state the credential-free behaviour:\n%s", text)
	}
	if strings.Contains(text, "non-loopback clients") {
		t.Fatalf("--public-metrics help still describes the withdrawn carve-out:\n%s", text)
	}
}

// TestLoadResolvesRelativeAndDefaultDataDirToAbsolute covers CORE-3600: a
// relative --data-dir, relative BEAMFALL_DATA_DIR, the built-in default
// ".beamfall", and a relative --transcode-tmp all resolve to absolute paths so
// downstream FFmpeg Seatbelt rules and output paths are always absolute.
func TestLoadResolvesRelativeAndDefaultDataDirToAbsolute(t *testing.T) {
	parent := t.TempDir()
	t.Chdir(parent)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	noEnv := func(string) (string, bool) { return "", false }

	t.Run("relative flag", func(t *testing.T) {
		cfg, err := Load([]string{"--data-dir", "./data"}, noEnv)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		wantData := filepath.Join(wd, "data")
		if !filepath.IsAbs(cfg.DataDir) || cfg.DataDir != wantData {
			t.Fatalf("DataDir = %q, want %q", cfg.DataDir, wantData)
		}
		wantScratch := filepath.Join(wantData, "transcode")
		if !filepath.IsAbs(cfg.TranscodeScratchDir) || cfg.TranscodeScratchDir != wantScratch {
			t.Fatalf("TranscodeScratchDir = %q, want %q", cfg.TranscodeScratchDir, wantScratch)
		}
	})

	t.Run("default data dir", func(t *testing.T) {
		cfg, err := Load(nil, noEnv)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		wantData := filepath.Join(wd, ".beamfall")
		if !filepath.IsAbs(cfg.DataDir) || cfg.DataDir != wantData {
			t.Fatalf("DataDir = %q, want %q", cfg.DataDir, wantData)
		}
	})

	t.Run("relative env", func(t *testing.T) {
		cfg, err := Load(nil, func(name string) (string, bool) {
			if name == "BEAMFALL_DATA_DIR" {
				return "./env-data", true
			}
			return "", false
		})
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		wantData := filepath.Join(wd, "env-data")
		if !filepath.IsAbs(cfg.DataDir) || cfg.DataDir != wantData {
			t.Fatalf("DataDir = %q, want %q", cfg.DataDir, wantData)
		}
	})

	t.Run("relative transcode-tmp", func(t *testing.T) {
		if err := os.MkdirAll("scratch", 0o700); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load([]string{"--data-dir", "./data-scratch", "--transcode-tmp", "./scratch"}, noEnv)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !filepath.IsAbs(cfg.TranscodeScratchDir) {
			t.Fatalf("TranscodeScratchDir = %q, want absolute", cfg.TranscodeScratchDir)
		}
		assertSameDir(t, cfg.TranscodeScratchDir, filepath.Join(wd, "scratch"))
	})

	t.Run("symlinked transcode-tmp parent is not collapsed", func(t *testing.T) {
		volume := t.TempDir()
		child := filepath.Join(volume, "child")
		if err := os.MkdirAll(child, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(child, "alias"); err != nil {
			t.Fatal(err)
		}
		for _, spelling := range []string{"alias/..", filepath.Join(wd, "alias") + string(filepath.Separator) + ".."} {
			cfg, err := Load([]string{"--data-dir", "./data-alias", "--transcode-tmp", spelling}, noEnv)
			if err != nil {
				t.Fatalf("Load(%q): %v", spelling, err)
			}
			if !filepath.IsAbs(cfg.TranscodeScratchDir) {
				t.Fatalf("TranscodeScratchDir = %q, want absolute", cfg.TranscodeScratchDir)
			}
			assertSameDir(t, cfg.TranscodeScratchDir, volume)
		}
	})
}

// assertSameDir fails unless got and want name the same physical directory.
func assertSameDir(t *testing.T, got, want string) {
	t.Helper()
	gotInfo, err := os.Stat(got)
	if err != nil {
		t.Fatalf("stat %q: %v", got, err)
	}
	wantInfo, err := os.Stat(want)
	if err != nil {
		t.Fatalf("stat %q: %v", want, err)
	}
	if !os.SameFile(gotInfo, wantInfo) {
		t.Fatalf("directory %q is not %q", got, want)
	}
}

func TestOIDCConfigDefaultsValidationEnvAndFlags(t *testing.T) {
	noEnv := func(string) (string, bool) { return "", false }
	dataDir := t.TempDir()

	// Disabled by default with SSO provider label and standard scopes.
	cfg, err := Load([]string{"--data-dir", dataDir}, noEnv)
	if err != nil {
		t.Fatalf("Load default: %v", err)
	}
	if cfg.OIDC.Enabled {
		t.Fatal("OIDC defaulted to enabled")
	}
	if cfg.OIDC.ProviderName != "SSO" {
		t.Fatalf("default OIDC.ProviderName = %q, want SSO", cfg.OIDC.ProviderName)
	}
	if !reflect.DeepEqual(cfg.OIDC.Scopes, []string{"openid", "profile", "email"}) {
		t.Fatalf("default OIDC.Scopes = %v, want [openid profile email]", cfg.OIDC.Scopes)
	}

	// Enabled via env rejects missing issuer/client/redirect and non-HTTPS endpoints.
	_, err = Load([]string{"--data-dir", dataDir}, func(k string) (string, bool) {
		if k == "BEAMFALL_OIDC_ENABLED" {
			return "true", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("expected error when OIDC enabled without issuer/client/redirect")
	}

	_, err = Load([]string{
		"--data-dir", dataDir,
		"--oidc-enabled",
		"--oidc-issuer", "http://sso.example.com",
		"--oidc-client-id", "beamfall-web",
		"--oidc-redirect-url", "https://beamfall.example.com/api/web/oidc/callback",
	}, noEnv)
	if err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("expected non-loopback http issuer error, got: %v", err)
	}

	// Plain http loopback refused unless --oidc-allow-insecure-loopback is set.
	_, err = Load([]string{
		"--data-dir", dataDir,
		"--oidc-enabled",
		"--oidc-issuer", "http://127.0.0.1:8080/realms/main",
		"--oidc-client-id", "beamfall-web",
		"--oidc-redirect-url", "http://localhost:8090/api/web/oidc/callback",
	}, noEnv)
	if err == nil {
		t.Fatal("expected plain http loopback refusal without allow-insecure-loopback")
	}

	// Valid loopback configuration + env/flag overrides.
	cfg, err = Load([]string{
		"--data-dir", dataDir,
		"--oidc-enabled",
		"--oidc-provider-name", "Authentik",
		"--oidc-issuer", "http://127.0.0.1:8080/realms/main",
		"--oidc-client-id", "beamfall-web",
		"--oidc-client-secret", "oidc-fixture-secret", // #nosec G101 -- test fixture
		"--oidc-redirect-url", "http://localhost:8090/api/web/oidc/callback",
		"--oidc-scopes", "openid,profile,email,groups",
		"--oidc-allow-insecure-loopback",
	}, noEnv)
	if err != nil {
		t.Fatalf("Load loopback OIDC: %v", err)
	}
	if !cfg.OIDC.Enabled || !cfg.OIDC.AllowInsecureLoopback {
		t.Fatalf("OIDC flags not applied: %+v", cfg.OIDC)
	}
	if cfg.OIDC.ProviderName != "Authentik" || cfg.OIDC.ClientSecret != "oidc-fixture-secret" {
		t.Fatalf("unexpected provider/secret: %q", cfg.OIDC.ProviderName)
	}
	if !reflect.DeepEqual(cfg.OIDC.Scopes, []string{"openid", "profile", "email", "groups"}) {
		t.Fatalf("OIDC.Scopes = %v, want groups added", cfg.OIDC.Scopes)
	}

	// Valid HTTPS configuration via environment variables.
	envMap := map[string]string{
		"BEAMFALL_OIDC_ENABLED":       "true",
		"BEAMFALL_OIDC_PROVIDER_NAME": "Pocket ID",
		"BEAMFALL_OIDC_ISSUER":        "https://id.example.com",
		"BEAMFALL_OIDC_CLIENT_ID":     "beamfall",
		"BEAMFALL_OIDC_REDIRECT_URL":  "https://media.example.com/api/web/oidc/callback",
		"BEAMFALL_OIDC_SCOPES":        "openid,email",
	}
	cfg, err = Load([]string{"--data-dir", dataDir}, func(k string) (string, bool) {
		v, ok := envMap[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("Load HTTPS OIDC env: %v", err)
	}
	if !cfg.OIDC.Enabled || cfg.OIDC.ProviderName != "Pocket ID" || cfg.OIDC.Issuer != "https://id.example.com" {
		t.Fatalf("unexpected env OIDC config: %+v", cfg.OIDC)
	}
}

func TestParseStallDiagnosis(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		want    StallDiagnosisConfig
		wantErr bool
	}{
		{name: "defaults on", want: StallDiagnosisConfig{Enabled: true, Interval: 15 * time.Second, Retention: 6 * time.Hour}},
		{
			name: "off",
			env:  map[string]string{"BEAMFALL_STALL_DIAGNOSIS": "off"},
			want: StallDiagnosisConfig{Enabled: false, Interval: 15 * time.Second, Retention: 6 * time.Hour},
		},
		{
			name: "tuned",
			env: map[string]string{
				"BEAMFALL_STALL_DIAGNOSIS_INTERVAL":    "30s",
				"BEAMFALL_STALL_DIAGNOSIS_RETENTION":   "24h",
				"BEAMFALL_STALL_DIAGNOSIS_UPLOAD_MBPS": "40",
			},
			want: StallDiagnosisConfig{Enabled: true, Interval: 30 * time.Second, Retention: 24 * time.Hour, UploadMbps: 40},
		},
		{name: "bad switch", env: map[string]string{"BEAMFALL_STALL_DIAGNOSIS": "maybe"}, wantErr: true},
		{name: "interval too short", env: map[string]string{"BEAMFALL_STALL_DIAGNOSIS_INTERVAL": "1s"}, wantErr: true},
		{name: "retention too long", env: map[string]string{"BEAMFALL_STALL_DIAGNOSIS_RETENTION": "100h"}, wantErr: true},
		{name: "bad duration", env: map[string]string{"BEAMFALL_STALL_DIAGNOSIS_RETENTION": "soon"}, wantErr: true},
		{name: "negative upload", env: map[string]string{"BEAMFALL_STALL_DIAGNOSIS_UPLOAD_MBPS": "-1"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load([]string{"--data-dir", t.TempDir()}, func(name string) (string, bool) {
				v, ok := tc.env[name]
				return v, ok
			})
			if tc.wantErr {
				if err == nil {
					t.Fatal("Load accepted an invalid stall diagnosis setting")
				}
				return
			}
			if err != nil {
				t.Fatalf("Load returned error: %v", err)
			}
			if cfg.StallDiagnosis != tc.want {
				t.Fatalf("StallDiagnosis = %+v, want %+v", cfg.StallDiagnosis, tc.want)
			}
		})
	}
}

func TestLoadHLSOnDemand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, env, flag string
		want            bool
		invalid         string
	}{
		{name: "default"},
		{name: "environment", env: "true", want: true},
		{name: "flag", flag: "--hls-on-demand", want: true},
		{name: "override", env: "true", flag: "--hls-on-demand=false"},
		{name: "invalid environment", env: "maybe", invalid: "BEAMFALL_HLS_ON_DEMAND"},
		{name: "invalid flag", flag: "--hls-on-demand=maybe", invalid: "hls-on-demand"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{"--data-dir", t.TempDir()}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			cfg, err := Load(args, func(key string) (string, bool) {
				if key == "BEAMFALL_HLS_ON_DEMAND" && tc.env != "" {
					return tc.env, true
				}
				return "", false
			})
			if tc.invalid != "" {
				if err == nil || !strings.Contains(err.Error(), tc.invalid) {
					t.Fatalf("expected HLS on-demand error, got %v", err)
				}
				return
			}
			if err != nil || cfg.HLSOnDemand != tc.want {
				t.Fatalf("HLSOnDemand = %t, want %t, err = %v", cfg.HLSOnDemand, tc.want, err)
			}
		})
	}
}
