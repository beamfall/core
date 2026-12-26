package app

import (
	"crypto/rand"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/internal/offlinepack"
)

// androidAttestAllowedAppsEnv lists comma-separated "<package>=<signing cert
// SHA-256 hex>" entries the Android attestation verifier accepts. An empty list
// disables new Android registrations.
const androidAttestAllowedAppsEnv = "BEAMFALL_ANDROID_ATTEST_APPS"

func androidAllowedApplications(logger *slog.Logger) []offlinepack.AndroidApplication {
	var out []offlinepack.AndroidApplication
	for _, part := range strings.Split(os.Getenv(androidAttestAllowedAppsEnv), ",") {
		name, digest, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(digest) == "" {
			if strings.TrimSpace(part) != "" && logger != nil {
				logger.Warn("ignoring malformed android attestation app entry", "env", androidAttestAllowedAppsEnv)
			}
			continue
		}
		out = append(out, offlinepack.AndroidApplication{Package: strings.TrimSpace(name), SigningCertSHA256: strings.TrimSpace(digest)})
	}
	return out
}

// attestationStatusCacheKey returns the secret that authenticates the
// attestation status disk cache, creating it (0600) on first use. A failure
// disables the cache: the source then keeps its list in memory only.
func attestationStatusCacheKey(dir string, logger *slog.Logger) []byte {
	if dir == "" {
		return nil
	}
	path := filepath.Join(dir, "secrets", "attestation-status-cache.key")
	existing, err := os.ReadFile(path) // #nosec G304 -- path is DataDir + fixed secret filename
	if err == nil && len(existing) >= 16 {
		return existing
	}
	// Replacing a key that could not be read would orphan the files it signed.
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		if logger != nil {
			logger.Warn("attestation status disk cache disabled: cannot read its key", "error", err)
		}
		return nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		// Durable before anything is signed with it.
		err = offlinepack.WriteFileDurably(path, key)
		if err == nil {
			return key
		}
	}
	if logger != nil {
		logger.Warn("attestation status disk cache disabled: cannot store its key")
	}
	return nil
}

// openVerifiedDeviceKeys opens the persisted device key registrations. A
// rejected store is moved aside; on any other error registration stays
// unavailable until a restart, with the file untouched.
func openVerifiedDeviceKeys(dir string, logger *slog.Logger) *offlinepack.VerifiedDeviceKeyRegistry {
	reg, aside, err := offlinepack.OpenVerifiedDeviceKeyRegistry(
		filepath.Join(dir, "verified-device-keys.json"),
		attestationStatusCacheKey(dir, logger),
	)
	if err != nil {
		logger.Warn("verified device key registry load failed; device key registration is unavailable", "error", err)
		reg, _ = offlinepack.NewVerifiedDeviceKeyRegistry("", nil)
	}
	if aside != "" {
		logger.Warn("verified device key registry rejected and moved aside; devices must register again", "moved_to", aside)
	}
	return reg
}
