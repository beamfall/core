package app

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"log/slog"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/capabilities"
)

func TestOfflinePackAttestationVerifierRequiresAndroidAllowlist(t *testing.T) {
	for _, config := range []string{"", "malformed"} {
		t.Setenv(androidAttestAllowedAppsEnv, config)
		verifier, err := offlinePackAttestationVerifier(nil, slog.Default(), nil, nil, "", "")
		if err != nil {
			t.Fatal(err)
		}
		err = verifier.VerifyDeviceKey(t.Context(), "device", nil, []byte{0x30})
		if err == nil || !strings.Contains(err.Error(), "android key attestation is not configured") {
			t.Fatalf("allowlist %q failed to disable Android registration: %v", config, err)
		}
	}
}

func TestOfflinePackAttestationVerifierApplePolicy(t *testing.T) {
	prevVersion := capabilities.ReleaseVersion
	t.Cleanup(func() { capabilities.ReleaseVersion = prevVersion })

	deviceKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	minimalCBOR := []byte{0xa1, 0x63, 'f', 'm', 't', 0x60}

	t.Run("release build ignores dev opt-in", func(t *testing.T) {
		capabilities.ReleaseVersion = "v1.0.0"
		t.Setenv(devAppleAttestationEnv, "1")
		if appleDevAttestationAllowed(capabilities.ReleaseVersion, slog.Default()) {
			t.Fatal("release build accepted Apple dev attestation opt-in")
		}
	})

	t.Run("development build honors dev opt-in", func(t *testing.T) {
		capabilities.ReleaseVersion = "development"
		t.Setenv(devAppleAttestationEnv, "1")
		if !appleDevAttestationAllowed(capabilities.ReleaseVersion, slog.Default()) {
			t.Fatal("development build rejected explicit Apple dev attestation opt-in")
		}
	})

	t.Run("development+src build honors dev opt-in", func(t *testing.T) {
		capabilities.ReleaseVersion = "development+src.d65e4d9368c1"
		t.Setenv(devAppleAttestationEnv, "1")
		if !appleDevAttestationAllowed(capabilities.ReleaseVersion, slog.Default()) {
			t.Fatal("development+src build rejected explicit Apple dev attestation opt-in")
		}
	})

	t.Run("empty app IDs fails closed on Apple attestation", func(t *testing.T) {
		capabilities.ReleaseVersion = "development"
		t.Setenv(appleAttestAllowedAppIDsEnv, "")
		verifier, err := offlinePackAttestationVerifier(nil, slog.Default(), nil, nil, "", "")
		if err != nil {
			t.Fatalf("offlinePackAttestationVerifier startup failed: %v", err)
		}
		if err := verifier.VerifyDeviceKey(context.Background(), "device-1", deviceKey.PublicKey().Bytes(), minimalCBOR); err == nil {
			t.Fatal("expected Apple attestation failure when allowed app IDs are unconfigured")
		}
	})

	t.Run("no default allowlist reaches the verifier options", func(t *testing.T) {
		// CORE-3585: the case above stops at the empty fmt before identity
		// binding runs, so it cannot see a wired-in default allowlist. Assert
		// the options the app builds instead.
		capabilities.ReleaseVersion = "development"
		t.Setenv(appleAttestAllowedAppIDsEnv, "")
		if got := appleAppAttestOptions(slog.Default()).AllowedAppIDs; len(got) != 0 {
			t.Fatalf("AllowedAppIDs = %#v with the env unset, want none", got)
		}
		t.Setenv(appleAttestAllowedAppIDsEnv, "TEAM1.com.beamfall.mobile")
		if got := appleAppAttestOptions(slog.Default()).AllowedAppIDs; len(got) != 1 || got[0] != "TEAM1.com.beamfall.mobile" {
			t.Fatalf("AllowedAppIDs = %#v, want exactly the configured ID", got)
		}
	})

	t.Run("configured app IDs parse comma separated values", func(t *testing.T) {
		t.Setenv(appleAttestAllowedAppIDsEnv, " T3Y5YFTYRN.com.beamfall.mobile , , TEAM2.com.beamfall.tv ")
		got := appleAllowedAppIDs()
		if len(got) != 2 || got[0] != "T3Y5YFTYRN.com.beamfall.mobile" || got[1] != "TEAM2.com.beamfall.tv" {
			t.Fatalf("appleAllowedAppIDs() = %#v", got)
		}
	})
}
