package app

import (
	"crypto/rand"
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
	if key, err := os.ReadFile(path); err == nil && len(key) >= 16 { // #nosec G304 -- path is DataDir + fixed secret filename
		return key
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		err = os.WriteFile(path, key, 0o600)
		if err == nil {
			return key
		}
	}
	if logger != nil {
		logger.Warn("attestation status disk cache disabled: cannot store its key")
	}
	return nil
}
