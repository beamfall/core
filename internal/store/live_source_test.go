package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/livesource"
)

var liveTestNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func liveTestLineup() []livesource.Source {
	return []livesource.Source{
		{Key: "k10", Number: "10", Title: "Ten", Locator: "tuner-a/10", MaxTunes: 2},
		{Key: "k2", Number: "2", Title: "Two", Locator: "tuner-a/2", ArtworkRef: "art:2"},
	}
}

func liveTestSlots() []livesource.Slot {
	at := func(h int) time.Time { return liveTestNow.Add(time.Duration(h) * time.Hour) }
	return []livesource.Slot{
		{SourceKey: "k2", Start: at(-1), End: at(1), Title: "Morning", Tags: []string{"news"}, Rating: "TV-G"},
		{SourceKey: "k2", Start: at(1), End: at(2), Title: "Noon"},
		{SourceKey: "k2", Start: at(2), End: at(3), Title: "Later"},
		{SourceKey: "k10", Start: at(3), End: at(4), Title: "Evening"},
		{SourceKey: "gone", Start: at(0), End: at(1), Title: "Unknown source"},
	}
}

func ingestLive(t *testing.T, st *Store, library LibraryID, sources []livesource.Source, slots []livesource.Slot) LiveLineupResult {
	t.Helper()
	result, err := st.ReplaceLiveLineup(context.Background(), library, sources, slots, livesource.RollingWindow(liveTestNow))
	if err != nil {
		t.Fatalf("ReplaceLiveLineup: %v", err)
	}
	return result
}

func storedLiveSourceID(t *testing.T, st *Store, library LibraryID, key string) MediaID {
	t.Helper()
	var id MediaID
	if err := st.catalogR.QueryRowContext(t.Context(),
		"SELECT media_id FROM live_source WHERE library_id = ? AND source_key = ?", library, key).Scan(&id); err != nil {
		t.Fatalf("stored Live Source %s/%s: %v", library, key, err)
	}
	return id
}

var allLibraries = LibraryFilter{AllLibraries: true}

const (
	liveTestLibrary       LibraryID = "library-live"
	liveTestHiddenLibrary LibraryID = "library-live-hidden"
	liveTestPlugin                  = "live-plugin"
)

// openLive opens the seeded store with two empty live Libraries bound to
// liveTestPlugin: liveTestLibrary and the restricted liveTestHiddenLibrary.
func openLive(t *testing.T) *Store {
	t.Helper()
	st := openSeeded(t)
	addLiveTestLibraries(t, st)
	return st
}

func addLiveTestLibraries(t *testing.T, st *Store) {
	t.Helper()
	for id, restricted := range map[LibraryID]int{liveTestLibrary: 0, liveTestHiddenLibrary: 1} {
		if _, err := st.catalogW.ExecContext(context.Background(),
			"INSERT INTO library(id, title, plugin_id, is_restricted) VALUES (?, ?, ?, ?)",
			id, string(id), liveTestPlugin, restricted); err != nil {
			t.Fatalf("insert live Library %s: %v", id, err)
		}
	}
}

func liveTrashActivity(t *testing.T, st *Store, id MediaID) []ActivityEntry {
	t.Helper()
	entries, err := st.ActivityEntries(context.Background(), ActivityQuery{Filter: LibraryFilter{AllLibraries: true, Revealed: true}, Limit: 100})
	if err != nil {
		t.Fatalf("ActivityEntries: %v", err)
	}
	var out []ActivityEntry
	for _, entry := range entries {
		if entry.Action == ActivityMediaTrash && entry.TargetID == string(id) {
			out = append(out, entry)
		}
	}
	return out
}

func TestReplaceLiveLineupStoresFilelessLiveMedia(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	result := ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	if result.Sources != 2 || result.Created != 2 || result.Slots != 4 || result.Schedule.Dropped != 1 {
		t.Fatalf("result = %+v", result)
	}
	sources, err := st.LiveSources(ctx, allLibraries, liveTestLibrary)
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0].Key != "k2" || sources[1].Key != "k10" {
		t.Fatalf("lineup = %+v", sources)
	}
	if sources[0].ArtworkRef != "art:2" || sources[1].MaxTunes != 2 || sources[0].MediaID != storedLiveSourceID(t, st, liveTestLibrary, "k2") {
		t.Fatalf("lineup fields = %+v", sources)
	}
	var live, files int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT live FROM media WHERE id = ?", sources[0].MediaID).Scan(&live); err != nil || live != 1 {
		t.Fatalf("media.live = %d, err %v", live, err)
	}
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM media_file WHERE media_id = ?", sources[0].MediaID).Scan(&files); err != nil || files != 0 {
		t.Fatalf("media_file rows = %d, err %v", files, err)
	}
	locator, err := st.LiveSourceLocator(ctx, allLibraries, sources[1].MediaID)
	if err != nil || locator != "tuner-a/10" {
		t.Fatalf("locator = %q, err %v", locator, err)
	}

	// A second ingest keeps Media IDs, creates nothing and replaces the slots.
	again := ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots()[:1])
	if again.Created != 0 || again.Slots != 1 {
		t.Fatalf("second ingest = %+v", again)
	}
	window := livesource.RollingWindow(liveTestNow)
	slots, err := st.ScheduleSlots(ctx, allLibraries, liveTestLibrary, window.From, window.To)
	if err != nil || len(slots) != 1 || slots[0].Title != "Morning" || !slices.Equal(slots[0].Tags, []string{"news"}) || slots[0].Rating != "TV-G" {
		t.Fatalf("slots after replace = %+v, err %v", slots, err)
	}
}

func TestReplaceLiveLineupTrashesAndRevivesSources(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	dropped := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	result := ingestLive(t, st, liveTestLibrary, liveTestLineup()[1:], liveTestSlots())
	if result.Trashed != 1 || result.TrashSkipped != 0 {
		t.Fatalf("departure result = %+v", result)
	}
	if _, err := st.LiveSourceLocator(ctx, allLibraries, dropped); !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("locator of dropped source err = %v", err)
	}
	// The locator stays while the Media is in trash; only its slots went.
	var locators, slots int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source WHERE media_id = ?", dropped).Scan(&locators); err != nil || locators != 1 {
		t.Fatalf("dropped live_source rows = %d, err %v", locators, err)
	}
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM schedule_slot WHERE media_id = ?", dropped).Scan(&slots); err != nil || slots != 0 {
		t.Fatalf("dropped schedule slots = %d, err %v", slots, err)
	}
	trash, err := st.TrashedMediaList(ctx, allLibraries)
	if err != nil || !slices.ContainsFunc(trash, func(entry TrashedMedia) bool { return entry.ID == dropped }) {
		t.Fatalf("trash = %+v, err %v", trash, err)
	}
	if got := countMediaEvents(mediaOutboxEvents(t, st), MediaEventDeleted, dropped); got != 1 {
		t.Fatalf("media.deleted events = %d, want 1", got)
	}
	activity := liveTrashActivity(t, st, dropped)
	if len(activity) != 1 || activity[0].LibraryID != liveTestLibrary || activity[0].ProfileID != "" {
		t.Fatalf("media.trash activity = %+v", activity)
	}
	// A repeat ingest without it neither trashes nor announces it again.
	if again := ingestLive(t, st, liveTestLibrary, liveTestLineup()[1:], nil); again.Trashed != 0 {
		t.Fatalf("repeat departure = %+v", again)
	}
	if got := len(liveTrashActivity(t, st, dropped)); got != 1 {
		t.Fatalf("media.trash activity after repeat = %d", got)
	}

	result = ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	if result.Created != 0 || result.Restored != 1 {
		t.Fatalf("returning source result = %+v", result)
	}
	if got := countMediaEvents(mediaOutboxEvents(t, st), MediaEventCreated, dropped); got != 2 {
		t.Fatalf("media.created events = %d, want 2 (ingest, return)", got)
	}
	sources, err := st.LiveSources(ctx, allLibraries, liveTestLibrary)
	if err != nil || len(sources) != 2 {
		t.Fatalf("revived lineup = %+v, err %v", sources, err)
	}
}

func TestRestoredDepartedLiveSourceIsTunable(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	dropped := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	ingestLive(t, st, liveTestLibrary, liveTestLineup()[1:], nil)
	if err := st.RestoreMedia(ctx, dropped, allLibraries); err != nil {
		t.Fatalf("RestoreMedia: %v", err)
	}
	if locator, err := st.LiveSourceLocator(ctx, allLibraries, dropped); err != nil || locator != "tuner-a/10" {
		t.Fatalf("restored locator = %q, err %v", locator, err)
	}
}

func TestDepartedLiveSourceGoesWithThePurge(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	dropped := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	ingestLive(t, st, liveTestLibrary, liveTestLineup()[1:], nil)
	if _, err := st.PurgeTrashedBefore(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("PurgeTrashedBefore: %v", err)
	}
	var locators int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source WHERE media_id = ?", dropped).Scan(&locators); err != nil || locators != 0 {
		t.Fatalf("purged live_source rows = %d, err %v", locators, err)
	}
}

func TestReplaceLiveLineupKeepsUserTrashedSourcesTrashed(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	two := storedLiveSourceID(t, st, liveTestLibrary, "k2")
	if err := st.TrashMedia(ctx, two, allLibraries); err != nil {
		t.Fatalf("TrashMedia: %v", err)
	}
	result := ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	if result.Restored != 0 || result.Trashed != 0 {
		t.Fatalf("ingest over a user-trashed source = %+v", result)
	}
	sources, err := st.LiveSources(ctx, allLibraries, liveTestLibrary)
	if err != nil || len(sources) != 1 || sources[0].MediaID == two {
		t.Fatalf("lineup = %+v, err %v", sources, err)
	}
	window := livesource.RollingWindow(liveTestNow)
	slots, err := st.ScheduleSlots(ctx, allLibraries, liveTestLibrary, window.From, window.To)
	if err != nil || slices.ContainsFunc(slots, func(slot ScheduleSlot) bool { return slot.MediaID == two }) {
		t.Fatalf("slots include a trashed source: %+v, err %v", slots, err)
	}
	// Leaving the lineup and coming back does not restore it either.
	ingestLive(t, st, liveTestLibrary, liveTestLineup()[:1], nil)
	if result := ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil); result.Restored != 0 {
		t.Fatalf("user-trashed source restored by a return: %+v", result)
	}
}

func TestReplaceLiveLineupWithTrashDisabledLeavesDeparturesInPlace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := OpenOwner(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, TrashDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	addLiveTestLibraries(t, st)
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	dropped := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	result, err := st.ReplaceLiveLineup(ctx, liveTestLibrary, liveTestLineup()[1:], liveTestSlots(), livesource.RollingWindow(liveTestNow))
	if !errors.Is(err, ErrTrashDisabledConfirmationRequired) {
		t.Fatalf("err = %v, want ErrTrashDisabledConfirmationRequired", err)
	}
	if result.TrashSkipped != 1 || result.Trashed != 0 || result.Slots != 3 {
		t.Fatalf("result = %+v", result)
	}
	if locator, err := st.LiveSourceLocator(ctx, allLibraries, dropped); err != nil || locator != "tuner-a/10" {
		t.Fatalf("departed source changed while trash is disabled: %q, err %v", locator, err)
	}
	if got := countMediaEvents(mediaOutboxEvents(t, st), MediaEventDeleted, dropped); got != 0 {
		t.Fatalf("media.deleted events = %d, want 0", got)
	}
	if got := len(liveTrashActivity(t, st, dropped)); got != 0 {
		t.Fatalf("media.trash activity = %d, want 0", got)
	}
}

func TestReplaceLiveLineupRefusesInvalidInputAtomically(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	bad := append(liveTestLineup(), livesource.Source{Key: "k3", Locator: "https://origin.example/live/3"})
	if _, err := st.ReplaceLiveLineup(ctx, liveTestLibrary, bad, nil, livesource.RollingWindow(liveTestNow)); err == nil {
		t.Fatal("origin-URL locator accepted")
	}
	var stored int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source WHERE locator LIKE '%://%'").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("origin URL stored: %d, err %v", stored, err)
	}
	tooLong := livesource.Window{From: liveTestNow, To: liveTestNow.Add(livesource.MaxWindow + time.Hour)}
	if _, err := st.ReplaceLiveLineup(ctx, liveTestLibrary, liveTestLineup(), nil, tooLong); err == nil {
		t.Fatal("oversized window accepted")
	}
	if _, err := st.ReplaceLiveLineup(ctx, "library-missing", liveTestLineup(), nil, livesource.RollingWindow(liveTestNow)); err == nil {
		t.Fatal("unknown Library accepted")
	}
	if _, err := st.ReplaceLiveLineup(ctx, "library-local", liveTestLineup(), nil, livesource.RollingWindow(liveTestNow)); !errors.Is(err, ErrNotLiveLibrary) {
		t.Fatalf("lineup into a Library of file-backed Media err = %v, want ErrNotLiveLibrary", err)
	}
	var mixed int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM media WHERE library_id = 'library-local' AND live = 1").Scan(&mixed); err != nil || mixed != 0 {
		t.Fatalf("live Media stored in a file Library: %d, err %v", mixed, err)
	}
	sources, err := st.LiveSources(ctx, allLibraries, liveTestLibrary)
	if err != nil || len(sources) != 2 {
		t.Fatalf("lineup changed by refused ingests: %+v, err %v", sources, err)
	}
}

func TestLiveLibraryAndEncryptionAreExclusive(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	if err := st.SetLibraryBacking(ctx, liveTestLibrary, false, true); !errors.Is(err, ErrEncryptedLiveLibrary) {
		t.Fatalf("encrypting a live Library err = %v, want ErrEncryptedLiveLibrary", err)
	}
	if err := st.SetLibraryBacking(ctx, "library-archive", false, true); err != nil {
		t.Fatalf("encrypting a plain Library: %v", err)
	}
	if _, err := st.ReplaceLiveLineup(ctx, "library-archive", liveTestLineup(), nil, livesource.RollingWindow(liveTestNow)); !errors.Is(err, ErrEncryptedLiveLibrary) {
		t.Fatalf("live ingest into an Encrypted Library err = %v, want ErrEncryptedLiveLibrary", err)
	}
	var rows int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source WHERE library_id = 'library-archive'").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("encrypted Library live rows = %d, err %v", rows, err)
	}
}

func TestLiveReadsApplyLibraryFilter(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestHiddenLibrary, liveTestLineup(), liveTestSlots())
	id := storedLiveSourceID(t, st, liveTestHiddenLibrary, "k2")
	window := livesource.RollingWindow(liveTestNow)
	hidden := []LibraryID{liveTestHiddenLibrary}
	managed := func(constraint CertificationConstraint) LibraryFilter {
		return LibraryFilter{AllowedIDs: hidden, Revealed: true, Certification: []CertificationConstraint{constraint}}
	}
	filters := map[string]LibraryFilter{
		"empty filter fails closed":         {},
		"other Library only":                {AllowedIDs: []LibraryID{liveTestLibrary}},
		"other Library only, revealed":      {AllowedIDs: []LibraryID{liveTestLibrary}, Revealed: true},
		"restricted without reveal":         {AllLibraries: true},
		"sealed even when revealed":         {AllLibraries: true, Revealed: true, SealedIDs: hidden},
		"allowed but restricted hidden":     {AllowedIDs: hidden},
		"managed ceiling hides unrated":     managed(CertificationConstraint{PluginID: liveTestPlugin, Allowed: []string{"low"}}),
		"managed ceiling with empty scale":  managed(CertificationConstraint{PluginID: liveTestPlugin}),
		"managed ceiling at the byte gate":  {AllowedIDs: hidden, Revealed: true, PlaybackGate: true, Certification: []CertificationConstraint{{PluginID: liveTestPlugin, Locked: true}}},
		"managed ceiling grants other item": {AllowedIDs: hidden, Revealed: true, GrantedMediaIDs: []MediaID{"media-alpha"}, Certification: []CertificationConstraint{{PluginID: liveTestPlugin}}},
	}
	for name, filter := range filters {
		t.Run(name, func(t *testing.T) {
			if sources, err := st.LiveSources(ctx, filter, liveTestHiddenLibrary); err != nil || len(sources) != 0 {
				t.Fatalf("LiveSources = %+v, err %v", sources, err)
			}
			if slots, err := st.ScheduleSlots(ctx, filter, liveTestHiddenLibrary, window.From, window.To); err != nil || len(slots) != 0 {
				t.Fatalf("ScheduleSlots = %+v, err %v", slots, err)
			}
			if entries, err := st.LiveNowNext(ctx, filter, liveTestHiddenLibrary, liveTestNow); err != nil || len(entries) != 0 {
				t.Fatalf("LiveNowNext = %+v, err %v", entries, err)
			}
			if page, err := st.LiveSourcesPage(ctx, filter, liveTestHiddenLibrary, 0, "", 10); err != nil || len(page.Sources) != 0 {
				t.Fatalf("LiveSourcesPage = %+v, err %v", page, err)
			}
			if page, err := st.ScheduleSlotsPage(ctx, filter, liveTestHiddenLibrary, window.From, window.To, nil, time.Time{}, "", 10); err != nil || len(page.Slots) != 0 {
				t.Fatalf("ScheduleSlotsPage = %+v, err %v", page, err)
			}
			if _, err := st.LiveSourceLocator(ctx, filter, id); !errors.Is(err, ErrLiveSourceNotFound) {
				t.Fatalf("LiveSourceLocator err = %v", err)
			}
		})
	}
	visible := map[string]LibraryFilter{
		"revealed":                       {AllowedIDs: hidden, Revealed: true},
		"managed ceiling allows unrated": managed(CertificationConstraint{PluginID: liveTestPlugin, Allowed: []string{"low"}, AllowUnrated: true}),
		"ceiling of another plugin":      managed(CertificationConstraint{PluginID: "other-plugin"}),
		"managed ceiling with a grant":   {AllowedIDs: hidden, Revealed: true, GrantedMediaIDs: []MediaID{id}, Certification: []CertificationConstraint{{PluginID: liveTestPlugin}}},
	}
	for name, filter := range visible {
		t.Run(name, func(t *testing.T) {
			sources, err := st.LiveSources(ctx, filter, liveTestHiddenLibrary)
			if err != nil || len(sources) == 0 {
				t.Fatalf("LiveSources = %+v, err %v", sources, err)
			}
			if locator, err := st.LiveSourceLocator(ctx, filter, id); err != nil || locator != "tuner-a/2" {
				t.Fatalf("locator = %q, err %v", locator, err)
			}
		})
	}
	// A locked ceiling keeps the lineup and guide visible but refuses the tune.
	locked := managed(CertificationConstraint{PluginID: liveTestPlugin, Locked: true})
	sources, err := st.LiveSources(ctx, locked, liveTestHiddenLibrary)
	if err != nil || len(sources) != 2 || !sources[0].Locked || !sources[1].Locked {
		t.Fatalf("locked LiveSources = %+v, err %v", sources, err)
	}
	if page, err := st.LiveSourcesPage(ctx, locked, liveTestHiddenLibrary, 0, "", 10); err != nil || len(page.Sources) != 2 || !page.Sources[0].Locked || !page.Sources[1].Locked {
		t.Fatalf("locked LiveSourcesPage = %+v, err %v", page, err)
	}
	if slots, err := st.ScheduleSlots(ctx, locked, liveTestHiddenLibrary, window.From, window.To); err != nil || len(slots) != 4 {
		t.Fatalf("locked ScheduleSlots = %+v, err %v", slots, err)
	}
	if _, err := st.LiveSourceLocator(ctx, locked, id); !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("locked LiveSourceLocator err = %v", err)
	}
}

func TestScheduleSlotsBoundsTheRange(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	slots, err := st.ScheduleSlots(ctx, allLibraries, liveTestLibrary, liveTestNow.Add(90*time.Minute), liveTestNow.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	titles := make([]string, 0, len(slots))
	for _, slot := range slots {
		titles = append(titles, slot.Title)
	}
	if !slices.Equal(titles, []string{"Noon", "Later"}) {
		t.Fatalf("titles = %v", titles)
	}
	if _, err := st.ScheduleSlots(ctx, allLibraries, liveTestLibrary, liveTestNow, liveTestNow.Add(livesource.MaxWindow+time.Hour)); err == nil {
		t.Fatal("oversized range accepted")
	}
}

func TestLiveSourcesPageUsesStableKeysetAndGeneration(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())

	first, err := st.LiveSourcesPage(ctx, allLibraries, liveTestLibrary, 0, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Sources) != 1 || first.Sources[0].Number != "2" || !first.HasMore || first.Generation == 0 {
		t.Fatalf("first page = %+v", first)
	}
	last := first.Sources[0]
	second, err := st.LiveSourcesPage(ctx, allLibraries, liveTestLibrary, last.Position, last.MediaID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Sources) != 1 || second.Sources[0].Number != "10" || second.HasMore || second.Generation != first.Generation {
		t.Fatalf("second page = %+v", second)
	}
	if err := st.TrashMedia(ctx, last.MediaID, allLibraries); err != nil {
		t.Fatal(err)
	}
	manualGeneration, ok, err := st.LiveLineupGeneration(ctx, allLibraries, liveTestLibrary)
	if err != nil || !ok || manualGeneration <= first.Generation {
		t.Fatalf("manual-trash generation = %d, ok %v, err %v; want > %d", manualGeneration, ok, err, first.Generation)
	}

	// The store clock is fixed in this fixture. A second replacement must still
	// advance the generation so a cursor cannot mix snapshots in one millisecond.
	if _, err := st.ReplaceLiveLineup(ctx, liveTestLibrary, liveTestLineup(), liveTestSlots(), livesource.RollingWindow(liveTestNow)); err != nil {
		t.Fatal(err)
	}
	newGeneration, ok, err := st.LiveLineupGeneration(ctx, allLibraries, liveTestLibrary)
	if err != nil || !ok || newGeneration <= first.Generation {
		t.Fatalf("generation = %d, ok %v, err %v; want > %d", newGeneration, ok, err, first.Generation)
	}
}

func TestLivePageIndexesReplaceTheBroaderGuideIndex(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	rows, err := st.catalogR.QueryContext(t.Context(), `
		SELECT name FROM sqlite_master
		WHERE type = 'index' AND name IN (
			'live_source_library_position_media',
			'schedule_slot_library_start_media',
			'schedule_slot_library_start'
		) ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"live_source_library_position_media", "schedule_slot_library_start_media"}
	if !slices.Equal(names, want) {
		t.Fatalf("live page indexes = %v, want %v", names, want)
	}
}

func TestScheduleSlotsPageScopesSourcesAndHonorsCancellation(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	sources, err := st.LiveSources(ctx, allLibraries, liveTestLibrary)
	if err != nil || len(sources) != 2 {
		t.Fatalf("sources = %+v, err %v", sources, err)
	}
	window := livesource.RollingWindow(liveTestNow)
	first, err := st.ScheduleSlotsPage(ctx, allLibraries, liveTestLibrary, window.From, window.To, []MediaID{sources[0].MediaID}, time.Time{}, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Slots) != 1 || first.Slots[0].MediaID != sources[0].MediaID || !first.HasMore {
		t.Fatalf("first schedule page = %+v", first)
	}
	last := first.Slots[0]
	second, err := st.ScheduleSlotsPage(ctx, allLibraries, liveTestLibrary, window.From, window.To, []MediaID{sources[0].MediaID}, last.Start, last.MediaID, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range second.Slots {
		if slot.MediaID != sources[0].MediaID || !slot.Start.After(last.Start) {
			t.Fatalf("second schedule page leaked/repeated row: %+v", second)
		}
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.LiveSourcesPage(cancelled, allLibraries, liveTestLibrary, 0, "", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled lineup page err = %v", err)
	}
	if _, err := st.ScheduleSlotsPage(cancelled, allLibraries, liveTestLibrary, window.From, window.To, nil, time.Time{}, "", 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled schedule page err = %v", err)
	}
}

func TestLiveNowNext(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	entries, err := st.LiveNowNext(ctx, allLibraries, liveTestLibrary, liveTestNow)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, err %v", entries, err)
	}
	two, ten := entries[0], entries[1]
	if two.Now == nil || two.Now.Title != "Morning" || two.Next == nil || two.Next.Title != "Noon" {
		t.Fatalf("k2 now/next = %+v / %+v", two.Now, two.Next)
	}
	if ten.Now != nil || ten.Next == nil || ten.Next.Title != "Evening" {
		t.Fatalf("k10 now/next = %+v / %+v", ten.Now, ten.Next)
	}
}

func TestPruneScheduleSlotsDropsSlotsBehindTheWindow(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	before, visible, err := st.LiveLineupGeneration(ctx, allLibraries, liveTestLibrary)
	if err != nil || !visible {
		t.Fatalf("generation before prune = %d, visible %v, err %v", before, visible, err)
	}
	pruned, err := st.PruneScheduleSlots(ctx, liveTestNow.Add(livesource.KeepBehind+2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 2 {
		t.Fatalf("pruned = %d, want 2 (Morning, Noon)", pruned)
	}
	after, visible, err := st.LiveLineupGeneration(ctx, allLibraries, liveTestLibrary)
	if err != nil || !visible || after != before+1 {
		t.Fatalf("generation after prune = %d, visible %v, err %v; want %d", after, visible, err, before+1)
	}
}

func TestLivePageKeysetsDoNotSkipTiedRows(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	if _, err := st.catalogW.ExecContext(ctx, "UPDATE live_source SET position = 7 WHERE library_id = ?", liveTestLibrary); err != nil {
		t.Fatal(err)
	}
	var sourceIDs []MediaID
	afterPosition := 0
	var afterID MediaID
	for {
		page, err := st.LiveSourcesPage(ctx, allLibraries, liveTestLibrary, afterPosition, afterID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Sources) == 0 {
			break
		}
		sourceIDs = append(sourceIDs, page.Sources[0].MediaID)
		afterPosition = page.Sources[0].Position
		afterID = page.Sources[0].MediaID
		if !page.HasMore {
			break
		}
	}
	if len(sourceIDs) != 2 || sourceIDs[0] == sourceIDs[1] {
		t.Fatalf("tied lineup pages = %v", sourceIDs)
	}

	start := liveTestNow.Add(-time.Hour)
	if _, err := st.catalogW.ExecContext(ctx, "DELETE FROM schedule_slot WHERE library_id = ? AND title IN ('Noon', 'Later')", liveTestLibrary); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, "UPDATE schedule_slot SET start_ms = ? WHERE library_id = ?", start.UnixMilli(), liveTestLibrary); err != nil {
		t.Fatal(err)
	}
	var slotIDs []MediaID
	var afterStart time.Time
	afterID = ""
	for {
		page, err := st.ScheduleSlotsPage(ctx, allLibraries, liveTestLibrary, start.Add(-time.Minute), liveTestNow.Add(5*time.Hour), nil, afterStart, afterID, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Slots) == 0 {
			break
		}
		slotIDs = append(slotIDs, page.Slots[0].MediaID)
		afterStart = page.Slots[0].Start
		afterID = page.Slots[0].MediaID
		if !page.HasMore {
			break
		}
	}
	if len(slotIDs) != 2 || slotIDs[0] == slotIDs[1] {
		t.Fatalf("tied schedule pages = %v", slotIDs)
	}
}

func TestLiveSchemaKeepsDomainAgnosticNames(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	rows, err := st.catalogR.QueryContext(context.Background(), `
		SELECT m.name || '.' || p.name FROM sqlite_master m, pragma_table_info(m.name) p
		WHERE m.type = 'table' AND m.name IN ('live_lineup', 'live_source', 'schedule_slot')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		seen++
		for _, banned := range []string{"channel", "episode", "url"} {
			if strings.Contains(strings.ToLower(name), banned) {
				t.Errorf("live schema identifier %q contains %q", name, banned)
			}
		}
	}
	if err := rows.Err(); err != nil || seen == 0 {
		t.Fatalf("schema columns seen = %d, err %v", seen, err)
	}
}

func TestLiveSlotsWithheldAboveTheCeiling(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	managed := LibraryFilter{
		AllLibraries:  true,
		Certification: []CertificationConstraint{{PluginID: liveTestPlugin, Allowed: []string{"TV-G"}, Locked: true}},
	}
	slots, err := st.ScheduleSlots(ctx, managed, liveTestLibrary, liveTestNow.Add(-time.Hour), liveTestNow.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 4 {
		t.Fatalf("slots = %+v, want all four in place", slots)
	}
	for _, slot := range slots {
		rated := slot.Rating == "TV-G"
		if slot.Withheld == rated {
			t.Fatalf("slot %+v: withheld = %v for rating %q", slot, slot.Withheld, slot.Rating)
		}
		if slot.Withheld && (slot.Title != "" || slot.ArtworkRef != "" || slot.Summary != "" || len(slot.Tags) != 0) {
			t.Fatalf("withheld slot leaks content: %+v", slot)
		}
		if slot.Start.IsZero() || !slot.End.After(slot.Start) {
			t.Fatalf("withheld slot lost its timing: %+v", slot)
		}
	}
	entries, err := st.LiveNowNext(ctx, managed, liveTestLibrary, liveTestNow)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, err %v", entries, err)
	}
	if entries[0].Now == nil || entries[0].Now.Title != "Morning" || entries[0].Next == nil || !entries[0].Next.Withheld {
		t.Fatalf("k2 now/next = %+v / %+v", entries[0].Now, entries[0].Next)
	}

	unrated := managed
	unrated.Certification = []CertificationConstraint{{PluginID: liveTestPlugin, Allowed: []string{"TV-G"}, AllowUnrated: true}}
	slots, err = st.ScheduleSlots(ctx, unrated, liveTestLibrary, liveTestNow.Add(-time.Hour), liveTestNow.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range slots {
		if slot.Withheld {
			t.Fatalf("slot withheld although unrated content is allowed: %+v", slot)
		}
	}

	granted := managed
	granted.GrantedMediaIDs = []MediaID{storedLiveSourceID(t, st, liveTestLibrary, "k2")}
	slots, err = st.ScheduleSlots(ctx, granted, liveTestLibrary, liveTestNow.Add(-time.Hour), liveTestNow.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range slots {
		if slot.Withheld != (slot.MediaID != granted.GrantedMediaIDs[0]) {
			t.Fatalf("grant not honoured: %+v", slot)
		}
	}

	otherPlugin := LibraryFilter{AllLibraries: true, Certification: []CertificationConstraint{{PluginID: "other", Allowed: []string{"X"}}}}
	slots, err = st.ScheduleSlots(ctx, otherPlugin, liveTestLibrary, liveTestNow.Add(-time.Hour), liveTestNow.Add(4*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range slots {
		if slot.Withheld {
			t.Fatalf("a ceiling for another plugin withheld %+v", slot)
		}
	}
}

func TestMediaIsLive(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), liveTestSlots())
	live, err := st.MediaIsLive(ctx, storedLiveSourceID(t, st, liveTestLibrary, "k2"))
	if err != nil || !live {
		t.Fatalf("MediaIsLive(live source) = %v, %v", live, err)
	}
	live, err = st.MediaIsLive(ctx, "media-missing")
	if err != nil || live {
		t.Fatalf("MediaIsLive(missing) = %v, %v", live, err)
	}
}

func TestLiveSourceTuningCarriesTheProviderLimit(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	ingestLive(t, st, liveTestHiddenLibrary, liveTestLineup(), nil)
	id := storedLiveSourceID(t, st, liveTestLibrary, "k10")
	tuning, err := st.LiveSourceTuning(ctx, allLibraries, id)
	if err != nil {
		t.Fatalf("LiveSourceTuning: %v", err)
	}
	if tuning != (LiveTuning{MediaID: id, LibraryID: liveTestLibrary, Locator: "tuner-a/10", MaxTunes: 2}) {
		t.Fatalf("tuning = %+v", tuning)
	}
	if tuning, err := st.LiveSourceTuning(ctx, allLibraries, storedLiveSourceID(t, st, liveTestLibrary, "k2")); err != nil || tuning.MaxTunes != 0 {
		t.Fatalf("unlimited source = %+v, %v", tuning, err)
	}
	hidden := storedLiveSourceID(t, st, liveTestHiddenLibrary, "k10")
	if _, err := st.LiveSourceTuning(ctx, LibraryFilter{AllowedIDs: []LibraryID{liveTestLibrary}}, hidden); !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("hidden source err = %v, want ErrLiveSourceNotFound", err)
	}
	if _, err := st.LiveSourceTuning(ctx, allLibraries, "media-missing"); !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("missing source err = %v, want ErrLiveSourceNotFound", err)
	}
}

func TestLivePlayIsExcludedFromResumeAndContinueWatching(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	ingestLive(t, st, liveTestLibrary, liveTestLineup(), nil)
	id := storedLiveSourceID(t, st, liveTestLibrary, "k2")
	report := PlaybackProgress{ProfileID: "profile-default", MediaID: id, PositionSeconds: 1800, DurationSeconds: 2000}
	if err := st.UpsertPlaybackProgress(ctx, report, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatalf("UpsertPlaybackProgress: %v", err)
	}
	if err := st.UpsertPlaybackProgress(ctx, report, true, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatalf("UpsertPlaybackProgress(finished): %v", err)
	}
	got, ok, err := st.PlaybackProgressFor(ctx, "profile-default", id)
	if err != nil || !ok {
		t.Fatalf("PlaybackProgressFor = %v, %v", ok, err)
	}
	if got.PositionSeconds != 0 || got.Watched || got.DurationSeconds != 0 {
		t.Fatalf("live progress = %+v, want no resume position and never watched", got)
	}
}
