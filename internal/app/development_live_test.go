//go:build beamfall_dev_live && !beamfall_appstore

package app

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/store"
)

func TestDevelopmentLiveReleaseStamp(t *testing.T) {
	version := capabilities.ReleaseVersion
	t.Cleanup(func() { capabilities.ReleaseVersion = version })
	capabilities.ReleaseVersion = "v1.4.0"
	hooks := Hooks{}
	if bundles := DevelopmentBundles(nil, &hooks); len(bundles) != 0 || hooks.LiveSourceProviders[devPlugin] != nil {
		t.Fatal("release-stamped build registered Live TV Dev")
	}
}

func TestDevelopmentLiveUpgrade(t *testing.T) {
	ctx := t.Context()
	cfg := testConfig(t)
	cfg.SeedProfile = "demo"
	start := func() *App {
		hooks := Hooks{}
		bundles := DevelopmentBundles(nil, &hooks)
		a, err := New(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), bundles, hooks)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	t.Setenv("BEAMFALL_DEV_LIVE_SEED", "1")
	first := start()
	refresh := func(a *App) {
		t.Helper()
		if err := a.RefreshDevelopmentLive(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sources := func(a *App) []store.MediaID {
		t.Helper()
		filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
		rows, err := a.store.LiveSources(ctx, filter, devLibrary)
		if err != nil || len(rows) != 3 {
			t.Fatalf("sources: %d (%v)", len(rows), err)
		}
		ids := make([]store.MediaID, 0, 3)
		for _, s := range rows {
			ids = append(ids, s.MediaID)
		}
		return ids
	}
	refresh(first)
	ids := sources(first)
	for _, id := range []store.ProfileID{"profile-demo-default", "profile-demo-managed"} {
		p, err := first.store.Profile(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(p.Library, devLibrary) != p.IsOwner {
			t.Fatal("unexpected development grant")
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BEAMFALL_DEV_LIVE_SEED", "")
	second := start()
	defer func() { _ = second.Close() }()
	refresh(second)
	if !slices.Equal(ids, sources(second)) {
		t.Fatal("upgrade replaced channels")
	}
	t.Setenv("BEAMFALL_DEV_LIVE_SEED", "1")
	if err := second.store.DeleteLibrary(ctx, devLibrary); err != nil {
		t.Fatal(err)
	}
	refresh(second)
	if _, err := second.store.PurgeLibrary(ctx, devLibrary); err != nil {
		t.Fatal(err)
	}
	refresh(second)
	assertNoDevLibrary(t, ctx, second)
}

func assertNoDevLibrary(t *testing.T, ctx context.Context, a *App) {
	t.Helper()
	libs, err := a.store.Libraries(ctx, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, lib := range libs {
		if lib.PluginID != nil && *lib.PluginID == devPlugin {
			t.Fatalf("recreated removed fixture %s", lib.ID)
		}
	}
}
