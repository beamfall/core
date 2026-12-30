package app

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
)

// Test sentinels standing in for a Podcast Index pair; not credentials.
const (
	testIndexKey   = "index-key-sentinel"    // #nosec G101 -- a test sentinel, not a credential
	testIndexPairB = "index-pair-b-sentinel" // test sentinel
)

func TestPluginSecretsScopeRefsToThePlugin(t *testing.T) {
	t.Parallel()
	files := secretFiles{dir: t.TempDir()}
	secrets := pluginSecrets{pluginID: "podcasts", source: newFeedDirectoryCredentials(withBundledCredentials(files, ""))}
	if err := secrets.SetSecret("podcast-index-key", testIndexKey); err != nil {
		t.Fatalf("SetSecret through the feed directory source: %v", err)
	}
	scoped := plugin.ScopedCredentialRef("podcasts", "podcast-index-key")
	if got, err := files.Secret(scoped); err != nil || got != testIndexKey {
		t.Fatalf("scoped file = %q, %v; want the saved key", got, err)
	}
	if _, err := files.Secret("podcast-index-key"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("raw file err = %v, want it never written", err)
	}
	if got, err := secrets.Secret("podcast-index-key"); err != nil || got != testIndexKey {
		t.Fatalf("Secret = %q, %v", got, err)
	}
	// Another plugin's ref of the same name is a different store entry.
	if _, err := (pluginSecrets{pluginID: "other", source: files}).Secret("podcast-index-key"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("other plugin read err = %v, want not found", err)
	}
	if _, err := secrets.Secret("../escape"); err == nil {
		t.Fatal("an unscopable ref was read")
	}
}

type readOnlySecrets struct{}

func (readOnlySecrets) Secret(string) (string, error) { return "", fs.ErrNotExist }

func TestPluginSecretsRefuseWritesToAReadOnlySource(t *testing.T) {
	t.Parallel()
	err := pluginSecrets{pluginID: "podcasts", source: readOnlySecrets{}}.SetSecret("podcast-index-key", testIndexKey)
	if err == nil || strings.Contains(err.Error(), testIndexKey) {
		t.Fatalf("err = %v, want a read-only refusal without the value", err)
	}
}

func writeRawSecret(t *testing.T, files secretFiles, ref, value string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(files.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files.dir, ref), []byte(value+"\n"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(files.dir, ref), mode); err != nil {
		t.Fatal(err)
	}
}

func TestMigratePluginCredentialRefsMovesRawSecretsToPluginScope(t *testing.T) {
	t.Parallel()
	files := secretFiles{dir: t.TempDir()}
	keyScoped := plugin.ScopedCredentialRef("podcasts", "podcast-index-key")
	secretScoped := plugin.ScopedCredentialRef("podcasts", "podcast-index-secret")
	// key: raw only, moves. secret: raw and scoped, the scoped one wins.
	writeRawSecret(t, files, "podcast-index-key", testIndexKey, 0o600)
	writeRawSecret(t, files, "podcast-index-secret", "stale-raw-sentinel", 0o600)
	writeRawSecret(t, files, secretScoped, testIndexPairB, 0o600)
	var logs bytes.Buffer
	migratePluginCredentialRefs(files, "podcasts", []string{"podcast-index-secret", "podcast-index-key", "absent-ref"}, slog.New(slog.NewTextHandler(&logs, nil)))

	if got, err := files.Secret(keyScoped); err != nil || got != testIndexKey {
		t.Fatalf("scoped key = %q, %v; want the raw key moved", got, err)
	}
	if got, err := files.Secret(secretScoped); err != nil || got != testIndexPairB {
		t.Fatalf("scoped secret = %q, %v; want the scoped value kept", got, err)
	}
	for _, raw := range []string{"podcast-index-key", "podcast-index-secret"} {
		if _, err := files.Secret(raw); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("raw %s err = %v, want it removed", raw, err)
		}
	}
	for _, value := range []string{testIndexKey, testIndexPairB, "stale-raw-sentinel"} {
		if strings.Contains(logs.String(), value) {
			t.Fatalf("migration log carries a secret: %s", logs.String())
		}
	}
	// A second run finds nothing to do.
	logs.Reset()
	migratePluginCredentialRefs(files, "podcasts", []string{"podcast-index-key", "podcast-index-secret"}, slog.New(slog.NewTextHandler(&logs, nil)))
	if got, err := files.Secret(keyScoped); err != nil || got != testIndexKey {
		t.Fatalf("scoped key after rerun = %q, %v", got, err)
	}
}

func TestMigratePluginCredentialRefsLeavesAnUnreadableSecret(t *testing.T) {
	t.Parallel()
	files := secretFiles{dir: t.TempDir()}
	writeRawSecret(t, files, "podcast-index-key", testIndexKey, 0o644)
	var logs bytes.Buffer
	migratePluginCredentialRefs(files, "podcasts", []string{"podcast-index-key"}, slog.New(slog.NewTextHandler(&logs, nil)))
	if _, err := os.Stat(filepath.Join(files.dir, "podcast-index-key")); err != nil {
		t.Fatalf("unreadable raw secret was touched: %v", err)
	}
	if _, err := files.Secret(plugin.ScopedCredentialRef("podcasts", "podcast-index-key")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scoped err = %v, want nothing written from an unreadable secret", err)
	}
	if !strings.Contains(logs.String(), "podcast-index-key") || strings.Contains(logs.String(), testIndexKey) {
		t.Fatalf("log = %s, want the ref named and the value absent", logs.String())
	}
}

// The feed searcher hook gets a writable source scoped to its plugin, so
// setFeedDirectoryCredential saves where a podcasts setup field reads.
func TestActiveFeedSearcherSecretsAreWritableAndScoped(t *testing.T) {
	t.Parallel()
	bundle := testBundle("podcasts")
	bundle.Scrapers = []plugin.ScraperSpec{{ID: "directory", DisplayName: plugin.L("Directory"), Kind: "exif"}}
	registry, err := plugin.NewRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	files := secretFiles{dir: t.TempDir()}
	var got SecretSource
	activeFeedSearcher(registry, &FeedSearcherHook{
		PluginID:          "podcasts",
		RequiredScraperID: "directory",
		New: func(_ *scrape.Engine, secrets SecretSource, _ string, _ FeedSearcherOptions) graph.FeedSearcher {
			got = secrets
			return inertFeedSearcher{}
		},
	}, nil, newFeedDirectoryCredentials(withBundledCredentials(files, "")), "", FeedSearcherOptions{})
	writer, ok := got.(secretSetter)
	if !ok {
		t.Fatalf("hook secrets %T are read-only", got)
	}
	if err := writer.SetSecret("podcast-index-key", testIndexKey); err != nil {
		t.Fatalf("SetSecret: %v", err)
	}
	if value, err := files.Secret(plugin.ScopedCredentialRef("podcasts", "podcast-index-key")); err != nil || value != testIndexKey {
		t.Fatalf("scoped file = %q, %v", value, err)
	}
}
