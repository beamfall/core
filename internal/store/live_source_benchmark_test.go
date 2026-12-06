package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/beamfall/core/internal/livesource"
)

// BenchmarkLiveSourceFirstPage5000 guards the CORE-248 first-render path: the
// measured operation reads 51 rows (50 plus look-ahead), not the 5,000-source
// fixture. Reported allocations and latency are the review baseline.
func BenchmarkLiveSourceFirstPage5000(b *testing.B) {
	ctx := context.Background()
	st, err := OpenOwner(ctx, migratedDataDir(b), Options{SeedDevelopmentData: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	library, err := st.CreateLibrary(ctx, "Large live lineup", false, "live-plugin", "profile-default")
	if err != nil {
		b.Fatal(err)
	}
	sources := make([]livesource.Source, livesource.MaxSources)
	for i := range sources {
		sources[i] = livesource.Source{
			Key: fmt.Sprintf("source-%04d", i), Number: fmt.Sprintf("%d", i+1),
			Title: fmt.Sprintf("Source %04d", i), Locator: fmt.Sprintf("fixture/%04d", i),
		}
	}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	if _, err := st.ReplaceLiveLineup(ctx, library.ID, sources, nil, livesource.RollingWindow(now)); err != nil {
		b.Fatal(err)
	}
	filter := LibraryFilter{AllLibraries: true}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		page, err := st.LiveSourcesPage(ctx, filter, library.ID, 0, "", 50)
		if err != nil || len(page.Sources) != 50 || !page.HasMore {
			b.Fatalf("page = %d/%v, err %v", len(page.Sources), page.HasMore, err)
		}
	}
}

// BenchmarkLiveScheduleVisibleWindow measures one 128-row virtualized guide
// window against a substantially larger stored guide. It guards against an
// accidental N+1 read per visible source.
func BenchmarkLiveScheduleVisibleWindow(b *testing.B) {
	ctx := context.Background()
	st, err := OpenOwner(ctx, migratedDataDir(b), Options{SeedDevelopmentData: true})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = st.Close() })
	library, err := st.CreateLibrary(ctx, "Large live guide", false, "live-plugin", "profile-default")
	if err != nil {
		b.Fatal(err)
	}
	const sourceCount = 500
	sources := make([]livesource.Source, sourceCount)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := livesource.RollingWindow(now)
	slots := make([]livesource.Slot, 0, sourceCount*48)
	for i := range sources {
		key := fmt.Sprintf("source-%04d", i)
		sources[i] = livesource.Source{Key: key, Number: fmt.Sprintf("%d", i+1), Title: fmt.Sprintf("Source %04d", i), Locator: fmt.Sprintf("fixture/%04d", i)}
		for hour := range 48 {
			start := now.Add(time.Duration(hour-6) * time.Hour)
			slots = append(slots, livesource.Slot{SourceKey: key, Start: start, End: start.Add(time.Hour), Title: fmt.Sprintf("Slot %02d", hour)})
		}
	}
	if _, err := st.ReplaceLiveLineup(ctx, library.ID, sources, slots, window); err != nil {
		b.Fatal(err)
	}
	lineup, err := st.LiveSourcesPage(ctx, LibraryFilter{AllLibraries: true}, library.ID, 0, "", 128)
	if err != nil {
		b.Fatal(err)
	}
	ids := make([]MediaID, len(lineup.Sources))
	for i, source := range lineup.Sources {
		ids[i] = source.MediaID
	}
	from, to := now, now.Add(4*time.Hour)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		page, err := st.ScheduleSlotsPage(ctx, LibraryFilter{AllLibraries: true}, library.ID, from, to, ids, time.Time{}, "", 50)
		if err != nil || len(page.Slots) != 50 || !page.HasMore {
			b.Fatalf("page = %d/%v, err %v", len(page.Slots), page.HasMore, err)
		}
	}
}
