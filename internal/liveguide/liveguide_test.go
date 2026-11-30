package liveguide

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

var testNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// fixtureProvider is a live source provider with a fixed guide.
type fixtureProvider struct {
	sources     []livesource.Source
	slots       []livesource.Slot
	lineupErr   error
	scheduleErr error
	window      livesource.Window
}

func (p *fixtureProvider) Lineup(context.Context) ([]livesource.Source, error) {
	return p.sources, p.lineupErr
}

func (p *fixtureProvider) Schedule(_ context.Context, window livesource.Window) ([]livesource.Slot, error) {
	p.window = window
	return p.slots, p.scheduleErr
}

func fixtureGuide() *fixtureProvider {
	at := func(h int) time.Time { return testNow.Add(time.Duration(h) * time.Hour) }
	return &fixtureProvider{
		sources: []livesource.Source{
			{Key: "k2", Number: "2", Title: "Two", Locator: "tuner-a/2", ArtworkRef: "https://img.example.com/2.png"},
			{Key: "k5", Number: "5", Title: "Five", Locator: "tuner-a/5", ArtworkRef: "http://origin.local/5.png"},
		},
		slots: []livesource.Slot{
			{SourceKey: "k2", Start: at(0), End: at(1), Title: "News", ArtworkRef: "https://img.example.com/news.png"},
			{SourceKey: "k5", Start: at(1), End: at(2), Title: "Film", ArtworkRef: "rtsp://origin.local/x"},
		},
	}
}

// allowHTTPS stands in for remoteart.Proxy.Allowed.
func allowHTTPS(ref string) bool { return strings.HasPrefix(ref, "https://") }

func setup(t *testing.T) (*store.Store, store.LibraryID) {
	t.Helper()
	st := storetest.Open(t)
	library, err := st.CreateLibrary(t.Context(), "Live", false, "live-plugin", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	return st, library.ID
}

func runRefresh(t *testing.T, st *store.Store, libraryID store.LibraryID, provider Provider, at time.Time) error {
	t.Helper()
	resolve := func(_ context.Context, id store.LibraryID) (Provider, error) {
		if id != libraryID || provider == nil {
			return nil, ErrNoProvider
		}
		return provider, nil
	}
	job, err := NewJob(libraryID, at)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Handler(st, resolve, allowHTTPS, func() time.Time { return at }, nil)(t.Context(), job)
	return err
}

func TestRefreshStoresFixtureLineupAndSlots(t *testing.T) {
	st, lib := setup(t)
	provider := fixtureGuide()
	if err := runRefresh(t, st, lib, provider, testNow); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if want := livesource.RollingWindow(testNow); provider.window != want {
		t.Fatalf("schedule window = %+v, want %+v", provider.window, want)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	sources, err := st.LiveSources(t.Context(), filter, lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 {
		t.Fatalf("sources = %+v, want 2", sources)
	}
	art := map[string]string{}
	for _, src := range sources {
		art[src.Key] = src.ArtworkRef
	}
	if art["k2"] != "https://img.example.com/2.png" || art["k5"] != "" {
		t.Fatalf("source artwork = %v, want the https one kept and the refused one dropped", art)
	}
	slots, err := st.ScheduleSlots(t.Context(), filter, lib, testNow.Add(-time.Hour), testNow.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 2 {
		t.Fatalf("slots = %+v, want 2", slots)
	}
	for _, slot := range slots {
		if slot.ArtworkRef != "" && !allowHTTPS(slot.ArtworkRef) {
			t.Fatalf("slot %q stored refused artwork %q", slot.Title, slot.ArtworkRef)
		}
	}
	if provider.sources[1].ArtworkRef == "" {
		t.Fatal("refresh mutated the provider's lineup")
	}
	status, ok, err := st.LiveRefreshStatus(t.Context(), lib)
	if err != nil || !ok || status.Failure != "" || !status.LastSuccess.Equal(testNow) {
		t.Fatalf("refresh status = %+v, %v, %v", status, ok, err)
	}
}

func TestRefreshFailureKeepsLastGoodGuide(t *testing.T) {
	cases := map[string]struct {
		provider *fixtureProvider
		want     string
	}{
		"no provider":    {nil, FailureProviderUnavailable},
		"lineup error":   {&fixtureProvider{lineupErr: errors.New("dial https://user:secret@origin.local/lineup: refused")}, FailureLineup},
		"empty lineup":   {&fixtureProvider{}, FailureEmptyLineup},
		"schedule error": {&fixtureProvider{sources: fixtureGuide().sources, scheduleErr: errors.New("timeout")}, FailureSchedule},
		"invalid lineup": {&fixtureProvider{sources: []livesource.Source{{Key: "k1", Title: "No locator"}}}, FailureLineupRefused},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st, lib := setup(t)
			if err := runRefresh(t, st, lib, fixtureGuide(), testNow); err != nil {
				t.Fatalf("first refresh: %v", err)
			}
			var provider Provider
			if tc.provider != nil {
				provider = tc.provider
			}
			later := testNow.Add(DefaultInterval)
			err := runRefresh(t, st, lib, provider, later)
			if err == nil || err.Error() != "liveguide: "+tc.want {
				t.Fatalf("refresh error = %v, want the %s code alone", err, tc.want)
			}
			status, ok, err := st.LiveRefreshStatus(t.Context(), lib)
			if err != nil || !ok {
				t.Fatalf("status = %v, %v", ok, err)
			}
			want := store.LiveRefresh{LastAttempt: later, LastSuccess: testNow, Failure: tc.want, ConsecutiveFailures: 1}
			if status != want {
				t.Fatalf("status = %+v, want %+v", status, want)
			}
			sources, err := st.LiveSources(t.Context(), store.LibraryFilter{AllLibraries: true}, lib)
			if err != nil || len(sources) != 2 {
				t.Fatalf("last good lineup = %d sources, %v; want 2 kept", len(sources), err)
			}
			slots, err := st.ScheduleSlots(t.Context(), store.LibraryFilter{AllLibraries: true}, lib, testNow.Add(-time.Hour), testNow.Add(3*time.Hour))
			if err != nil || len(slots) != 2 {
				t.Fatalf("last good slots = %d, %v; want 2 kept", len(slots), err)
			}
		})
	}
}

func TestCancelledRefreshRecordsNothing(t *testing.T) {
	st, lib := setup(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	resolve := func(context.Context, store.LibraryID) (Provider, error) {
		return &fixtureProvider{lineupErr: context.Canceled}, nil
	}
	job, err := NewJob(lib, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Handler(st, resolve, allowHTTPS, func() time.Time { return testNow }, nil)(ctx, job); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, ok, err := st.LiveRefreshStatus(t.Context(), lib); err != nil || ok {
		t.Fatalf("cancelled refresh recorded a status: %v, %v", ok, err)
	}
}

func TestNewJobDedupesPerLibrary(t *testing.T) {
	job, err := NewJob("library-a", testNow)
	if err != nil || job.Kind != JobKind || job.DedupeKey != "library-a" || job.Class != store.JobClassBackground {
		t.Fatalf("job = %+v, %v", job, err)
	}
	if _, err := NewJob("", testNow); err == nil {
		t.Fatal("empty library ID accepted")
	}
}
