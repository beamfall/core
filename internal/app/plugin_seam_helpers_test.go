package app

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/push"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestHasApprovedWorkerGrant(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	const pid = "seam-plugin"
	if ok, err := hasApprovedWorkerGrant(ctx, st, pid, "write-files"); err != nil || ok {
		t.Fatalf("no grants = %v, %v", ok, err)
	}
	for _, g := range []store.PluginGrantRow{
		{PluginID: pid, Kind: "write-files", Approved: false, AllLibraries: true},
		{PluginID: pid, Kind: "read-catalog", Approved: true, AllLibraries: true},
		{PluginID: "other", Kind: "write-files", Approved: true, AllLibraries: true},
	} {
		if err := st.SetPluginGrant(ctx, g, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := hasApprovedWorkerGrant(ctx, st, pid, "write-files"); err != nil || ok {
		t.Fatalf("unapproved grant = %v, %v", ok, err)
	}
	if ok, err := hasApprovedWorkerGrant(ctx, st, pid, "read-catalog"); err != nil || !ok {
		t.Fatalf("approved grant = %v, %v", ok, err)
	}
}

func TestClearPluginSecretsRemovesOnlyOwnedRefs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := secretFiles{dir: filepath.Join(dir, "missing")}
	if err := files.ClearPluginSecrets("alpha"); err != nil {
		t.Fatalf("missing dir = %v", err)
	}

	files = secretFiles{dir: dir}
	owned := []string{plugin.ScopedCredentialRef("alpha", "api-key"), plugin.ScopedCredentialRef("alpha", "client-id")}
	kept := []string{plugin.ScopedCredentialRef("beta", "api-key"), "unscoped-ref"}
	for _, ref := range append(append([]string{}, owned...), kept...) {
		// #nosec G304 -- test-only secret fixtures inside t.TempDir.
		if err := os.WriteFile(filepath.Join(dir, ref), []byte("test-value"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := files.ClearPluginSecrets("alpha"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range owned {
		if _, err := os.Stat(filepath.Join(dir, ref)); !os.IsNotExist(err) {
			t.Fatalf("owned secret %s survived: %v", ref, err)
		}
	}
	for _, ref := range kept {
		if _, err := os.Stat(filepath.Join(dir, ref)); err != nil {
			t.Fatalf("unrelated secret %s removed: %v", ref, err)
		}
	}
}

func TestDeclaresScraperAndPushBackendFiltering(t *testing.T) {
	t.Parallel()
	bundle := plugin.Bundle{Scrapers: []plugin.ScraperSpec{{ID: "one"}, {ID: "two"}}}
	if !declaresScraper(bundle, "two") || declaresScraper(bundle, "three") || declaresScraper(plugin.Bundle{}, "one") {
		t.Fatal("declaresScraper mismatch")
	}

	newBackend := func(SecretSource, *slog.Logger) (push.Backend, error) { return nil, nil }
	hooks := []PushBackendHook{
		{Platform: push.PlatformAPNs, New: newBackend},
		{Platform: "", New: newBackend},
		{Platform: push.PlatformFCM},
		{PluginID: "not-installed", Platform: push.PlatformFCM, New: newBackend},
	}
	got := activePushBackends(nil, hooks)
	if len(got) != 1 || got[0].Platform != push.PlatformAPNs {
		t.Fatalf("activePushBackends = %+v, want only the core APNs hook", got)
	}
}
