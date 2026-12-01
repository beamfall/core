package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/beamfall/core/internal/graph"
)

// Directory categories (CORE-2966). Each entry pairs the public directory's
// genre ID (keyless search, and the category ID clients send) with the keyed
// index's category name. The list is
// the directory's top-level genres; it lives here until the owning plugin can
// declare it (see openspec/changes/core-2966-discover).
type feedCategoryEntry struct {
	genreID int    // also the category ID
	label   string // English, also the keyless search term and keyed index name
	fr      string
}

var feedCategoryCatalogue = []feedCategoryEntry{
	{1301, "Arts", "Arts"},
	{1321, "Business", "Affaires"},
	{1303, "Comedy", "Humour"},
	{1304, "Education", "Éducation"},
	{1483, "Fiction", "Fiction"},
	{1511, "Government", "Gouvernement"},
	{1512, "Health & Fitness", "Santé et forme"},
	{1487, "History", "Histoire"},
	{1305, "Kids & Family", "Enfants et famille"},
	{1502, "Leisure", "Loisirs"},
	{1310, "Music", "Musique"},
	{1489, "News", "Actualités"},
	{1314, "Religion & Spirituality", "Religion et spiritualité"},
	{1533, "Science", "Sciences"},
	{1324, "Society & Culture", "Société et culture"},
	{1545, "Sports", "Sports"},
	{1318, "Technology", "Technologie"},
	{1488, "True Crime", "Faits divers"},
	{1309, "TV & Film", "Télé et cinéma"},
}

func feedCategoryByID(id string) (feedCategoryEntry, bool) {
	for _, entry := range feedCategoryCatalogue {
		if strconv.Itoa(entry.genreID) == id {
			return entry, true
		}
	}
	return feedCategoryEntry{}, false
}

// FeedCategories lists the catalogue when this searcher can browse it: the
// keyless directory is configured or the keyed index has credentials.
func (s *feedDirectorySearcher) FeedCategories(language string) []graph.FeedCategory {
	if s.trending == nil {
		return []graph.FeedCategory{}
	}
	if _, _, keyed := s.indexCredentials(); !keyed && s.endpoint == "" {
		return []graph.FeedCategory{}
	}
	out := make([]graph.FeedCategory, 0, len(feedCategoryCatalogue))
	for _, entry := range feedCategoryCatalogue {
		label := entry.label
		if language == "fr" {
			label = entry.fr
		}
		out = append(out, graph.FeedCategory{ID: strconv.Itoa(entry.genreID), Label: label})
	}
	return out
}

// CategoryFeeds browses one category: the keyed index's trending list for it
// when credentials are configured, otherwise a keyless genre search on the
// directory. Like trending, a request carries only the category and the
// two-letter region or language, and results share the trending cache.
func (s *feedDirectorySearcher) CategoryFeeds(ctx context.Context, category, region, language string) ([]graph.FeedTrendingResult, error) {
	entry, ok := feedCategoryByID(category)
	if !ok {
		return nil, graph.ErrUnknownFeedCategory
	}
	state := s.trending
	if state == nil {
		return []graph.FeedTrendingResult{}, nil
	}
	if key, secret, keyed := s.indexCredentials(); keyed {
		return state.cached(ctx, "pi-cat:"+strconv.Itoa(entry.genreID)+":"+language, func(ctx context.Context) ([]graph.FeedTrendingResult, error) {
			results, err := state.fetchIndex(ctx, s, key, secret, language, entry.label)
			s.noteIndexResult(key, secret, err)
			return s.validTrendingResults(results), err
		}), nil
	}
	if s.endpoint == "" {
		return []graph.FeedTrendingResult{}, nil
	}
	return state.cached(ctx, "dir-cat:"+strconv.Itoa(entry.genreID)+":"+region, func(ctx context.Context) ([]graph.FeedTrendingResult, error) {
		rawURL := s.endpoint + strings.ReplaceAll(s.template, "{query}", url.QueryEscape(entry.label)) +
			fmt.Sprintf("&genreId=%d&country=%s&limit=%d", entry.genreID, url.QueryEscape(region), trendingLimit)
		found, err := s.readITunesResults(ctx, rawURL)
		if err != nil {
			return nil, err
		}
		results := make([]graph.FeedTrendingResult, 0, len(found))
		for _, item := range s.validFeedResults(found) {
			results = append(results, graph.FeedTrendingResult{Title: item.Title, FeedURL: item.FeedURL, ArtworkURL: item.ArtworkURL, Description: item.Description, Source: graph.TrendingSourceSearch})
		}
		return results, nil
	}), nil
}
