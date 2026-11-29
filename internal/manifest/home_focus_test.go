package manifest

import (
	"archive/zip"
	"context"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/apptest/plugintest"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestHomeFocusWeeklySchedule(t *testing.T) {
	week := compileFocusWeek([]store.HomeFocusWindow{
		{ModeID: "night", Days: []int{1}, Start: 22 * 60, End: 2 * 60},
		{ModeID: "early", Days: []int{2}, Start: 60, End: 3 * 60},
	})
	for _, tc := range []struct{ at, mode, next string }{
		{"2026-11-30T21:59:59Z", "", "2026-11-30T22:00:00Z"},
		{"2026-11-30T22:00:00Z", "night", "2026-12-01T02:00:00Z"},
		{"2026-12-01T00:00:00Z", "night", "2026-12-01T02:00:00Z"},
		{"2026-12-01T01:30:00Z", "night", "2026-12-01T02:00:00Z"},
		{"2026-12-01T02:00:00Z", "early", "2026-12-01T03:00:00Z"},
		{"2026-12-01T03:00:00Z", "", "2026-12-07T22:00:00Z"},
		{"2026-12-02T01:30:00Z", "", "2026-12-07T22:00:00Z"},
	} {
		t.Run(tc.at, func(t *testing.T) {
			assertFocusSlot(t, &week, focusInstant(t, tc.at), tc.mode, tc.next)
		})
	}
	now := focusInstant(t, "2026-12-01T00:30:00Z")
	if next := week.next(now, true); next == nil || !next.Equal(focusInstant(t, "2026-12-01T01:00:00Z")) {
		t.Fatalf("next scheduled boundary = %v, want the overlapping window's start", next)
	}
}

func TestHomeFocusDaylightSaving(t *testing.T) {
	zone, err := LoadHomeTimeZone("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	spring := compileFocusWeek([]store.HomeFocusWindow{{ModeID: "a", Days: []int{0}, Start: 120, End: 210}})
	assertFocusSlot(t, &spring, focusInstant(t, "2026-03-08T06:59:59Z").In(zone), "", "2026-03-08T07:00:00Z")
	assertFocusSlot(t, &spring, focusInstant(t, "2026-03-08T07:00:00Z").In(zone), "a", "2026-03-08T07:30:00Z")
	skipped := compileFocusWeek([]store.HomeFocusWindow{{ModeID: "a", Days: []int{0}, Start: 120, End: 150}})
	assertFocusSlot(t, &skipped, focusInstant(t, "2026-03-02T00:00:00Z").In(zone), "", "2026-03-15T06:00:00Z")

	fall := compileFocusWeek([]store.HomeFocusWindow{{ModeID: "a", Days: []int{0}, Start: 90, End: 120}})
	assertFocusSlot(t, &fall, focusInstant(t, "2026-11-01T05:30:00Z").In(zone), "a", "2026-11-01T06:00:00Z")
	assertFocusSlot(t, &fall, focusInstant(t, "2026-11-01T06:00:00Z").In(zone), "", "2026-11-01T06:30:00Z")
	assertFocusSlot(t, &fall, focusInstant(t, "2026-11-01T06:30:00Z").In(zone), "a", "2026-11-01T07:00:00Z")
}

func TestHomeFocusDaylightSavingBetweenHalfHours(t *testing.T) {
	zone, err := LoadHomeTimeZone("Pacific/Chatham")
	if err != nil {
		t.Fatal(err)
	}
	week := compileFocusWeek([]store.HomeFocusWindow{{ModeID: "a", Days: []int{0}, Start: 210, End: 240}})
	assertFocusSlot(t, &week, focusInstant(t, "2026-09-26T13:59:59Z").In(zone), "", "2026-09-26T14:00:00Z")
	assertFocusSlot(t, &week, focusInstant(t, "2026-09-26T14:00:00Z").In(zone), "a", "2026-09-26T14:15:00Z")
	assertFocusSlot(t, &week, focusInstant(t, "2026-04-04T13:59:59Z").In(zone), "a", "2026-04-04T14:00:00Z")
	assertFocusSlot(t, &week, focusInstant(t, "2026-04-04T14:00:00Z").In(zone), "", "2026-04-04T14:45:00Z")
}

func TestHomeFocusLeapYearEnd(t *testing.T) {
	// Use Go's bundled data so the test does not depend on host zoneinfo.
	root, err := exec.CommandContext(t.Context(), "go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	zones, err := zip.OpenReader(filepath.Join(strings.TrimSpace(string(root)), "lib", "time", "zoneinfo.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer zones.Close()
	const name = "America/Toronto"
	data, err := fs.ReadFile(&zones.Reader, name)
	if err != nil {
		t.Fatal(err)
	}
	zone, err := time.LoadLocationFromTZData(name, data)
	if err != nil {
		t.Fatal(err)
	}
	week := compileFocusWeek([]store.HomeFocusWindow{{ModeID: "a", Days: []int{0}, Start: 480, End: 540}})
	assertFocusSlot(t, &week, focusInstant(t, "2028-12-31T12:00:00Z").In(zone), "", "2028-12-31T13:00:00Z")
}

func assertFocusSlot(t *testing.T, week *focusWeek, at time.Time, mode, next string) {
	t.Helper()
	if got := week.slot(at).modeID; got != mode {
		t.Errorf("mode = %q, want %q", got, mode)
	}
	if got := week.next(at, false); got == nil || !got.Equal(focusInstant(t, next)) {
		t.Errorf("next = %v, want %s", got, next)
	}
}

func focusInstant(t *testing.T, value string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestHomeFocusPersistsAndExpiresAcrossClients(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	now := focusInstant(t, "2026-11-30T13:15:00Z")
	clock := func() time.Time { return now }
	service := NewService(st, clock, nil)
	scope := homeScope(t, auth.NewService(st), "session-default")
	modes := []store.HomeFocusMode{
		{ID: "commute", Name: "Commute", Destination: "listen", SectionOverrideData: store.SectionOverrideData{SectionOrder: []string{"continue-listening"}, HiddenSectionIDs: []string{"continue"}}},
		{ID: "evening", Name: "Evening"},
	}
	windows := []store.HomeFocusWindow{{ModeID: "commute", Days: []int{1}, Start: 480, End: 540}}
	if _, err := service.SaveHomeFocus(ctx, scope, modes, windows); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetHomeLayout(ctx, scope, []string{"recent"}, nil); err != nil {
		t.Fatal(err)
	}
	toronto, err := LoadHomeTimeZone("America/Toronto")
	if err != nil {
		t.Fatal(err)
	}
	serverZone, err := LoadHomeTimeZone("")
	if err != nil || serverZone != time.Local {
		t.Fatalf("omitted zone = %v, %v; want server local", serverZone, err)
	}
	doc, err := service.DocumentInZone(ctx, scope, toronto)
	if err != nil {
		t.Fatal(err)
	}
	home := layoutByID(doc, HomeLayoutID)
	if home.Focus == nil || home.Focus.ActiveMode == nil || home.Focus.ActiveMode.ID != "commute" ||
		home.Sections[0].ID != "continue-listening" ||
		slices.ContainsFunc(home.Sections, func(section Section) bool { return section.ID == "continue" }) {
		t.Fatalf("scheduled manifest Home = %+v", home)
	}
	utcHome, err := service.HomeLayoutInZone(ctx, scope, time.UTC)
	if err != nil || utcHome.Focus == nil || utcHome.Focus.ActiveMode != nil || utcHome.Entries[0].Section.ID != "recent" {
		t.Fatalf("outside window Home = %+v, %v", utcHome, err)
	}
	wantExpiry := focusInstant(t, "2026-11-30T14:00:00Z")
	state, err := service.SwitchHomeFocus(ctx, scope, "evening", toronto)
	if err != nil || !state.Manual || state.NextChangeAt == nil || !state.NextChangeAt.Equal(wantExpiry) {
		t.Fatalf("manual switch = %+v, %v", state, err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	service = NewService(st, clock, nil)
	settings, err := service.HomeFocusSettings(ctx, scope)
	if err != nil || len(settings.Modes) != 2 || len(settings.Windows) != 1 || settings.Modes[0].Destination != "listen" {
		t.Fatalf("settings after restart = %+v, %v", settings, err)
	}
	utcHome, err = service.HomeLayoutInZone(ctx, scope, time.UTC)
	if err != nil || utcHome.Focus == nil || !utcHome.Focus.Manual || utcHome.Focus.ActiveMode == nil ||
		utcHome.Focus.ActiveMode.ID != "evening" || !utcHome.Focus.NextChangeAt.Equal(wantExpiry) {
		t.Fatalf("switch after restart in a different zone = %+v, %v", utcHome.Focus, err)
	}

	now = wantExpiry
	layout, err := service.HomeLayoutInZone(ctx, scope, toronto)
	if err != nil || layout.Focus == nil || layout.Focus.Manual || layout.Focus.ActiveMode != nil {
		t.Fatalf("Home at expiry = %+v, %v", layout.Focus, err)
	}
	if _, err := service.SaveHomeFocus(ctx, scope, modes, nil); err != nil {
		t.Fatal(err)
	}
	state, err = service.SwitchHomeFocus(ctx, scope, "evening", toronto)
	if err != nil || !state.Manual || state.NextChangeAt != nil {
		t.Fatalf("switch with no schedule = %+v, %v", state, err)
	}
	state, err = service.SwitchHomeFocus(ctx, scope, "", toronto)
	if err != nil || state.Manual || state.ActiveMode != nil {
		t.Fatalf("back to schedule = %+v, %v", state, err)
	}
	profileID := string(scope.ProfileID)
	history, err := st.NavOverrideHistory(ctx, navScopeProfile, &profileID, 20)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RestoreNavOverride(ctx, navScopeProfile, &profileID, history[0].ID, now); err != nil {
		t.Fatal(err)
	}
	reverted, err := service.HomeLayoutInZone(ctx, scope, toronto)
	if err != nil || reverted.Focus == nil || reverted.Focus.Manual {
		t.Fatalf("restoring legacy history revived manual focus = %+v, %v", reverted.Focus, err)
	}
}

func TestHomeFocusConcurrentProfilePreferences(t *testing.T) {
	ctx := context.Background()
	service, authService := newTestService(t)
	scope := homeScope(t, authService, "session-default")
	var writers sync.WaitGroup
	writers.Go(func() {
		for range 5 {
			if _, err := service.SetHomeLayout(ctx, scope, []string{"recent"}, nil); err != nil {
				t.Error(err)
			}
		}
	})
	writers.Go(func() {
		for range 5 {
			if _, err := service.SaveHomeFocus(ctx, scope, []store.HomeFocusMode{{ID: "a", Name: "A"}}, nil); err != nil {
				t.Error(err)
			}
		}
	})
	writers.Go(func() {
		for range 5 {
			if _, err := service.SetHomeMediaView(ctx, scope, HomeMediaListen, time.UTC); err != nil {
				t.Error(err)
			}
		}
	})
	writers.Wait()
	data, err := service.profileNavOverride(ctx, scope)
	if err != nil || data.HomeFocus == nil || len(data.HomeFocus.Modes) != 1 ||
		data.HomeFocus.MediaViews[scope.DeviceID].View != HomeMediaListen ||
		!slices.Equal(data.LayoutSectionOverrides[HomeLayoutID].SectionOrder, []string{"recent"}) {
		t.Fatalf("profile override = %+v, %v", data, err)
	}
}

func TestHomeMediaViewPersistsPerProfileAndDevice(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	now := focusInstant(t, "2026-11-30T08:00:00Z")
	clock := func() time.Time { return now }
	service := NewService(st, clock, nil)
	scope := homeScope(t, auth.NewService(st), "session-default")
	otherDevice := scope
	otherDevice.DeviceID = "other-device"
	otherProfile := scope
	otherProfile.ProfileID = "profile-managed"
	read := func(scope auth.Scope, want string) {
		t.Helper()
		view, err := service.HomeMediaView(ctx, scope, time.UTC)
		if err != nil || view != want {
			t.Fatalf("Profile %s device %s: view = %q, %v, want %q", scope.ProfileID, scope.DeviceID, view, err, want)
		}
	}
	set := func(scope auth.Scope, view string) *HomeFocusState {
		t.Helper()
		state, err := service.SetHomeMediaView(ctx, scope, view, time.UTC)
		if err != nil || state == nil || state.MediaView != view {
			t.Fatalf("set %q: state = %+v, %v", view, state, err)
		}
		return state
	}
	set(scope, HomeMediaWatch)
	read(otherDevice, HomeMediaAll)
	set(otherDevice, HomeMediaListen)
	read(otherProfile, HomeMediaAll)
	modes := []store.HomeFocusMode{
		{ID: "first", Name: "First", Destination: HomeMediaListen},
		{ID: "second", Name: "Second", Destination: HomeMediaWatch},
	}
	windows := []store.HomeFocusWindow{
		{ModeID: "first", Days: []int{1}, Start: 480, End: 540},
		{ModeID: "second", Days: []int{1}, Start: 540, End: 600},
	}
	if _, err := service.SaveHomeFocus(ctx, scope, modes, windows); err != nil {
		t.Fatal(err)
	}
	read(scope, HomeMediaListen)
	state := set(scope, HomeMediaAll)
	boundary := now.Add(time.Hour)
	if !state.Manual || state.ActiveMode == nil || state.ActiveMode.ID != "first" ||
		state.NextChangeAt == nil || !state.NextChangeAt.Equal(boundary) {
		t.Fatalf("manual scheduled view = %+v", state)
	}
	read(otherDevice, HomeMediaListen)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st = storetest.OpenAt(t, dataDir)
	service = NewService(st, clock, nil)
	read(scope, HomeMediaAll)
	now = boundary
	read(scope, HomeMediaWatch)
	read(otherDevice, HomeMediaWatch)
	now = now.Add(time.Hour)
	read(otherDevice, HomeMediaListen)
	set(scope, HomeMediaListen)
	if _, err := service.SaveHomeFocus(ctx, scope, nil, nil); err != nil {
		t.Fatal(err)
	}
	profileID := string(scope.ProfileID)
	history, err := st.NavOverrideHistory(ctx, navScopeProfile, &profileID, 10)
	if err != nil || len(history) == 0 {
		t.Fatalf("history = %+v, %v", history, err)
	}
	if _, err := st.RestoreNavOverride(ctx, navScopeProfile, &profileID, history[0].ID, now); err != nil {
		t.Fatal(err)
	}
	read(scope, HomeMediaWatch)
	read(otherDevice, HomeMediaListen)
	read(otherProfile, HomeMediaAll)
}

func TestHomeFocusPresetsUseLibraryMediaClass(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	browse := []plugin.LayoutSpec{{ID: "browse", Role: "browse", Sections: []plugin.SectionSpec{
		{ID: "recent", Kind: "shelf", Title: plugin.L("Recent"), ArtworkSlot: "poster", Source: plugin.SourceSpec{Kind: "recently-added"}},
	}}}
	registry, err := plugintest.Registry([]plugin.Bundle{
		{ID: "amber", DisplayName: plugin.L("Amber"), MediaLabel: plugin.L("Entry"), MediaClasses: []string{"audio"}, Layouts: browse},
		{ID: "violet", DisplayName: plugin.L("Violet"), MediaLabel: plugin.L("Entry"), MediaClasses: []string{"video"}, Layouts: browse},
	})
	if err != nil {
		t.Fatal(err)
	}
	audio, err := st.CreateLibrary(ctx, "Amber", false, "amber", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	video, err := st.CreateLibrary(ctx, "Violet", false, "violet", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	service := NewService(st, nil, registry)
	scope := homeScope(t, auth.NewService(st), "session-default")
	settings, err := service.HomeFocusSettings(ctx, scope)
	if err != nil {
		t.Fatal(err)
	}
	a, v := "focus-recent-"+string(audio.ID), "focus-recent-"+string(video.ID)
	if !slices.Equal(settings.ListeningOrder[:3], []string{"continue-listening", "focus-subscription-new", a}) ||
		slices.Index(settings.ListeningOrder, v) <= slices.Index(settings.ListeningOrder, a) ||
		settings.WatchingOrder[0] != "continue" || !slices.Contains(settings.WatchingOrder[:4], "focus-favorites") ||
		slices.Index(settings.WatchingOrder, v) >= slices.Index(settings.WatchingOrder, a) {
		t.Fatalf("preset orders: listening %v, watching %v", settings.ListeningOrder, settings.WatchingOrder)
	}
	if err := st.SetLibraryShowOnHome(ctx, audio.ID, false); err != nil {
		t.Fatal(err)
	}
	settings, err = service.HomeFocusSettings(ctx, scope)
	if err != nil || slices.Contains(settings.ListeningOrder, a) {
		t.Fatalf("hidden Library in Listening order %v, err %v", settings.ListeningOrder, err)
	}
}

func TestHomeFocusRestoresHiddenProfileShelvesAndHonorsServerVisibility(t *testing.T) {
	ctx := context.Background()
	service, authService := newTestService(t)
	scope := homeScope(t, authService, "session-default")
	cfg := store.DefaultHomeConfig()
	cfg.Shelves[0].Hidden = true
	if _, err := service.SaveHomeConfig(ctx, scope, cfg); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(homeSectionIDs(t, service, scope), "continue") {
		t.Fatal("normal Home displayed the hidden shelf")
	}
	mode := store.HomeFocusMode{ID: "mode", Name: "Mode", SectionOverrideData: store.SectionOverrideData{SectionOrder: []string{"continue"}}}
	if _, err := service.SaveHomeFocus(ctx, scope, []store.HomeFocusMode{mode}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := service.SwitchHomeFocus(ctx, scope, mode.ID, time.UTC); err != nil {
		t.Fatal(err)
	}
	if got := homeSectionIDs(t, service, scope); got[0] != "continue" {
		t.Fatalf("Focus Home = %v, want the mode's first shelf", got)
	}
	if err := service.store.SetNavOverride(ctx, "server", nil,
		store.NavOverrideData{LayoutSectionOverrides: map[string]store.SectionOverrideData{
			HomeLayoutID: {HiddenSectionIDs: []string{"continue"}},
		}}, service.clock()); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(homeSectionIDs(t, service, scope), "continue") {
		t.Fatal("Focus Home displayed the server-hidden shelf")
	}
}

func TestHomeFocusRelockKeepsRestrictedShelfPreferences(t *testing.T) {
	ctx := context.Background()
	service, authService := newTestService(t)
	revealed := homeScope(t, authService, "session-revealed")
	locked := homeScope(t, authService, "session-default")
	sectionID := addSmartShelf(t, service, "library-archive", "Restricted")
	mode := store.HomeFocusMode{ID: "mode", Name: "Mode", SectionOverrideData: store.SectionOverrideData{
		HiddenSectionIDs: []string{sectionID},
	}}
	if _, err := service.SaveHomeFocus(ctx, revealed, []store.HomeFocusMode{mode}, nil); err != nil {
		t.Fatal(err)
	}
	lockedConfig, err := service.HomeFocusSettings(ctx, locked)
	if err != nil || len(lockedConfig.Modes) != 1 || len(lockedConfig.Modes[0].HiddenSectionIDs) != 0 {
		t.Fatalf("relocked settings = %+v, %v", lockedConfig, err)
	}
	lockedConfig.Modes[0].Name = "Renamed"
	if _, err := service.SaveHomeFocus(ctx, locked, lockedConfig.Modes, nil); err != nil {
		t.Fatal(err)
	}
	revealedConfig, err := service.HomeFocusSettings(ctx, revealed)
	if err != nil || len(revealedConfig.Modes) != 1 || revealedConfig.Modes[0].Name != "Renamed" ||
		!slices.Equal(revealedConfig.Modes[0].HiddenSectionIDs, []string{sectionID}) {
		t.Fatalf("revealed settings after relocked edit = %+v, %v", revealedConfig, err)
	}
}
