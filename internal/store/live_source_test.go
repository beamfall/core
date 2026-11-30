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

var allLibraries = LibraryFilter{AllLibraries: true}

func TestReplaceLiveLineupStoresFilelessLiveMedia(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	result := ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots())
	if result.Sources != 2 || result.Created != 2 || result.Slots != 4 || result.Schedule.Dropped != 1 {
		t.Fatalf("result = %+v", result)
	}
	sources, err := st.LiveSources(ctx, allLibraries, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || sources[0].Key != "k2" || sources[1].Key != "k10" {
		t.Fatalf("lineup = %+v", sources)
	}
	if sources[0].ArtworkRef != "art:2" || sources[1].MaxTunes != 2 || sources[0].MediaID != liveSourceMediaID("library-local", "k2") {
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
	again := ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots()[:1])
	if again.Created != 0 || again.Slots != 1 {
		t.Fatalf("second ingest = %+v", again)
	}
	window := livesource.RollingWindow(liveTestNow)
	slots, err := st.ScheduleSlots(ctx, allLibraries, "library-local", window.From, window.To)
	if err != nil || len(slots) != 1 || slots[0].Title != "Morning" || !slices.Equal(slots[0].Tags, []string{"news"}) || slots[0].Rating != "TV-G" {
		t.Fatalf("slots after replace = %+v, err %v", slots, err)
	}
}

func TestReplaceLiveLineupTrashesAndRevivesSources(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots())
	dropped := liveSourceMediaID("library-local", "k10")
	result := ingestLive(t, st, "library-local", liveTestLineup()[1:], liveTestSlots())
	if result.Trashed != 1 {
		t.Fatalf("trashed = %d", result.Trashed)
	}
	if _, err := st.LiveSourceLocator(ctx, allLibraries, dropped); !errors.Is(err, ErrLiveSourceNotFound) {
		t.Fatalf("locator of dropped source err = %v", err)
	}
	var locators int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source WHERE media_id = ?", dropped).Scan(&locators); err != nil || locators != 0 {
		t.Fatalf("dropped live_source rows = %d, err %v", locators, err)
	}
	result = ingestLive(t, st, "library-local", liveTestLineup(), nil)
	if result.Created != 0 {
		t.Fatalf("revived source counted as created: %+v", result)
	}
	sources, err := st.LiveSources(ctx, allLibraries, "library-local")
	if err != nil || len(sources) != 2 {
		t.Fatalf("revived lineup = %+v, err %v", sources, err)
	}
}

func TestReplaceLiveLineupRefusesInvalidInputAtomically(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots())
	bad := append(liveTestLineup(), livesource.Source{Key: "k3", Locator: "https://user:secret@origin.example/live/3"})
	if _, err := st.ReplaceLiveLineup(ctx, "library-local", bad, nil, livesource.RollingWindow(liveTestNow)); err == nil {
		t.Fatal("origin-URL locator accepted")
	}
	var stored int
	if err := st.catalogR.QueryRowContext(ctx, "SELECT count(*) FROM live_source WHERE locator LIKE '%://%'").Scan(&stored); err != nil || stored != 0 {
		t.Fatalf("origin URL stored: %d, err %v", stored, err)
	}
	tooLong := livesource.Window{From: liveTestNow, To: liveTestNow.Add(livesource.MaxWindow + time.Hour)}
	if _, err := st.ReplaceLiveLineup(ctx, "library-local", liveTestLineup(), nil, tooLong); err == nil {
		t.Fatal("oversized window accepted")
	}
	if _, err := st.ReplaceLiveLineup(ctx, "library-missing", liveTestLineup(), nil, livesource.RollingWindow(liveTestNow)); err == nil {
		t.Fatal("unknown Library accepted")
	}
	sources, err := st.LiveSources(ctx, allLibraries, "library-local")
	if err != nil || len(sources) != 2 {
		t.Fatalf("lineup changed by refused ingests: %+v, err %v", sources, err)
	}
}

func TestLiveLibraryAndEncryptionAreExclusive(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-local", liveTestLineup(), nil)
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); !errors.Is(err, ErrEncryptedLiveLibrary) {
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
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-archive", liveTestLineup(), liveTestSlots())
	id := liveSourceMediaID("library-archive", "k2")
	window := livesource.RollingWindow(liveTestNow)
	filters := map[string]LibraryFilter{
		"empty filter fails closed":     {},
		"other Library only":            {AllowedIDs: []LibraryID{"library-local"}},
		"restricted without reveal":     {AllLibraries: true},
		"sealed even when revealed":     {AllLibraries: true, Revealed: true, SealedIDs: []LibraryID{"library-archive"}},
		"allowed but restricted hidden": {AllowedIDs: []LibraryID{"library-archive"}},
	}
	for name, filter := range filters {
		t.Run(name, func(t *testing.T) {
			if sources, err := st.LiveSources(ctx, filter, "library-archive"); err != nil || len(sources) != 0 {
				t.Fatalf("LiveSources = %+v, err %v", sources, err)
			}
			if slots, err := st.ScheduleSlots(ctx, filter, "library-archive", window.From, window.To); err != nil || len(slots) != 0 {
				t.Fatalf("ScheduleSlots = %+v, err %v", slots, err)
			}
			if entries, err := st.LiveNowNext(ctx, filter, "library-archive", liveTestNow); err != nil || len(entries) != 0 {
				t.Fatalf("LiveNowNext = %+v, err %v", entries, err)
			}
			if _, err := st.LiveSourceLocator(ctx, filter, id); !errors.Is(err, ErrLiveSourceNotFound) {
				t.Fatalf("LiveSourceLocator err = %v", err)
			}
		})
	}
	revealed := LibraryFilter{AllowedIDs: []LibraryID{"library-archive"}, Revealed: true}
	if sources, err := st.LiveSources(ctx, revealed, "library-archive"); err != nil || len(sources) != 2 {
		t.Fatalf("revealed LiveSources = %+v, err %v", sources, err)
	}
	if locator, err := st.LiveSourceLocator(ctx, revealed, id); err != nil || locator != "tuner-a/2" {
		t.Fatalf("revealed locator = %q, err %v", locator, err)
	}
}

func TestScheduleSlotsBoundsTheRange(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots())
	slots, err := st.ScheduleSlots(ctx, allLibraries, "library-local", liveTestNow.Add(90*time.Minute), liveTestNow.Add(3*time.Hour))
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
	if _, err := st.ScheduleSlots(ctx, allLibraries, "library-local", liveTestNow, liveTestNow.Add(livesource.MaxWindow+time.Hour)); err == nil {
		t.Fatal("oversized range accepted")
	}
}

func TestLiveNowNext(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots())
	entries, err := st.LiveNowNext(ctx, allLibraries, "library-local", liveTestNow)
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
	st := openSeeded(t)
	ctx := context.Background()
	ingestLive(t, st, "library-local", liveTestLineup(), liveTestSlots())
	pruned, err := st.PruneScheduleSlots(ctx, liveTestNow.Add(livesource.KeepBehind+2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 2 {
		t.Fatalf("pruned = %d, want 2 (Morning, Noon)", pruned)
	}
}

func TestLiveSchemaKeepsDomainAgnosticNames(t *testing.T) {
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
