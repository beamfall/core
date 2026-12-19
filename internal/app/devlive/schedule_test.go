//go:build beamfall_dev_live && !beamfall_appstore

package devlive

import (
	"fmt"
	"testing"
	"time"

	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/plugin"
)

// Exercise the same provider offline. A guide refresh must neither restart
// the station nor require opening a media source.
func TestLivePreviewStations(t *testing.T) {
	ctx := t.Context()
	p := lineup{"http://127.0.0.1:1"}
	lineup, err := p.Lineup(ctx)
	if err != nil || len(lineup) != 3 {
		t.Fatalf("lineup: %v, %v", lineup, err)
	}
	if _, err := p.Resolve(ctx, "../other"); err != plugin.ErrUnknownLocator {
		t.Fatalf("unrecognized locator: %v", err)
	}
	// Deep Dive loops every 243 seconds. Cross both an episode and a loop
	// boundary, with fractional seconds at the start of the requested window.
	window := plugin.ScheduleWindow{From: time.Unix(94, 500000000), To: time.Unix(338, 0)}
	slots, err := p.Schedule(ctx, window)
	if err != nil {
		t.Fatal(err)
	}
	var dives []plugin.ScheduleSlot
	for _, slot := range slots {
		if slot.SourceKey == "deep" {
			dives = append(dives, slot)
		}
	}
	if len(dives) != 3 {
		t.Fatalf("got %d dives", len(dives))
	}
	for i, want := range []struct {
		title      string
		start, end int64
	}{{"A Dumbo Dive", 0, 95}, {"Shark Rock", 95, 243}, {"A Dumbo Dive", 243, 338}} {
		slot := dives[i]
		if slot.Title != want.title || slot.Start.Unix() != want.start || slot.End.Unix() != want.end {
			t.Fatalf("slot %d: %+v", i, slot)
		}
	}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	slots, err = p.Schedule(ctx, plugin.ScheduleWindow(livesource.RollingWindow(now)))
	if err != nil {
		t.Fatal(err)
	}
	for i, src := range lineup {
		if src.Number != fmt.Sprint(101+i) || src.Validate() != nil {
			t.Fatalf("source: %+v", src)
		}
		origin, err := p.Resolve(ctx, src.Locator)
		if err != nil || origin.URL != p.origin+"/"+src.Key {
			t.Fatalf("resolve %s: %v", src.Key, err)
		}
		var end time.Time
		var count, current int
		for _, slot := range slots {
			if slot.SourceKey != src.Key {
				continue
			}
			if !end.IsZero() && !end.Equal(slot.Start) {
				t.Fatalf("gap or overlap at %s", slot.Start)
			}
			if !now.Before(slot.Start) && now.Before(slot.End) {
				current++
			}
			end = slot.End
			count++
		}
		if count > livesource.MaxSlotsPerSource || current != 1 || end.Before(now.Add(24*time.Hour)) {
			t.Fatalf("%s: %d slots, %d current, end %s", src.Key, count, current, end)
		}
	}
}
