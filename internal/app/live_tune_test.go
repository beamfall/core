package app

import (
	"context"
	"errors"
	"testing"

	"github.com/beamfall/core/internal/liveguide"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

// tuningProvider resolves one locator to a fixed origin.
type tuningProvider struct {
	sdkFixtureProvider
	locator string
	origin  sdk.LiveOrigin
}

func (p tuningProvider) Resolve(_ context.Context, locator string) (sdk.LiveOrigin, error) {
	if locator != p.locator {
		return sdk.LiveOrigin{}, sdk.ErrUnknownLocator
	}
	return p.origin, nil
}

func TestLiveTuneResolverAsksTheLibraryPluginAtTuneTime(t *testing.T) {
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
	want := sdk.LiveOrigin{URL: "https://origin.example.com/tuner-a/2.ts"}
	var asked []store.LibraryID
	factory := func(id store.LibraryID) (plugin.LiveSourceProvider, error) {
		asked = append(asked, id)
		return tuningProvider{locator: "tuner-a/2", origin: want}, nil
	}
	resolver := liveTuneResolver{providers: liveGuideProviders{st: st, registry: registry, factories: map[string]LiveSourceProviderFactory{
		"live-plugin":  factory,
		"plain-plugin": factory,
	}}}

	got, err := resolver.ResolveLive(ctx, liveLib.ID, "tuner-a/2")
	if err != nil || got.URL != want.URL {
		t.Fatalf("ResolveLive = %+v, %v; want %s", got, err, want.URL)
	}
	if _, err := resolver.ResolveLive(ctx, liveLib.ID, "tuner-a/9"); !errors.Is(err, sdk.ErrUnknownLocator) {
		t.Fatalf("unknown locator = %v, want ErrUnknownLocator", err)
	}
	if _, err := resolver.ResolveLive(ctx, plainLib.ID, "tuner-a/2"); !errors.Is(err, liveguide.ErrNoProvider) {
		t.Fatalf("ineligible plugin = %v, want ErrNoProvider", err)
	}
	if len(asked) != 2 || asked[0] != liveLib.ID {
		t.Fatalf("factory asked for %v, want the live Library only", asked)
	}
}
