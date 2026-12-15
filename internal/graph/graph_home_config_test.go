package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func postHomeStudioJSON(t *testing.T, handler http.Handler, query string, variables map[string]any) map[string]any {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": query, "variables": variables})
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(body))
	authorizeViewer(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var reply map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return reply
}

func TestHomeStudioGraphRoundTrip(t *testing.T) {
	handler := newTestHandlerWithStore(storetest.Open(t))

	// 1. Default homeConfig
	read := postHomeStudioJSON(t, handler, `query { homeConfig { customized hasOwnerTemplate canEditTemplate hero { enabled mode } shelves { id title hidden } } }`, nil)
	if errs, _ := read["errors"].([]any); len(errs) != 0 {
		t.Fatalf("homeConfig errors: %#v", errs)
	}
	data := read["data"].(map[string]any)["homeConfig"].(map[string]any)
	if data["customized"] != false {
		t.Fatalf("expected customized=false, got %v", data["customized"])
	}

	// 2. homeFilterSchema
	schema := postHomeStudioJSON(t, handler, `query { homeFilterSchema { libraries { id title } fields { key valueType group operators } pinnables { collections { id name } } } }`, nil)
	if errs, _ := schema["errors"].([]any); len(errs) != 0 {
		t.Fatalf("homeFilterSchema errors: %#v", errs)
	}

	// 3. saveHomeConfig with a custom rules shelf
	cfg := map[string]any{
		"version": 1,
		"hero":    map[string]any{"enabled": false, "mode": "auto"},
		"shelves": []map[string]any{
			{
				"id":            "hs_custom_1",
				"title":         "Unwatched Picks",
				"hidden":        false,
				"hideWhenEmpty": true,
				"display":       map[string]any{"style": "grid", "artworkSlot": "poster", "limit": 12},
				"source": map[string]any{
					"type": "rules",
					"rules": map[string]any{
						"match": "all",
						"conditions": []map[string]any{
							{"field": "watched", "op": "isFalse"},
						},
					},
					"sort": map[string]any{"by": "added", "desc": true},
				},
			},
		},
	}
	saved := postHomeStudioJSON(t, handler, `mutation Save($config: HomeConfigInput!) { saveHomeConfig(config: $config) { customized hero { enabled } shelves { id title } } }`, map[string]any{"config": cfg})
	if errs, _ := saved["errors"].([]any); len(errs) != 0 {
		t.Fatalf("saveHomeConfig errors: %#v", errs)
	}
	savedCfg := saved["data"].(map[string]any)["saveHomeConfig"].(map[string]any)
	if savedCfg["customized"] != true {
		t.Fatalf("expected customized=true, got %v", savedCfg["customized"])
	}

	// 4. previewHomeShelf
	prev := postHomeStudioJSON(t, handler, `query Prev($shelf: HomeShelfInput!) { previewHomeShelf(shelf: $shelf, limit: 5) { totalCount items { id title } } }`, map[string]any{
		"shelf": cfg["shelves"].([]map[string]any)[0],
	})
	if errs, _ := prev["errors"].([]any); len(errs) != 0 {
		t.Fatalf("previewHomeShelf errors: %#v", errs)
	}

	// 5. sourceItems(kind: "home-shelf", value: "hs_custom_1")
	src := postHomeStudioJSON(t, handler, `query { sourceItems(kind: "home-shelf", value: "hs_custom_1", limit: 10) { id title } }`, nil)
	if errs, _ := src["errors"].([]any); len(errs) != 0 {
		t.Fatalf("sourceItems home-shelf errors: %#v", errs)
	}

	// 6. resetHomeConfig
	rst := postHomeStudioJSON(t, handler, `mutation { resetHomeConfig { customized } }`, nil)
	if errs, _ := rst["errors"].([]any); len(errs) != 0 {
		t.Fatalf("resetHomeConfig errors: %#v", errs)
	}
	if rst["data"].(map[string]any)["resetHomeConfig"].(map[string]any)["customized"] != false {
		t.Fatalf("expected customized=false after reset")
	}

	// 7. saveDefaultHomeTemplate + resetDefaultHomeTemplate (manager)
	tmplBody, _ := json.Marshal(map[string]any{
		"query":     `mutation SaveTmpl($config: HomeConfigInput!) { saveDefaultHomeTemplate(config: $config) { hasOwnerTemplate } }`,
		"variables": map[string]any{"config": cfg},
	})
	tmplReq := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(tmplBody))
	authorizeManager(tmplReq)
	tmplRec := httptest.NewRecorder()
	handler.ServeHTTP(tmplRec, tmplReq)
	if tmplRec.Code != http.StatusOK {
		t.Fatalf("saveDefaultHomeTemplate status = %d: %s", tmplRec.Code, tmplRec.Body.String())
	}

	rstTmplBody, _ := json.Marshal(map[string]any{
		"query": `mutation { resetDefaultHomeTemplate { hasOwnerTemplate } }`,
	})
	rstTmplReq := httptest.NewRequest(http.MethodPost, "/api/graphql", bytes.NewReader(rstTmplBody))
	authorizeManager(rstTmplReq)
	rstTmplRec := httptest.NewRecorder()
	handler.ServeHTTP(rstTmplRec, rstTmplReq)
	if rstTmplRec.Code != http.StatusOK {
		t.Fatalf("resetDefaultHomeTemplate status = %d: %s", rstTmplRec.Code, rstTmplRec.Body.String())
	}
}

func TestHomeWatchlistCountsVisibleIncomingPartMembers(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	const profile = store.ProfileID("profile-default")
	const parent = store.EntityID("watchlist-parent")
	const part = store.EntityID("watchlist-part")
	bundle := plugin.Bundle{
		ID: "watchlist-fixture", Version: "0.1.0", DisplayName: plugin.L("Watchlist fixture"), MediaLabel: plugin.L("Item"),
		EntityKinds: []plugin.EntityKind{
			{Name: "holder", Archetype: "container", OrderedChildren: true},
			{Name: "part", Archetype: "container", OrderedChildren: true, Relations: []plugin.RelationSpec{
				{Name: "part-of", ToKind: "holder"},
				{Name: "holds", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
		},
		Layouts: []plugin.LayoutSpec{{ID: "home", Role: "browse", Sections: []plugin.SectionSpec{
			{ID: "holders", Kind: "grid", Title: plugin.L("Holders"), Source: plugin.SourceSpec{Kind: "entity-items", EntityKind: "holder"}},
		}}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, time.Now, registry), auth.NewService(st), st, registry)
	library, err := st.CreateLibrary(ctx, "Watchlist fixture", false, string(bundle.ID), profile)
	if err != nil {
		t.Fatal(err)
	}
	for _, entity := range []store.Entity{
		{ID: parent, LibraryID: library.ID, Kind: "holder", Title: "Holder"},
		{ID: part, LibraryID: library.ID, Kind: "part", Title: "Part"},
	} {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertEntityRelation(ctx, store.EntityRelation{FromEntityID: part, Name: "part-of", ToEntityID: parent}); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true}
	for _, title := range []string{"Finished", "Muted"} {
		item, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: "/watchlist/" + title + ".mkv", Title: title,
			Container: "mkv", Codec: "h264", ContentFingerprint: "fp-watchlist-" + title,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
			FromEntityID: part, Name: "holds", ToMediaID: item.ID, SortOrder: new(1),
		}); err != nil {
			t.Fatal(err)
		}
		if title == "Muted" {
			err = st.SetMute(ctx, profile, store.MuteKindMedia, string(item.ID), false, true)
		} else {
			_, err = st.SetItemWatched(ctx, profile, store.ItemTarget{MediaID: item.ID}, true, filter)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetItemWatchlisted(ctx, profile, store.ItemTarget{EntityID: parent}, true, filter); err != nil {
		t.Fatal(err)
	}

	var preview HomeShelfPreviewInfo
	execGraph(t, handler, authorizeViewer,
		`query($shelf: HomeShelfInput!) { previewHomeShelf(shelf: $shelf) { items { id engagement { totalCount remainingCount completed } } } }`,
		map[string]any{"shelf": store.HomeShelf{
			ID: "hs-watchlist", Title: "Watchlist",
			Display: store.HomeShelfDisplay{Style: "shelf", ArtworkSlot: "poster", Limit: 10},
			Source:  store.HomeShelfSource{Type: "builtin", BuiltinKind: "watchlist"},
		}}, "previewHomeShelf", &preview)
	if len(preview.Items) != 1 || preview.Items[0].ID != string(parent) {
		t.Fatalf("Home watchlist = %+v, want card %s", preview.Items, parent)
	}
	want := SourceItemEngagement{TotalCount: 1, Completed: true}
	if got := preview.Items[0].Engagement; got == nil || *got != want {
		t.Fatalf("Home watchlist engagement = %+v, want %+v", got, want)
	}
}

func TestHomeShelfEvaluatesRollUpContainersForAudioMultiVsSingle(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	bundle := plugin.Bundle{
		ID:          "audiokit",
		Version:     "0.1.0",
		DisplayName: plugin.L("Audiokit"),
		MediaLabel:  plugin.L("Cut"),
		EntityKinds: []plugin.EntityKind{
			{Name: "holder", Archetype: "container", OrderedChildren: true, Relations: []plugin.RelationSpec{
				{Name: "holds-cut", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
		},
		Layouts: []plugin.LayoutSpec{{
			ID:   "home",
			Role: "browse",
			Sections: []plugin.SectionSpec{
				{ID: "holders", Kind: "grid", Title: plugin.L("Holders"), Source: plugin.SourceSpec{Kind: "entity-items", EntityKind: "holder"}},
			},
		}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(
		manifest.NewService(st, func() time.Time { return time.Unix(0, 0).UTC() }, registry),
		auth.NewService(st),
		st,
		registry,
	)
	library, err := st.CreateLibrary(ctx, "Audio", false, "audiokit", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	importCut := func(name string) store.MediaID {
		item, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: "/hs/" + name + ".flac", Title: name,
			Container: "flac", Codec: "flac", Class: store.MediaClassAudio, ContentFingerprint: "fp-hs-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	c1 := importCut("Cut 1")
	c2 := importCut("Cut 2")
	single := importCut("Solo Cut")

	for _, e := range []store.Entity{
		{ID: "hs-multi", LibraryID: library.ID, Kind: "holder", Title: "Full Release"},
		{ID: "hs-single", LibraryID: library.ID, Kind: "holder", Title: "Solo Release"},
	} {
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, rel := range []store.EntityRelation{
		{FromEntityID: "hs-multi", Name: "holds-cut", ToMediaID: c1},
		{FromEntityID: "hs-multi", Name: "holds-cut", ToMediaID: c2},
		{FromEntityID: "hs-single", Name: "holds-cut", ToMediaID: single},
	} {
		if err := st.UpsertEntityRelation(ctx, rel); err != nil {
			t.Fatal(err)
		}
	}

	preview := func(rollUp any) []map[string]any {
		src := map[string]any{
			"type":       "library",
			"libraryIDs": []string{string(library.ID)},
		}
		if rollUp != nil {
			src["rollUpContainers"] = rollUp
		}
		reply := postHomeStudioJSON(t, handler, `query Prev($shelf: HomeShelfInput!) { previewHomeShelf(shelf: $shelf, limit: 10) { totalCount items { id kind title } } }`, map[string]any{
			"shelf": map[string]any{
				"id":      "hs-test",
				"title":   "Audio Recent",
				"display": map[string]any{"style": "shelf", "artworkSlot": "poster", "limit": 10},
				"source":  src,
			},
		})
		if errs, _ := reply["errors"].([]any); len(errs) != 0 {
			t.Fatalf("previewHomeShelf errors: %#v", errs)
		}
		rawItems := reply["data"].(map[string]any)["previewHomeShelf"].(map[string]any)["items"].([]any)
		out := make([]map[string]any, 0, len(rawItems))
		for _, item := range rawItems {
			out = append(out, item.(map[string]any))
		}
		return out
	}

	// Default (rollUpContainers omitted): multi-track container collapses into 1 entity,
	// while 1-track single stays media.
	defaultItems := preview(nil)
	if len(defaultItems) != 2 ||
		defaultItems[0]["id"] != string(single) || defaultItems[0]["kind"] != "media" ||
		defaultItems[1]["id"] != "hs-multi" || defaultItems[1]["kind"] != "entity" {
		t.Fatalf("default home-shelf rollUp = %#v, want [%s(media), hs-multi(entity)]", defaultItems, single)
	}

	// Explicit rollUpContainers=false keeps all 3 individual media tracks unrolled.
	rawItems := preview(false)
	if len(rawItems) != 3 {
		t.Fatalf("rollUpContainers=false len = %d, want 3 media items: %#v", len(rawItems), rawItems)
	}
}

func TestRecentlyAiredRollUpPreservesAirDateAndEngagement(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	const profile = store.ProfileID("profile-default")
	const showID = store.EntityID("tv-show-1")
	bundle := plugin.Bundle{
		ID:          "tvkit",
		Version:     "0.1.0",
		DisplayName: plugin.L("TV Kit"),
		MediaLabel:  plugin.L("Episode"),
		MediaSubtitle: []plugin.LocaleString{
			plugin.L("S{sequence} · E{index}"),
		},
		EntityKinds: []plugin.EntityKind{
			{Name: "show", Archetype: "container", OrderedChildren: true, Relations: []plugin.RelationSpec{
				{Name: "holds", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
		},
		Layouts: []plugin.LayoutSpec{{
			ID:   "home",
			Role: "browse",
			Sections: []plugin.SectionSpec{
				{ID: "shows", Kind: "grid", Title: plugin.L("Shows"), Source: plugin.SourceSpec{Kind: "entity-items", EntityKind: "show"}},
			},
		}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, time.Now, registry), auth.NewService(st), st, registry)
	library, err := st.CreateLibrary(ctx, "TV", false, string(bundle.ID), profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, store.Entity{ID: showID, LibraryID: library.ID, Kind: "show", Title: "Severance"}); err != nil {
		t.Fatal(err)
	}

	addMedia := func(title, field string, date time.Time, seq, idx float64, linkShow bool) store.MediaID {
		item, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: "/tv/" + title + ".mkv", Title: title,
			Container: "mkv", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: "fp-tv-" + title,
		})
		if err != nil {
			t.Fatal(err)
		}
		fields := []store.MediaField{
			{Name: "sequence", Type: store.EntityFieldNumber, Number: seq},
			{Name: "index", Type: store.EntityFieldNumber, Number: idx},
		}
		if field != "" {
			fields = append(fields, store.MediaField{Name: field, Type: store.EntityFieldDate, Date: date})
		}
		if err := st.SetMediaFields(ctx, item.ID, fields); err != nil {
			t.Fatal(err)
		}
		if linkShow {
			if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
				FromEntityID: showID, Name: "holds", ToMediaID: item.ID, SortOrder: new(int(idx)),
			}); err != nil {
				t.Fatal(err)
			}
		}
		return item.ID
	}

	now := time.Now().UTC()
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	dNewest := day0.AddDate(0, 0, -1)
	dFilm := day0.AddDate(0, 0, -2)
	dOlder := day0.AddDate(0, 0, -5)
	dFuture := day0.AddDate(0, 0, 3)

	epOld := addMedia("Ep 1", "air-date", dOlder, 1, 1, true)
	epNew := addMedia("Ep 2", "air-date", dNewest, 1, 2, true)
	_ = addMedia("Ep Future", "air-date", dFuture, 1, 3, true)
	filmID := addMedia("Standalone Film", "release-date", dFilm, 0, 0, false)

	if _, err := st.SetItemWatched(ctx, profile, store.ItemTarget{MediaID: epOld}, true, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}

	// 1. previewHomeShelf rolls up show episodes into one entity card keeping the latest air date & unplayed badge.
	var preview HomeShelfPreviewInfo
	execGraph(t, handler, authorizeViewer,
		`query($shelf: HomeShelfInput!) { previewHomeShelf(shelf: $shelf, limit: 10) { items { id kind title subtitle engagement { totalCount remainingCount completed } } } }`,
		map[string]any{"shelf": store.HomeShelf{
			ID: "recently-aired", Title: "Recently Aired",
			Display: store.HomeShelfDisplay{Style: "shelf", ArtworkSlot: "auto", Limit: 20},
			Source:  store.HomeShelfSource{Type: "builtin", BuiltinKind: "recently-aired"},
		}}, "previewHomeShelf", &preview)

	if len(preview.Items) != 2 {
		t.Fatalf("previewHomeShelf items = %+v, want 2 (rolled-up show + standalone film)", preview.Items)
	}
	if preview.Items[0].ID != string(showID) || preview.Items[0].Kind != "entity" {
		t.Fatalf("items[0] = %+v, want entity %s", preview.Items[0], showID)
	}
	if got := preview.Items[0].Subtitle.Resolve("en"); got != dNewest.Format("Jan 2, 2006") {
		t.Fatalf("rolled-up show subtitle = %q, want %q", got, dNewest.Format("Jan 2, 2006"))
	}
	if preview.Items[0].Engagement == nil || preview.Items[0].Engagement.RemainingCount != 2 || preview.Items[0].Engagement.TotalCount != 3 {
		t.Fatalf("rolled-up show engagement = %+v, want remainingCount=2 totalCount=3", preview.Items[0].Engagement)
	}
	if preview.Items[1].ID != string(filmID) || preview.Items[1].Kind != "media" {
		t.Fatalf("items[1] = %+v, want media %s", preview.Items[1], filmID)
	}
	if got := preview.Items[1].Subtitle.Resolve("en"); got != dFilm.Format("Jan 2, 2006") {
		t.Fatalf("film subtitle = %q, want %q", got, dFilm.Format("Jan 2, 2006"))
	}

	// 2. Direct sourceItems(kind: "recently-aired") preserves air date subtitles (never overwritten by MediaSubtitle template).
	var raw []SourceItem
	execGraph(t, handler, authorizeViewer,
		`query { sourceItems(kind: "recently-aired", limit: 10) { id subtitle } }`,
		nil, "sourceItems", &raw)
	if len(raw) != 3 {
		t.Fatalf("sourceItems(recently-aired) = %+v, want 3", raw)
	}
	if raw[0].ID != string(epNew) || raw[0].Subtitle.Resolve("en") != dNewest.Format("Jan 2, 2006") {
		t.Fatalf("raw[0] = %+v, want %s with %q", raw[0], epNew, dNewest.Format("Jan 2, 2006"))
	}
	if raw[1].ID != string(filmID) || raw[2].ID != string(epOld) {
		t.Fatalf("raw order = %+v, want [%s, %s, %s]", raw, epNew, filmID, epOld)
	}
}

func TestCalendarGraphHydratesMediaAndEntities(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	const profile = store.ProfileID("profile-default")
	const showID = store.EntityID("cal-show-1")
	bundle := plugin.Bundle{
		ID:          "calkit",
		Version:     "0.1.0",
		DisplayName: plugin.L("Cal Kit"),
		MediaLabel:  plugin.L("Episode"),
		Calendar: &plugin.CalendarSpec{
			Enabled:          true,
			DateFields:       []string{"air-date", "release-date"},
			EntityDateFields: []string{"air-date", "first-air-date", "release-date"},
			DefaultSelected:  true,
			GroupByContainer: true,
			ArtworkSlot:      "poster",
			CardStyle:        "episode",
			Label:            plugin.L("Airings & Releases"),
			Projection: &plugin.CalendarProjectionSpec{
				StatusField:    "status",
				ActiveStatuses: []string{"Returning Series", "In Production"},
				DateField:      "air-date",
				LookbackDays:   28,
				MaxFuture:      4,
				ExpectedLabel:  plugin.L("Expected"),
			},
		},
		MediaSubtitle: []plugin.LocaleString{
			plugin.L("S{sequence} · E{index}"),
		},
		EntityKinds: []plugin.EntityKind{
			{Name: "show", Archetype: "container", OrderedChildren: true, Relations: []plugin.RelationSpec{
				{Name: "holds", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
		},
		Layouts: []plugin.LayoutSpec{{
			ID:   "home",
			Role: "browse",
			Sections: []plugin.SectionSpec{
				{ID: "shows", Kind: "grid", Title: plugin.L("Shows"), Source: plugin.SourceSpec{Kind: "entity-items", EntityKind: "show"}},
			},
		}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, time.Now, registry), auth.NewService(st), st, registry)
	library, err := st.CreateLibrary(ctx, "TV", false, string(bundle.ID), profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, store.Entity{
		ID: showID, LibraryID: library.ID, Kind: "show", Title: "Slow Horses",
		Fields: []store.EntityField{{Name: "status", Type: store.EntityFieldText, Text: "Returning Series"}},
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	d1 := day0.AddDate(0, 0, -7)
	d2 := day0

	for i, d := range []time.Time{d1, d2} {
		ep, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: "/cal/ep" + string(rune('1'+i)) + ".mkv", Title: "Ep " + string(rune('1'+i)),
			Container: "mkv", Codec: "h264", Class: store.MediaClassVideo, ContentFingerprint: "fp-cal-ep-" + string(rune('1'+i)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, ep.ID, []store.MediaField{
			{Name: "air-date", Type: store.EntityFieldDate, Date: d},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
			FromEntityID: showID, Name: "holds", ToMediaID: ep.ID, SortOrder: new(i + 1),
		}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if _, err := st.SetItemWatched(ctx, profile, store.ItemTarget{MediaID: ep.ID}, true, store.LibraryFilter{AllLibraries: true}); err != nil {
				t.Fatal(err)
			}
		}
	}

	from := day0.AddDate(0, 0, -10).Format("2006-01-02")
	to := day0.AddDate(0, 0, 14).Format("2006-01-02")
	var items []SourceItem
	execGraph(t, handler, authorizeViewer,
		`query($val: String!, $lib: String!) { sourceItems(kind: "calendar", value: $val, libraryID: $lib, limit: 400) { id kind title subtitle container { id title } engagement { completed totalCount remainingCount } } }`,
		map[string]any{"val": from + ".." + to, "lib": string(library.ID)}, "sourceItems", &items)

	if len(items) != 4 {
		t.Fatalf("calendar items = %+v, want 4 (2 aired episodes + 2 expected weekly airings)", items)
	}
	if items[0].Kind != "media" || items[0].Container == nil || items[0].Container.ID != string(showID) ||
		items[0].Engagement == nil || !items[0].Engagement.Completed {
		t.Fatalf("items[0] = %+v, want completed media with container %s", items[0], showID)
	}
	if items[2].Kind != "entity" || items[2].ID != string(showID) ||
		items[2].Subtitle.Resolve("en") != day0.AddDate(0, 0, 7).Format("2006-01-02")+"|expected" {
		t.Fatalf("items[2] = %+v, want expected entity for +7d", items[2])
	}
}

func TestCalendarGraphPluginOptInAndCustomRules(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	const profile = store.ProfileID("profile-default")
	optOutBundle := plugin.Bundle{
		ID:           "optout",
		Version:      "0.1.0",
		DisplayName:  plugin.L("Opt Out"),
		MediaLabel:   plugin.L("Photo"),
		MediaClasses: []string{"image"},
		Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}
	customBundle := plugin.Bundle{
		ID:           "customcal",
		Version:      "0.1.0",
		DisplayName:  plugin.L("Custom Cal"),
		MediaLabel:   plugin.L("Issue"),
		MediaClasses: []string{"audio"},
		Calendar: &plugin.CalendarSpec{
			Enabled:          true,
			DateFields:       []string{"pub-date"},
			GroupByContainer: true,
			ArtworkSlot:      "square",
			CardStyle:        "release",
			Projection: &plugin.CalendarProjectionSpec{
				StatusField:    "feed-state",
				ActiveStatuses: []string{"Active"},
				DateField:      "pub-date",
				LookbackDays:   28,
				MaxFuture:      1,
			},
		},
		EntityKinds: []plugin.EntityKind{
			{Name: "feed", Archetype: "container", OrderedChildren: true, Relations: []plugin.RelationSpec{
				{Name: "holds", ToKind: plugin.MediaKindName, Cardinality: "one"},
			}},
		},
		Layouts: []plugin.LayoutSpec{{
			ID:   "home",
			Role: "browse",
			Sections: []plugin.SectionSpec{
				{ID: "feeds", Kind: "grid", Title: plugin.L("Feeds"), Source: plugin.SourceSpec{Kind: "entity-items", EntityKind: "feed"}},
			},
		}},
	}
	registry, err := newTestPluginRegistry([]plugin.Bundle{optOutBundle, customBundle})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(manifest.NewService(st, time.Now, registry), auth.NewService(st), st, registry)
	libOut, err := st.CreateLibrary(ctx, "Photos", false, string(optOutBundle.ID), profile)
	if err != nil {
		t.Fatal(err)
	}
	libIn, err := st.CreateLibrary(ctx, "Feeds", false, string(customBundle.ID), profile)
	if err != nil {
		t.Fatal(err)
	}
	const feedID = store.EntityID("feed-1")
	if err := st.UpsertEntity(ctx, store.Entity{
		ID: feedID, LibraryID: libIn.ID, Kind: "feed", Title: "Daily Feed",
		Fields: []store.EntityField{{Name: "feed-state", Type: store.EntityFieldText, Text: "Active"}},
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	day0 := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	// Excluded library media with release-date must NOT appear on Calendar.
	photo, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: libOut.ID, Path: "/photos/p1.jpg", Title: "Photo 1",
		Container: "jpg", Codec: "jpeg", Class: store.MediaClassImage, ContentFingerprint: "fp-optout-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMediaFields(ctx, photo.ID, []store.MediaField{
		{Name: "release-date", Type: store.EntityFieldDate, Date: day0},
	}); err != nil {
		t.Fatal(err)
	}

	// Custom library media with pub-date on -7d and 0d -> 2 aired + 1 projected (+7d) due to MaxFuture=1.
	for i, d := range []time.Time{day0.AddDate(0, 0, -7), day0} {
		issue, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: libIn.ID, Path: "/feeds/i" + string(rune('1'+i)) + ".mp3", Title: "Issue " + string(rune('1'+i)),
			Container: "mp3", Codec: "mp3", Class: store.MediaClassAudio, ContentFingerprint: "fp-custom-" + string(rune('1'+i)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, issue.ID, []store.MediaField{
			{Name: "pub-date", Type: store.EntityFieldDate, Date: d},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
			FromEntityID: feedID, Name: "holds", ToMediaID: issue.ID, SortOrder: new(i + 1),
		}); err != nil {
			t.Fatal(err)
		}
	}

	from := day0.AddDate(0, 0, -10).Format("2006-01-02")
	to := day0.AddDate(0, 0, 21).Format("2006-01-02")
	var items []SourceItem
	execGraph(t, handler, authorizeViewer,
		`query($val: String!) { sourceItems(kind: "calendar", value: $val, limit: 400) { id kind libraryID title subtitle } }`,
		map[string]any{"val": from + ".." + to}, "sourceItems", &items)

	if len(items) != 3 {
		t.Fatalf("calendar items = %+v, want 3 (2 aired + 1 projected from customcal; optout excluded)", items)
	}
	for _, it := range items {
		if it.LibraryID != string(libIn.ID) {
			t.Fatalf("unexpected libraryID %q in %+v", it.LibraryID, it)
		}
	}
	if items[2].Kind != "entity" || items[2].ID != string(feedID) ||
		items[2].Subtitle.Resolve("en") != day0.AddDate(0, 0, 7).Format("2006-01-02")+"|expected" {
		t.Fatalf("items[2] = %+v, want expected projection for +7d", items[2])
	}
}
