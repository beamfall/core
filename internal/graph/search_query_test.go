package graph

import (
	"context"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/searchquery"
)

func TestInteractiveSearchResolversRejectOversizedQueries(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	feedCalled := false
	handler.SetFeedSearcher(feedSearchFunc(func(context.Context, string) ([]FeedSearchResult, error) {
		feedCalled = true
		return nil, nil
	}))
	query := strings.Repeat("é", searchquery.MaxRunes+1)
	for _, test := range []struct {
		name    string
		query   string
		message string
	}{
		{name: "media", query: `query($query:String!){ search(query:$query){ id } }`, message: searchquery.ErrTooLong.Error()},
		{name: "entities", query: `query($query:String!){ searchEntities(query:$query){ id } }`, message: searchquery.ErrTooLong.Error()},
		{name: "combined", query: `query($query:String!){ searchResult(query:$query){ items { id } } }`, message: searchquery.ErrTooLong.Error()},
		{name: "semantic", query: `query($query:String!){ searchResult(query:$query,mode:semantic){ items { id } } }`, message: searchquery.ErrTooLong.Error()},
		{name: "addressed source", query: `query($query:String!){ sourceItems(kind:"all-items",query:$query){ id } }`, message: searchquery.ErrTooLong.Error()},
		{name: "feed directory", query: `query($query:String!){ searchFeeds(query:$query){ feedURL } }`, message: searchquery.ErrTooLong.Error()},
		{name: "operator entity", query: `query($query:String!){ entitySearch(kind:"performer",query:$query){ id } }`, message: "Check the media, entity kind, relation, and attributes."},
	} {
		t.Run(test.name, func(t *testing.T) {
			resp := postGraphJSON(t, handler, authorizeManager, test.query, map[string]any{"query": query})
			if len(resp.Errors) != 1 || resp.Errors[0].Message != test.message {
				t.Fatalf("errors = %+v, want oversized-query refusal", resp.Errors)
			}
		})
	}
	if feedCalled {
		t.Fatal("oversized feed query reached the upstream searcher")
	}

	req := request{Variables: map[string]any{"pluginID": "demo", "scraperID": "lookup", "query": query}}
	for name, run := range map[string]func() error{
		"identify": func() error {
			_, err := handler.identifySearch(t.Context(), auth.Scope{}, req)
			return err
		},
		"fix match": func() error {
			_, err := handler.fixMatchCandidates(t.Context(), auth.Scope{}, req)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := run(); err == nil || err.Error() != searchquery.ErrTooLong.Error() {
				t.Fatalf("error = %v, want oversized-query refusal", err)
			}
		})
	}
}

func TestBoundedSearchQueryRejectsOversizedWhitespaceBeforeTrimming(t *testing.T) {
	t.Parallel()
	query := strings.Repeat(" ", searchquery.MaxRunes+1)
	if got, err := boundedSearchQuery(query); err == nil || got != "" || err.Error() != searchquery.ErrTooLong.Error() {
		t.Fatalf("boundedSearchQuery = %q, %v; want oversized-query refusal", got, err)
	}
}

func TestSourceItemsRejectsOversizedQueryBeforeInvisibleLibraryShortCircuit(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)
	query := strings.Repeat("x", searchquery.MaxRunes+1)
	resp := postGraphJSON(t, handler, authorizeViewer,
		`query($query:String!){ sourceItems(kind:"all-items",libraryIDs:["not-visible"],query:$query){ id } }`,
		map[string]any{"query": query})
	if len(resp.Errors) != 1 || resp.Errors[0].Message != searchquery.ErrTooLong.Error() {
		t.Fatalf("errors = %+v, want oversized-query refusal", resp.Errors)
	}
}

func TestInteractiveSearchRejectsOversizedQueryWithoutStore(t *testing.T) {
	t.Parallel()
	handler := &Handler{}
	req := request{Variables: map[string]any{"query": strings.Repeat("x", searchquery.MaxRunes+1)}}
	if _, err := handler.sourceItems(t.Context(), auth.Scope{}, req); err == nil || err.Error() != searchquery.ErrTooLong.Error() {
		t.Fatalf("sourceItems error = %v, want oversized-query refusal", err)
	}
	if _, err := handler.searchResultRows(t.Context(), auth.Scope{}, req); err == nil || err.Error() != searchquery.ErrTooLong.Error() {
		t.Fatalf("searchResultRows error = %v, want oversized-query refusal", err)
	}
}
