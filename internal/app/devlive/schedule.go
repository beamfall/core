//go:build beamfall_dev_live && !beamfall_appstore

// Package devlive provides the development-only live guide and playout clock.
package devlive

import (
	"context"
	"time"

	"github.com/beamfall/core/internal/livesource"
	"github.com/beamfall/core/internal/plugin"
)

type programme struct {
	title, credit, url string
	seconds            int64
}

type station struct {
	key, number, title string
	programmes         []programme
}

// Durations round up to whole seconds to keep the credit rolls. Use the
// publishers' footage only for local testing. No prefetch or media archive.
var stations = []station{
	{"deep", "101", "Deep Dive", []programme{
		{"A Dumbo Dive", "NOAA Ocean Exploration · North Atlantic Stepping Stones, 2021", "https://oceanexplorer.noaa.gov/wp-content/uploads/2021/07/dive07-dumbo-640x360-1.mp4", 95},
		{"Shark Rock", "NOAA Ocean Exploration · Windows to the Deep, 2019", "https://oceanexplorer.noaa.gov/wp-content/uploads/2025/04/sharks-640x360-1.mp4", 148},
	}},
	{"animation", "102", "Cartoon Club", []programme{
		{"Big Buck Bunny", "© 2008 Blender Foundation · www.bigbuckbunny.org · CC BY 3.0", "https://archive.org/download/BigBuckBunny_328/BigBuckBunny_512kb.mp4", 597},
		{"Caminandes · Llamigos", "Blender Foundation · caminandes.com · CC BY 3.0", "https://archive.org/download/CaminandesLlamigos/Caminandes_%20Llamigos-1080p.mp4", 151},
	}},
	{"worlds", "103", "Strange Worlds", []programme{
		{"Tears of Steel", "Blender Foundation · mango.blender.org · CC BY 3.0", "https://archive.org/download/Tears-of-Steel/tears_of_steel_1080p.mp4", 735},
		{"Sintel", "© Blender Foundation · durian.blender.org · CC BY 3.0", "https://archive.org/download/Sintel/sintel-2048-stereo.mp4", 889},
		{"Elephants Dream", "Blender Foundation / Netherlands Media Art Institute · orange.blender.org · CC BY 3.0", "https://archive.org/download/ElephantsDream/ed_hd.mp4", 654},
	}},
}

// Anchor both the guide and new tunes to the Unix epoch, independent of
// server startup and the guide window. An exact end belongs to the next programme.
func (s station) airing(t time.Time) (programme, time.Time, time.Time) {
	var period int64
	for _, programme := range s.programmes {
		period += programme.seconds
	}
	pos := (t.Unix()%period + period) % period
	for _, programme := range s.programmes {
		if pos < programme.seconds {
			start := time.Unix(t.Unix()-pos, 0).UTC()
			return programme, start, start.Add(time.Duration(programme.seconds) * time.Second)
		}
		pos -= programme.seconds
	}
	panic("empty preview station")
}

type lineup struct{ origin string }

func (lineup) Lineup(context.Context) ([]plugin.LiveSource, error) {
	var out []plugin.LiveSource
	for _, s := range stations {
		out = append(out, plugin.LiveSource{Key: s.key, Number: s.number, Title: s.title, Locator: s.key})
	}
	return out, nil
}

func (lineup) Schedule(ctx context.Context, w plugin.ScheduleWindow) ([]plugin.ScheduleSlot, error) {
	if err := w.Validate(); err != nil {
		return nil, err
	}
	var out []plugin.ScheduleSlot
	for _, s := range stations {
		// The short dives hit the per-source limit well before the 14-day horizon.
		t := w.From
		for n := 0; t.Before(w.To) && n < livesource.MaxSlotsPerSource; n++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			programme, start, end := s.airing(t)
			out = append(out, plugin.ScheduleSlot{SourceKey: s.key, Start: start, End: end, Title: programme.title, Summary: programme.credit})
			t = end
		}
	}
	return out, nil
}

func (p lineup) Resolve(_ context.Context, key string) (plugin.LiveOrigin, error) {
	for _, s := range stations {
		if s.key == key {
			return plugin.LiveOrigin{URL: p.origin + "/" + s.key}, nil
		}
	}
	return plugin.LiveOrigin{}, plugin.ErrUnknownLocator
}
