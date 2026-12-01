package scrape

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/beamfall/core/internal/plugin"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestListChildrenFlattensGroupedRows(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"date":"1997-05","media":[
			{"position":1,"tracks":[{"id":"a","title":"One","position":1},{"id":"b","title":"Two","position":2}]},
			{"position":2,"tracks":"none"},
			{"position":3,"tracks":[{"id":"c","title":"Three","position":1}]}]}`)
	}))
	defer server.Close()

	spec := plugin.ScraperSpec{
		ID: "music", Kind: "http-json", Endpoint: server.URL,
		Children: []sdk.ChildListing{{
			Level: "track", ListTemplate: "/release/{id}", ItemsPath: "media[*].tracks",
			Key: "id", Label: "title", GroupSequence: "position", Index: "position", MaxItems: 2,
		}},
	}
	rows, err := New(WithInsecureLoopback()).ListChildren(t.Context(), spec, 1, "r1", nil, Variables{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Key != "a" || rows[1].Key != "b" {
		t.Fatalf("rows = %+v, want the first two tracks under MaxItems", rows)
	}
	if rows[1].Sequence == nil || *rows[1].Sequence != "1" || rows[1].Index == nil || *rows[1].Index != 2 {
		t.Fatalf("row b = %+v, want disc 1 track 2", rows[1])
	}

	spec.Children[0].MaxItems = 0
	rows, err = New(WithInsecureLoopback()).ListChildren(t.Context(), spec, 1, "r1", nil, Variables{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[2].Key != "c" || *rows[2].Sequence != "3" {
		t.Fatalf("rows = %+v, want three tracks with c on disc 3 past the malformed medium", rows)
	}

	spec.Children[0].ItemsPath = "discs[*].tracks"
	if _, err := New(WithInsecureLoopback()).ListChildren(t.Context(), spec, 1, "r1", nil, Variables{}); err == nil {
		t.Fatal("ListChildren accepted a group path that does not resolve to an array")
	}
}

func TestMapChildRowAcceptsMonthYears(t *testing.T) {
	listing := sdk.ChildListing{Key: "id", Label: "title", Year: "date"}
	for _, date := range []string{"1997", "1997-05", "1997-05-20", "1997-05-20T00:00:00Z"} {
		row, ok := mapChildRow(map[string]any{"id": "x", "title": "X", "date": date}, listing, "", nil)
		if !ok || row.Year == nil || *row.Year != 1997 {
			t.Fatalf("date %q: row = %+v, want year 1997", date, row)
		}
	}
	row, _ := mapChildRow(map[string]any{"id": "x", "date": "1997-13"}, listing, "", nil)
	if row.Year != nil {
		t.Fatalf("invalid month year = %d, want none", *row.Year)
	}
}
