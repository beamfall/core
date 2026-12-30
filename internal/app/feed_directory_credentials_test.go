package app

import (
	"errors"
	"io/fs"
	"testing"

	"github.com/beamfall/core/internal/plugin"
)

const testPIPairs = "podcast-index-key=bundled-key,podcast-index-secret=bundled-secret"

// TestFeedDirectoryCredentialsSourceBuildResolvesNoPair: a build without the
// release-injected pair resolves neither half, so the searcher sends no
// Podcast Index request (CORE-3005).
func TestFeedDirectoryCredentialsSourceBuildResolvesNoPair(t *testing.T) {
	t.Parallel()
	creds := newFeedDirectoryCredentials(withBundledCredentials(secretFiles{dir: t.TempDir()}, ""))
	for _, ref := range []string{"podcast-index-key", "podcast-index-secret"} {
		if got, err := creds.Secret(ref); !errors.Is(err, fs.ErrNotExist) || got != "" {
			t.Fatalf("Secret(%s) = %q, %v; want not-exist on a source build", ref, got, err)
		}
	}
}

// TestFeedDirectoryCredentialsIgnoreBundledPair: Podcast Index keys are
// per-operator only (PI ToS v1.1 4.2.1, CORE-4266). A pair injected through
// BundledCredentials never resolves; only the operator's secure store counts,
// so an operator key is never signed with a bundled secret.
func TestFeedDirectoryCredentialsIgnoreBundledPair(t *testing.T) {
	t.Parallel()
	files := secretFiles{dir: t.TempDir()}
	creds := newFeedDirectoryCredentials(withBundledCredentials(files, testPIPairs))
	assertNoPair(t, creds)

	if err := files.SetSecret("podcast-index-key", "operator-key"); err != nil {
		t.Fatal(err)
	}
	if got, err := creds.Secret("podcast-index-key"); err != nil || got != "operator-key" {
		t.Fatalf("key = %q, %v; want operator-key", got, err)
	}
	if got, err := creds.Secret("podcast-index-secret"); !errors.Is(err, fs.ErrNotExist) || got != "" {
		t.Fatalf("secret with only an operator key = %q, %v; want missing, never the bundled secret", got, err)
	}

	if err := files.SetSecret("podcast-index-secret", "operator-secret"); err != nil {
		t.Fatal(err)
	}
	assertPair(t, creds, "operator-key", "operator-secret")

	for _, ref := range []string{"podcast-index-key", "podcast-index-secret"} {
		if err := files.SetSecret(ref, ""); err != nil {
			t.Fatal(err)
		}
	}
	assertNoPair(t, creds)
}

// TestFeedDirectoryCredentialsIgnoreBundledScopedPair: the searcher hook reads
// its refs scoped to its plugin (CORE-4277). A pair bundled under the scoped
// refs never resolves either (CORE-4266); the operator's scoped files do.
func TestFeedDirectoryCredentialsIgnoreBundledScopedPair(t *testing.T) {
	t.Parallel()
	files := secretFiles{dir: t.TempDir()}
	key := plugin.ScopedCredentialRef("podcasts", "podcast-index-key")
	secret := plugin.ScopedCredentialRef("podcasts", "podcast-index-secret")
	creds := pluginSecrets{pluginID: "podcasts", source: newFeedDirectoryCredentials(withBundledCredentials(files, key+"=bundled-key,"+secret+"=bundled-secret"))}
	for _, ref := range []string{"podcast-index-key", "podcast-index-secret"} {
		if got, err := creds.Secret(ref); !errors.Is(err, fs.ErrNotExist) || got != "" {
			t.Fatalf("Secret(%s) = %q, %v; want not-exist: no bundled Podcast Index key", ref, got, err)
		}
	}
	if err := files.SetSecret(key, "operator-key"); err != nil {
		t.Fatal(err)
	}
	if err := files.SetSecret(secret, "operator-secret"); err != nil {
		t.Fatal(err)
	}
	if got, err := creds.Secret("podcast-index-key"); err != nil || got != "operator-key" {
		t.Fatalf("key = %q, %v; want operator-key", got, err)
	}
	if got, err := creds.Secret("podcast-index-secret"); err != nil || got != "operator-secret" {
		t.Fatalf("secret = %q, %v; want operator-secret", got, err)
	}
}

func assertNoPair(t *testing.T, creds feedDirectoryCredentials) {
	t.Helper()
	for _, ref := range []string{"podcast-index-key", "podcast-index-secret"} {
		if got, err := creds.Secret(ref); !errors.Is(err, fs.ErrNotExist) || got != "" {
			t.Fatalf("Secret(%s) = %q, %v; want not-exist: no bundled Podcast Index key", ref, got, err)
		}
	}
}

func assertPair(t *testing.T, creds feedDirectoryCredentials, key, secret string) {
	t.Helper()
	if got, err := creds.Secret("podcast-index-key"); err != nil || got != key {
		t.Fatalf("key = %q, %v; want %q", got, err, key)
	}
	if got, err := creds.Secret("podcast-index-secret"); err != nil || got != secret {
		t.Fatalf("secret = %q, %v; want %q", got, err, secret)
	}
}
