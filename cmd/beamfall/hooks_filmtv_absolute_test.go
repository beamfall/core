package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/identify"
	"github.com/beamfall/core/internal/plugin"
	filmtv "github.com/beamfall/plugin-filmtv"
	sdk "github.com/beamfall/plugin-sdk"
)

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
