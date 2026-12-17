package main

import (
	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/store"
	feeds "github.com/beamfall/plugin-podcasts"
)

type podcastScanParser struct{ *feeds.Parser }

func (podcastScanParser) ReadsEmbeddedTags()         {}
func (podcastScanParser) TagHydrationMarker() string { return feeds.HydratedField }

// A filename containing only an ordinal has no usable title, but its
// embedded publication date still applies to the catalogue.
func (podcastScanParser) YearWithoutTitle(path string, tags map[string]string) int {
	return feeds.MapHydration(tags, path).PublishedYear
}

// Local files have no reliable subscription identity. Matching titles and
// ordinals alone cannot establish that two files are alternate encodings.
func (podcastScanParser) ImportStandalone() {}

const feedShowField = "show"
const feedSeasonField = "season"

type podcastHydrationMapper struct{}

// A new probe can carry corrected tags for an existing item. This mapper
// owns no relations and needs no additional fingerprint field.
func (podcastHydrationMapper) RefreshProbedFields() {}

func (podcastHydrationMapper) HydratedMediaFields() []string {
	return []string{"title", feedShowField, "description", "episode-number", feedSeasonField, "date"}
}

func (podcastHydrationMapper) MarkerField() string         { return feeds.HydratedField }
func (podcastHydrationMapper) ExternalIDSchemes() []string { return nil }

func (podcastHydrationMapper) MapHydration(tags map[string]string, path string) app.HydrationPlan {
	h := feeds.MapHydration(tags, path)
	var fields []store.MediaField
	addText := func(name, value string) {
		if value != "" {
			fields = append(fields, store.MediaField{Name: name, Type: store.EntityFieldText, Text: value})
		}
	}
	addText("title", h.Title)
	addText(feedShowField, h.Show)
	addText("description", h.Description)
	if h.EpisodeNumber > 0 {
		fields = append(fields, store.MediaField{Name: "episode-number", Type: store.EntityFieldNumber, Number: float64(h.EpisodeNumber)})
	}
	if h.SeasonNumber > 0 {
		fields = append(fields, store.MediaField{Name: feedSeasonField, Type: store.EntityFieldNumber, Number: float64(h.SeasonNumber)})
	}
	if !h.Published.IsZero() {
		fields = append(fields, store.MediaField{Name: "date", Type: store.EntityFieldDate, Date: h.Published.UTC()})
	}
	return app.HydrationPlan{MediaFields: fields, MarkComplete: true}
}
