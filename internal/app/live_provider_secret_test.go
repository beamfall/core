package app

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
)

type liveSecretMap map[string]string

func (s liveSecretMap) Secret(ref string) (string, error) {
	value, ok := s[ref]
	if !ok {
		return "", errors.New("missing secret")
	}
	return value, nil
}

func (s liveSecretMap) SecretLimited(ref string, maxBytes int64) (string, error) {
	value, err := s.Secret(ref)
	if err != nil {
		return "", err
	}
	if int64(len(value)) > maxBytes {
		return "", errors.New("secret too large")
	}
	return value, nil
}

type liveDocumentFetcherStub struct{}

func (liveDocumentFetcherStub) FetchDocumentLimited(context.Context, string, map[string]string, int64, func() error) ([]byte, *url.URL, error) {
	return nil, nil, errors.New("unused")
}

func TestSecretLiveSourceProviderFactoryKeepsConfigOpaqueAndLibraryBound(t *testing.T) {
	t.Parallel()
	const raw = `{"playlist":"https://viewer:secret@example.test/list"}` //nolint:gosec // G101: synthetic credential URL fixture for opaque config test
	libraryID := store.LibraryID("library-live")
	ref := liveSourceSecretRef("live-plugin", libraryID)
	if ref == liveSourceSecretRef("live-plugin", "library-other") || ref == liveSourceSecretRef("other-plugin", libraryID) || strings.Contains(ref, string(libraryID)) || len(ref) > 64 {
		t.Fatalf("secret ref is not bounded and library-bound: %q", ref)
	}
	var received string
	var receivedFetcher LiveSourceDocumentFetcher
	builders := map[string]LiveSourceProviderBuilder{
		"live-plugin": func(config []byte, fetcher LiveSourceDocumentFetcher) (plugin.LiveSourceProvider, error) {
			received = string(config)
			receivedFetcher = fetcher
			return sdkFixtureProvider{}, nil
		},
	}
	fetcher := liveDocumentFetcherStub{}
	factories := secretLiveSourceProviderFactories(builders, liveSecretMap{ref: raw}, fetcher)
	provider, err := factories["live-plugin"](libraryID)
	if err != nil || provider == nil {
		t.Fatalf("factory = %T, %v", provider, err)
	}
	if received != raw || receivedFetcher != fetcher {
		t.Fatalf("builder received config/fetcher = %q/%T", received, receivedFetcher)
	}
	if _, err := factories["live-plugin"]("library-other"); !errors.Is(err, errLiveSourceConfigUnavailable) {
		t.Fatalf("other Library = %v", err)
	}
}

func TestSecretLiveSourceProviderFactoryRedactsBuilderFailure(t *testing.T) {
	t.Parallel()
	const secret = "do-not-leak-this-endpoint"
	libraryID := store.LibraryID("library-live")
	factories := secretLiveSourceProviderFactories(map[string]LiveSourceProviderBuilder{
		"live-plugin": func([]byte, LiveSourceDocumentFetcher) (plugin.LiveSourceProvider, error) {
			return nil, errors.New("invalid " + secret)
		},
	}, liveSecretMap{liveSourceSecretRef("live-plugin", libraryID): secret}, liveDocumentFetcherStub{})
	_, err := factories["live-plugin"](libraryID)
	if !errors.Is(err, errLiveSourceConfigInvalid) || strings.Contains(err.Error(), secret) {
		t.Fatalf("builder error = %q", err)
	}
}

func TestMergeLiveSourceProviderFactoriesRejectsAmbiguousOwner(t *testing.T) {
	t.Parallel()
	factory := func(store.LibraryID) (plugin.LiveSourceProvider, error) { return sdkFixtureProvider{}, nil }
	if _, err := mergeLiveSourceProviderFactories(map[string]LiveSourceProviderFactory{"live": factory}, map[string]LiveSourceProviderFactory{"live": factory}); err == nil {
		t.Fatal("duplicate live provider factory accepted")
	}
}

func TestSecretLiveSourceProviderFactoryBoundsConfigBeforeBuilder(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	libraryID := store.LibraryID("library-live")
	ref := liveSourceSecretRef("live-plugin", libraryID)
	if err := os.WriteFile(filepath.Join(dir, ref), make([]byte, maxLiveSourceConfigBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	called := false
	factories := secretLiveSourceProviderFactories(map[string]LiveSourceProviderBuilder{
		"live-plugin": func([]byte, LiveSourceDocumentFetcher) (plugin.LiveSourceProvider, error) {
			called = true
			return sdkFixtureProvider{}, nil
		},
	}, secretFiles{dir: dir}, liveDocumentFetcherStub{})
	if _, err := factories["live-plugin"](libraryID); !errors.Is(err, errLiveSourceConfigUnavailable) {
		t.Fatalf("oversized config = %v", err)
	}
	if called {
		t.Fatal("builder received oversized config")
	}
}

func TestSecretLimitedRejectsSymlinkAndOverPermissiveConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := secretFiles{dir: dir}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := files.SecretLimited("link", 64); err == nil {
		t.Fatal("symlinked config accepted")
	}
	open := filepath.Join(dir, "open")
	if err := os.WriteFile(open, []byte("secret"), 0o644); err != nil { //nolint:gosec // G306: intentional world-readable fixture to verify permission rejection
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o644); err != nil { //nolint:gosec // G302: intentional world-readable mode to verify permission rejection
		t.Fatal(err)
	}
	if _, err := files.SecretLimited("open", 64); err == nil {
		t.Fatal("over-permissive config accepted")
	}
}

func TestSecretLimitedRejectsFinalComponentSwap(t *testing.T) {
	dir := t.TempDir()
	files := secretFiles{dir: dir}
	path := filepath.Join(dir, "config")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(path, []byte("approved"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("attacker-controlled"), 0o600); err != nil {
		t.Fatal(err)
	}
	originalOpen := openBoundedSecretFile
	openBoundedSecretFile = func(root *os.Root, ref string) (*os.File, error) {
		// Keep the approved inode linked so a fast delete/create cannot reuse its
		// identity and make the test filesystem report a false SameFile match.
		if err := os.Rename(path, path+".held"); err != nil {
			return nil, err
		}
		if err := os.Symlink(outside, path); err != nil {
			return nil, err
		}
		return originalOpen(root, ref)
	}
	t.Cleanup(func() { openBoundedSecretFile = originalOpen })

	if secret, err := files.SecretLimited("config", 64); err == nil {
		t.Fatalf("symlink swap returned %q", secret)
	}
}

func TestSecretLimitedRejectsRegularFileSwap(t *testing.T) {
	dir := t.TempDir()
	files := secretFiles{dir: dir}
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte("approved"), 0o600); err != nil {
		t.Fatal(err)
	}
	originalOpen := openBoundedSecretFile
	openBoundedSecretFile = func(root *os.Root, ref string) (*os.File, error) {
		if err := os.Rename(path, path+".held"); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
			return nil, err
		}
		return originalOpen(root, ref)
	}
	t.Cleanup(func() { openBoundedSecretFile = originalOpen })

	if secret, err := files.SecretLimited("config", 64); err == nil {
		t.Fatalf("regular-file swap returned %q", secret)
	}
}
