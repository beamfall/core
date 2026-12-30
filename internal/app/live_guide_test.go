package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/beamfall/core/internal/liveguide"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

// sdkFixtureProvider is an SDK live source provider with a fixed guide.
type sdkFixtureProvider struct {
	sources []plugin.LiveSource
	slots   []plugin.ScheduleSlot
}

func (p sdkFixtureProvider) Lineup(context.Context) ([]plugin.LiveSource, error) {
	return p.sources, nil
}

func (p sdkFixtureProvider) Schedule(_ context.Context, window plugin.ScheduleWindow) ([]plugin.ScheduleSlot, error) {
	return p.slots, nil
}

func (sdkFixtureProvider) Resolve(context.Context, string) (sdk.LiveOrigin, error) {
	return sdk.LiveOrigin{}, errors.New("not tuned in this test")
}

func TestLiveGuideRefreshThroughProviderHook(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := storetest.Open(t)
	live := testBundle("live-plugin")
	live.FeatureEligibility = append(live.FeatureEligibility, plugin.FeatureLiveSource)
	registry, err := plugin.NewRegistry([]plugin.Bundle{live, testBundle("plain-plugin")})
	if err != nil {
		t.Fatal(err)
	}
	liveLib, err := st.CreateLibrary(ctx, "Live", false, "live-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	plainLib, err := st.CreateLibrary(ctx, "Plain", false, "plain-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	fixture := sdkFixtureProvider{
		sources: []plugin.LiveSource{
			{Key: "k2", Number: "2", Title: "Two", Locator: "tuner-a/2", ArtworkRef: "https://img.example.com/2.png"},
			{Key: "k5", Number: "5", Title: "Five", Locator: "tuner-a/5"},
		},
		slots: []plugin.ScheduleSlot{
			{SourceKey: "k2", Start: now, End: now.Add(time.Hour), Title: "News"},
			{SourceKey: "k5", Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), Title: "Film"},
		},
	}
	factory := func(store.LibraryID) (plugin.LiveSourceProvider, error) { return fixture, nil }
	providers := liveGuideProviders{st: st, registry: registry, factories: map[string]LiveSourceProviderFactory{
		"live-plugin":  factory,
		"plain-plugin": factory, // not eligible: the bundle lacks the live-source feature
	}}

	jobs, err := providers.scheduleSpec().BuildJobs(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].DedupeKey != string(liveLib.ID) {
		t.Fatalf("scheduled jobs = %+v, want one for the live Library", jobs)
	}
	if _, err := providers.resolve(ctx, plainLib.ID); !errors.Is(err, liveguide.ErrNoProvider) {
		t.Fatalf("resolve ineligible plugin = %v, want ErrNoProvider", err)
	}

	allow := func(ref string) bool { return ref == "https://img.example.com/2.png" }
	handler := liveguide.Handler(st, providers.resolve, allow, func() time.Time { return now }, nil)
	if _, err := handler(ctx, jobs[0]); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	sources, err := st.LiveSources(ctx, filter, liveLib.ID)
	if err != nil || len(sources) != 2 {
		t.Fatalf("sources = %+v, %v; want 2", sources, err)
	}
	slots, err := st.ScheduleSlots(ctx, filter, liveLib.ID, now.Add(-time.Hour), now.Add(3*time.Hour))
	if err != nil || len(slots) != 2 {
		t.Fatalf("slots = %+v, %v; want 2", slots, err)
	}
	status, ok, err := st.LiveRefreshStatus(ctx, liveLib.ID)
	if err != nil || !ok || status.Failure != "" || !status.LastSuccess.Equal(now) {
		t.Fatalf("refresh status = %+v, %v, %v; want a recorded success", status, ok, err)
	}
}
