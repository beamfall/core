package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/scrape"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	filmtv "github.com/beamfall/plugin-filmtv"
	sdk "github.com/beamfall/plugin-sdk"
)

// absoluteShowDocument is a TVmaze embed=episodes show document whose season
// 1 has 12 regular episodes and a special, so absolute 13 is S02E01.
func absoluteShowDocument() []byte {
	var episodes []string
	for n := 1; n <= 12; n++ {
		episodes = append(episodes, fmt.Sprintf(`{"season":1,"number":%d,"type":"regular"}`, n))
	}
	episodes = append(episodes, `{"season":1,"number":null,"type":"significant_special"}`,
		`{"season":2,"number":1,"type":"regular"}`, `{"season":2,"number":2,"type":"regular"}`)
	return []byte(`{"id":1,"name":"Show","_embedded":{"episodes":[` + strings.Join(episodes, ",") + `]}}`)
}

// TestFilmTVAbsoluteEpisodeLandsOnStoredRecord (CORE-0362): scan-time
// identify of "[Group] Show - 13" against TVmaze's show-level search result
// stores the item at sequence 2, index 1, from the episode list scoring
// already fetched, so it files under season 2 like a parsed S02E01.
func TestFilmTVAbsoluteEpisodeLandsOnStoredRecord(t *testing.T) {
	const path = "/tv/[Group] Show - 13 [1080p].mkv"
	parsed, ok := filmtv.New().Parse(path, sdk.ParseProbe{})
	if !ok || parsed.AbsoluteOrdinal != 13 {
		t.Fatalf("parse = %+v, %v; want absolute 13", parsed, ok)
	}
	st := storetest.Open(t)
	ctx := t.Context()
	const media store.MediaID = "media-alpha"
	scraper := plugin.ScraperSpec{
		ID: "tvmaze-show", Kind: "http-json", Endpoint: "https://api.example.test",
		SearchTemplate: "/search/shows?q={query}", CandidatesPath: "$", CandidateIDPath: "show.id",
		LookupTemplate: "/shows/{id}?embed=episodes", FieldMap: map[string]string{"title": "name"},
		ImpliedMediaFields: map[string]string{"media.class": "episode"},
	}
	engine := &absoluteEngine{document: absoluteShowDocument()}
	service := identify.NewService(engine, absoluteBundles{filmtv.PluginID: {
		ID: filmtv.PluginID, DisplayName: plugin.L("Film & TV"), MediaLabel: plugin.L("Item"), Scrapers: []plugin.ScraperSpec{scraper},
	}}, st)
	service.RegisterScorer(filmtv.PluginID, filmtv.NewScorer(), filmtv.AutoApplyThreshold)
	service.SetCandidateScorerSource(filmtv.PluginID, newFilmTVEpisodeOrder())
	service.SetMediaTitles(absoluteTitles{parsed: parsed})
	service.SetAutoStores(st, st)

	outcome, err := service.AutoIdentify(ctx, media, filmtv.PluginID, "", parsed)
	if err != nil || !outcome.Applied {
		t.Fatalf("AutoIdentify = %+v, %v; want applied", outcome, err)
	}
	if engine.fetches != 1 {
		t.Fatalf("episode list fetched %d times; want once, reused for placement", engine.fetches)
	}
	if engine.vars.Sequence != "2" || engine.vars.Index != 1 {
		t.Fatalf("lookup ordinal = %q/%d; want 2/1", engine.vars.Sequence, engine.vars.Index)
	}
	fields, err := st.MediaFields(ctx, media, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, field := range fields {
		got[field.Name] = field.Number
	}
	if got["sequence"] != 2 || got["index"] != 1 {
		t.Fatalf("stored ordinal = S%02.0fE%02.0f; want S02E01 (fields %+v)", got["sequence"], got["index"], fields)
	}
}

type absoluteBundles map[plugin.ID]plugin.Bundle

func (b absoluteBundles) Bundle(id plugin.ID) (plugin.Bundle, bool) {
	bundle, ok := b[id]
	return bundle, ok
}

// absoluteEngine answers the show search with one show-level candidate, as
// TVmaze does, and serves the show's embed=episodes document.
type absoluteEngine struct {
	document []byte
	fetches  int
	vars     scrape.Variables
}

func (e *absoluteEngine) Search(context.Context, plugin.ScraperSpec, string, ...scrape.Variables) ([]scrape.Result, error) {
	return []scrape.Result{{ID: "1", Fields: map[string]any{"title": "Show"}}}, nil
}

func (e *absoluteEngine) Lookup(_ context.Context, _ plugin.ScraperSpec, _ string, vars ...scrape.Variables) (scrape.Result, error) {
	if len(vars) > 0 {
		e.vars = vars[0]
	}
	return scrape.Result{ID: "1", Fields: map[string]any{"title": "Show"}}, nil
}

func (*absoluteEngine) ResolveID(_ context.Context, _ plugin.ScraperSpec, _, id string, _ ...scrape.Variables) (string, error) {
	return id, nil
}

func (e *absoluteEngine) LookupDocument(context.Context, plugin.ScraperSpec, string) ([]byte, error) {
	e.fetches++
	return e.document, nil
}

// absoluteTitles is the parser's view of the scanned file.
type absoluteTitles struct{ parsed sdk.ParsedMedia }

func (a absoluteTitles) ParsedMediaTitle(context.Context, store.MediaID, string) (string, error) {
	return "", nil
}

func (a absoluteTitles) ParsedMediaOrdinal(context.Context, store.MediaID, string) (string, int, error) {
	return a.parsed.Sequence, a.parsed.Index, nil
}

func (a absoluteTitles) ParsedMediaAbsoluteOrdinal(context.Context, store.MediaID, string) (int, error) {
	return a.parsed.AbsoluteOrdinal, nil
}

// TestFilmTVAbsoluteEpisodeLandsOnSeasonAndEpisode: an absolute-numbered file
// is placed through the show's TVmaze episode order, fetched once per show, so
// "[Group] Show - 13" lands on S02E01 when season 1 has 12 episodes; with no
// order (a failed fetch) scoring is unchanged (CORE-0362).
func TestFilmTVAbsoluteEpisodeLandsOnSeasonAndEpisode(t *testing.T) {
	parsed, ok := filmtv.New().Parse("/tv/[Group] Show - 13 [1080p].mkv", sdk.ParseProbe{})
	if !ok || parsed.AbsoluteOrdinal != 13 || parsed.Sequence != "" {
		t.Fatalf("parse = %+v, %v; want absolute 13 with no season", parsed, ok)
	}
	var episodes []string
	for n := 1; n <= 12; n++ {
		episodes = append(episodes, fmt.Sprintf(`{"season":1,"number":%d,"type":"regular"}`, n))
	}
	episodes = append(episodes, `{"season":1,"number":null,"type":"significant_special"}`,
		`{"season":2,"number":1,"type":"regular"}`, `{"season":2,"number":2,"type":"regular"}`)
	document := []byte(`{"id":1,"name":"Show","_embedded":{"episodes":[` + strings.Join(episodes, ",") + `]}}`)
	scraper := plugin.ScraperSpec{ID: "tvmaze-show", LookupTemplate: "/shows/{id}?embed=episodes"}
	frozen := []sdk.Candidate{
		{ID: "1", Title: "Show", Sequence: 1, Index: 12},
		{ID: "1", Title: "Show", Sequence: 1, Index: 13},
		{ID: "1", Title: "Show", Sequence: 2, Index: 1},
	}
	best := func(order *filmtvEpisodeOrder, fetch func(context.Context) ([]byte, error)) (sdk.Candidate, float64, bool) {
		var top sdk.Candidate
		topScore, tied := -1.0, false
		for _, candidate := range frozen {
			var scorer identify.MatchScorer = filmtv.NewScorer()
			if narrowed := order.ScorerFor(context.Background(), identify.CandidateScoring{
				Scraper: scraper, Candidate: candidate, Parsed: parsed, LookupDocument: fetch,
			}); narrowed != nil {
				scorer = narrowed
			}
			switch score := scorer.Score(candidate, parsed); {
			case score > topScore:
				top, topScore, tied = candidate, score, false
			case score == topScore:
				tied = true
			}
		}
		return top, topScore, tied
	}

	fetches := 0
	top, score, tied := best(newFilmTVEpisodeOrder(), func(context.Context) ([]byte, error) {
		fetches++
		return document, nil
	})
	if tied || top.Sequence != 2 || top.Index != 1 || score < filmtv.AutoApplyThreshold {
		t.Fatalf("best = S%02dE%02d score %.2f tied %v; want S02E01 auto-applied", top.Sequence, top.Index, score, tied)
	}
	if fetches != 1 {
		t.Fatalf("episode list fetched %d times; want once per show", fetches)
	}

	_, _, tied = best(newFilmTVEpisodeOrder(), func(context.Context) ([]byte, error) {
		return nil, errors.New("provider down")
	})
	if !tied {
		t.Fatal("a failed episode fetch changed scoring; want the plain scorer's tie")
	}
}
