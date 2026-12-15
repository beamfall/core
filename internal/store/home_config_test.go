package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestHomeConfigCRUDAndValidation(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Now().UTC()

	// Empty on fresh store.
	if _, ok, err := st.HomeConfig(ctx, HomeConfigScopeProfile, "profile-default"); err != nil || ok {
		t.Fatalf("expected no config, got ok=%v err=%v", ok, err)
	}

	cfg := HomeConfig{
		Version: 1,
		Hero:    HomeHeroConfig{Enabled: true, Mode: "auto"},
		Shelves: []HomeShelf{
			{
				Title:         "Unwatched Gems",
				HideWhenEmpty: true,
				Display:       HomeShelfDisplay{Style: "shelf", ArtworkSlot: "poster", Limit: 16},
				Source: HomeShelfSource{
					Type: "rules",
					Rules: &SmartRuleGroup{
						Match: "all",
						Conditions: []SmartRuleNode{
							{Field: "watched", Op: "isFalse"},
							{Field: "rating", Op: "gte", Value: 4},
						},
					},
					Sort: &HomeShelfSort{By: "added", Desc: true},
				},
			},
		},
	}
	if err := st.SetHomeConfig(ctx, HomeConfigScopeProfile, "profile-default", cfg, now); err != nil {
		t.Fatalf("SetHomeConfig: %v", err)
	}
	got, ok, err := st.HomeConfig(ctx, HomeConfigScopeProfile, "profile-default")
	if err != nil || !ok {
		t.Fatalf("HomeConfig: ok=%v err=%v", ok, err)
	}
	if len(got.Shelves) != 1 || got.Shelves[0].ID == "" || got.Shelves[0].Title != "Unwatched Gems" {
		t.Fatalf("unexpected saved config: %#v", got)
	}

	// Server template scope.
	if err := st.SetHomeConfig(ctx, HomeConfigScopeServerTemplate, "", cfg, now); err != nil {
		t.Fatalf("SetHomeConfig template: %v", err)
	}
	if _, ok, err := st.HomeConfig(ctx, HomeConfigScopeServerTemplate, ""); err != nil || !ok {
		t.Fatalf("template HomeConfig: ok=%v err=%v", ok, err)
	}

	// Validation: too many shelves.
	tooMany := HomeConfig{Hero: HomeHeroConfig{Enabled: true, Mode: "auto"}}
	for i := 0; i < MaxHomeShelves+1; i++ {
		tooMany.Shelves = append(tooMany.Shelves, HomeShelf{
			Title:   "S",
			Display: HomeShelfDisplay{Style: "shelf", Limit: 10},
			Source:  HomeShelfSource{Type: "builtin", BuiltinKind: "recently-added"},
		})
	}
	if err := st.SetHomeConfig(ctx, HomeConfigScopeProfile, "profile-default", tooMany, now); err == nil {
		t.Fatal("expected error for >MaxHomeShelves")
	}

	// Validation: nested rule group > max depth 2.
	deep := HomeConfig{
		Hero: HomeHeroConfig{Enabled: false, Mode: "auto"},
		Shelves: []HomeShelf{{
			Title:   "Deep",
			Display: HomeShelfDisplay{Style: "grid", Limit: 12},
			Source: HomeShelfSource{
				Type: "rules",
				Rules: &SmartRuleGroup{
					Match: "all",
					Conditions: []SmartRuleNode{{
						Group: &SmartRuleGroup{
							Match: "any",
							Conditions: []SmartRuleNode{{
								Group: &SmartRuleGroup{Match: "all"},
							}},
						},
					}},
				},
			},
		}},
	}
	if err := st.SetHomeConfig(ctx, HomeConfigScopeProfile, "profile-default", deep, now); err == nil {
		t.Fatal("expected error for depth > 2")
	}

	// Delete removes config.
	if err := st.DeleteHomeConfig(ctx, HomeConfigScopeProfile, "profile-default"); err != nil {
		t.Fatalf("DeleteHomeConfig: %v", err)
	}
	if _, ok, err := st.HomeConfig(ctx, HomeConfigScopeProfile, "profile-default"); err != nil || ok {
		t.Fatalf("expected deleted, got ok=%v err=%v", ok, err)
	}
}

func TestEvaluateSmartRulesCrossLibraryAndExtendedOperators(t *testing.T) {
	st, ids := smartFixture(t)
	ctx := context.Background()

	// Mark "Arrival" as watched, "Blue Line" as favorited & rated 8, "Cold Front" in watchlist.
	if _, err := st.SetItemWatched(ctx, "profile-default", ItemTarget{MediaID: ids["Arrival"]}, true, smartLocal); err != nil {
		t.Fatalf("SetItemWatched: %v", err)
	}
	if err := st.SetMediaFavorite(ctx, "profile-default", ids["Blue Line"], true, smartLocal); err != nil {
		t.Fatalf("SetMediaFavorite: %v", err)
	}
	if err := st.SetItemRating(ctx, "profile-default", ItemTarget{MediaID: ids["Blue Line"]}, 8, smartLocal); err != nil {
		t.Fatalf("SetItemRating: %v", err)
	}
	if err := st.SetItemWatchlisted(ctx, "profile-default", ItemTarget{MediaID: ids["Cold Front"]}, true, smartLocal); err != nil {
		t.Fatalf("SetItemWatchlisted: %v", err)
	}

	// Unwatched AND (genre IN [Rock, Jazz]) AND NOT (title is "Cold Front")
	group := SmartRuleGroup{
		Match: "all",
		Conditions: []SmartRuleNode{
			{Field: "watched", Op: "isFalse"},
			{Field: "entity:genre", Op: "in", Value: []any{"rock", "jazz"}},
			{Group: &SmartRuleGroup{
				Match:      "none",
				Conditions: []SmartRuleNode{{Field: "title", Op: "is", Value: "Cold Front"}},
			}},
		},
	}
	items, total, err := st.EvaluateSmartRules(ctx, smartLocal, nil, "profile-default", group, HomeShelfSort{By: "title"}, "", 20, 0)
	if err != nil {
		t.Fatalf("EvaluateSmartRules: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].Title != "Blue Line" {
		t.Fatalf("got items=%v total=%d, want [Blue Line]", items, total)
	}

	// Favorited OR inWatchlist
	favOrWatchlist := SmartRuleGroup{
		Match: "any",
		Conditions: []SmartRuleNode{
			{Field: "favorited", Op: "isTrue"},
			{Field: "inWatchlist", Op: "isTrue"},
		},
	}
	items2, total2, err := st.EvaluateSmartRules(ctx, smartLocal, []LibraryID{"library-local"}, "profile-default", favOrWatchlist, HomeShelfSort{By: "title"}, "", 20, 0)
	if err != nil {
		t.Fatalf("EvaluateSmartRules favOrWatchlist: %v", err)
	}
	gotTitles := []string{}
	for _, it := range items2 {
		gotTitles = append(gotTitles, it.Title)
	}
	if total2 != 2 || !slices.Equal(gotTitles, []string{"Blue Line", "Cold Front"}) {
		t.Fatalf("got %v total=%d, want [Blue Line Cold Front]", gotTitles, total2)
	}

	// Year between 1990 and 2010
	between := SmartRuleGroup{
		Match: "all",
		Conditions: []SmartRuleNode{
			{Field: "year", Op: "between", Value: []any{1990, 2010}},
		},
	}
	items3, total3, err := st.EvaluateSmartRules(ctx, smartLocal, nil, "profile-default", between, HomeShelfSort{By: "year"}, "", 20, 0)
	if err != nil {
		t.Fatalf("EvaluateSmartRules between: %v", err)
	}
	if total3 != 2 || items3[0].Title != "Blue Line" || items3[1].Title != "Cold Front" {
		t.Fatalf("between got %v total=%d", items3, total3)
	}
}

func TestRecentlyAiredSourceItemsAndDefaultHomeConfig(t *testing.T) {
	def := DefaultHomeConfig()
	var ids []string
	for _, sh := range def.Shelves {
		ids = append(ids, sh.ID)
	}
	recentIdx := slices.Index(ids, "recent")
	airedIdx := slices.Index(ids, "recently-aired")
	if recentIdx < 0 || airedIdx != recentIdx+1 {
		t.Fatalf("DefaultHomeConfig shelves = %v, want recently-aired immediately after recent", ids)
	}
	if def.Shelves[airedIdx].Title != "Recently Aired" || def.Shelves[airedIdx].Source.BuiltinKind != "recently-aired" {
		t.Fatalf("recently-aired shelf = %+v", def.Shelves[airedIdx])
	}

	st := openSeeded(t)
	now := time.Date(2026, time.December, 15, 14, 30, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	ctx := context.Background()

	importDated := func(title, field string, date time.Time) MediaID {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: "library-local", Path: "/aired/" + title + ".mkv", Title: title,
			Container: "mkv", Codec: "h264", ContentFingerprint: "fp-aired-" + title,
		})
		if err != nil {
			t.Fatal(err)
		}
		if field != "" {
			if err := st.SetMediaFields(ctx, item.ID, []MediaField{
				{Name: field, Type: EntityFieldDate, Date: date},
			}); err != nil {
				t.Fatal(err)
			}
		}
		return item.ID
	}

	todayID := importDated("Today Ep", "air-date", time.Date(2026, time.December, 15, 0, 0, 0, 0, time.UTC))
	yesterdayID := importDated("Yesterday Film", "release-date", time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC))
	olderID := importDated("Older Ep", "air-date", time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC))
	_ = importDated("Tomorrow Ep", "air-date", time.Date(2026, time.December, 16, 0, 0, 0, 0, time.UTC))
	_ = importDated("Undated Item", "", time.Time{})

	items, err := st.SourceItems(ctx, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}, SourceQuery{
		Kind:  "recently-aired",
		Limit: 20,
	})
	if err != nil {
		t.Fatalf("SourceItems(recently-aired): %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items %+v, want 3 (excluding future and undated)", len(items), items)
	}
	wantOrder := []MediaID{todayID, yesterdayID, olderID}
	wantDates := []string{"Dec 15, 2026", "Dec 14, 2026", "Dec 10, 2026"}
	for i, it := range items {
		if it.ID != wantOrder[i] {
			t.Fatalf("items[%d].ID = %s, want %s", i, it.ID, wantOrder[i])
		}
		if got := it.Subtitle["en"]; got != wantDates[i] {
			t.Fatalf("items[%d].Subtitle[en] = %q, want %q", i, got, wantDates[i])
		}
	}
}

func TestCalendarSourceItems(t *testing.T) {
	st := openSeeded(t)
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	ctx := context.Background()

	// Seed a returning TV show (weekly cadence) with 2 past episodes and 1 future episode on Dec 29,
	// plus an ended show (must NOT project), and a confirmed future entity.
	for _, e := range []Entity{
		{
			ID: "show-weekly", LibraryID: "library-local", Kind: "show", Title: "Weekly Show",
			Fields: []EntityField{{Name: "status", Type: EntityFieldText, Text: "Returning Series"}},
		},
		{ID: "season-weekly", LibraryID: "library-local", Kind: "season", Title: "Season 1"},
		{
			ID: "show-ended", LibraryID: "library-local", Kind: "show", Title: "Ended Show",
			Fields: []EntityField{{Name: "status", Type: EntityFieldText, Text: "Ended"}},
		},
		{
			ID: "show-upcoming", LibraryID: "library-local", Kind: "show", Title: "Upcoming Premiere",
			Fields: []EntityField{{Name: "first-air-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 20, 0, 0, 0, 0, time.UTC)}},
		},
	} {
		if err := st.UpsertEntity(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: "season-weekly", Name: "season-of", ToEntityID: "show-weekly"}); err != nil {
		t.Fatal(err)
	}

	addEp := func(title, field string, date time.Time, linkTo EntityID, rel string) MediaID {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: "library-local", Path: "/cal/" + title + ".mkv", Title: title,
			Container: "mkv", Codec: "h264", Class: MediaClassVideo, ContentFingerprint: "fp-cal-" + title,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, item.ID, []MediaField{{Name: field, Type: EntityFieldDate, Date: date}}); err != nil {
			t.Fatal(err)
		}
		if linkTo != "" {
			if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: linkTo, Name: rel, ToMediaID: item.ID}); err != nil {
				t.Fatal(err)
			}
		}
		return item.ID
	}

	epDec8 := addEp("Ep Dec 8", "air-date", time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC), "season-weekly", "season-episode")
	epDec15 := addEp("Ep Dec 15", "air-date", time.Date(2026, time.December, 15, 0, 0, 0, 0, time.UTC), "season-weekly", "season-episode")
	epDec29 := addEp("Ep Dec 29", "air-date", time.Date(2026, time.December, 29, 0, 0, 0, 0, time.UTC), "season-weekly", "season-episode")
	epEnded := addEp("Ended Ep", "air-date", time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC), "show-ended", "holds")
	filmDec10 := addEp("Film Dec 10", "release-date", time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC), "", "")
	// Out of queried range:
	_ = addEp("Old Nov Ep", "air-date", time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC), "", "")

	// Enable mute on an unrelated media ID so visibility/seen path is also exercised.
	if err := st.SetMute(ctx, "profile-default", MuteKindMedia, "media-alpha", false, true); err != nil {
		t.Fatal(err)
	}

	items, err := st.SourceItems(ctx, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}}, SourceQuery{
		Kind:      "calendar",
		Value:     "2026-12-01..2027-01-10",
		ProfileID: "profile-default",
		Limit:     300,
	})
	if err != nil {
		t.Fatalf("SourceItems(calendar): %v", err)
	}

	type entry struct {
		id       MediaID
		kind     string
		subtitle string
	}
	var got []entry
	for _, it := range items {
		got = append(got, entry{id: it.ID, kind: it.Kind, subtitle: it.Subtitle["en"]})
	}
	// Expected chronological order:
	// Dec 8: Ep Dec 8 (aired)
	// Dec 10: Film Dec 10 (aired)
	// Dec 12: Ended Ep (aired)
	// Dec 15: Ep Dec 15 (aired)
	// Dec 20: show-upcoming (entity, upcoming)
	// Dec 22: show-weekly (expected)
	// Dec 29: Ep Dec 29 (upcoming — skips expected Dec 29!)
	// Jan 5: show-weekly (expected)
	// (Note: Dec 29 skipped for projection, so up to 4 projected: Dec 22, Jan 5, plus Jan 12/19 outside range)
	want := []entry{
		{epDec8, "media", "2026-12-08|aired"},
		{filmDec10, "media", "2026-12-10|aired"},
		{epEnded, "media", "2026-12-12|aired"},
		{epDec15, "media", "2026-12-15|aired"},
		{"show-upcoming", "entity", "2026-12-20|upcoming"},
		{"show-weekly", "entity", "2026-12-22|expected"},
		{epDec29, "media", "2026-12-29|upcoming"},
		{"show-weekly", "entity", "2027-01-05|expected"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("calendar entries =\n  %+v\nwant\n  %+v", got, want)
	}
}

func TestCalendarSourceItemsPluginRulesAndOptOut(t *testing.T) {
	st := openSeeded(t)
	now := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	st.now = func() time.Time { return now }
	ctx := context.Background()

	libPodcast, err := st.CreateLibrary(ctx, "Podcasts", false, "podcasts", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	libPhotos, err := st.CreateLibrary(ctx, "Photos", false, "photos", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	libCustom, err := st.CreateLibrary(ctx, "Custom", false, "custom", "profile-default")
	if err != nil {
		t.Fatal(err)
	}

	// Seed a podcast episode using custom date field "published-at" and a fallback "release-date",
	// plus an ongoing series in libCustom using custom projection statusField "run-state" = "Ongoing".
	addMedia := func(lib LibraryID, name string, fields []MediaField, relEntity EntityID) MediaID {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: lib, Path: "/" + string(lib) + "/" + name + ".mp3", Title: name,
			Container: "mp3", Codec: "mp3", Class: MediaClassAudio, ContentFingerprint: "fp-" + string(lib) + "-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, item.ID, fields); err != nil {
			t.Fatal(err)
		}
		if relEntity != "" {
			if err := st.UpsertEntityRelation(ctx, EntityRelation{FromEntityID: relEntity, Name: "holds", ToMediaID: item.ID}); err != nil {
				t.Fatal(err)
			}
		}
		return item.ID
	}

	// Podcast 1 has both published-at (Dec 14) and release-date (Dec 10) -> first field wins (Dec 14).
	pod1 := addMedia(libPodcast.ID, "Alpha Podcast", []MediaField{
		{Name: "published-at", Type: EntityFieldDate, Date: time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC)},
		{Name: "release-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 10, 0, 0, 0, 0, time.UTC)},
	}, "")
	// Podcast 2 has only release-date (Dec 12) -> falls back to second DateFields entry.
	pod2 := addMedia(libPodcast.ID, "Beta Podcast", []MediaField{
		{Name: "release-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)},
	}, "")
	// Photos media has release-date (Dec 13) -> must be excluded because libPhotos is opted out.
	_ = addMedia(libPhotos.ID, "Gamma Photo", []MediaField{
		{Name: "release-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 13, 0, 0, 0, 0, time.UTC)},
	}, "")

	// Custom series with run-state=Ongoing and pub-date weekly cadence (Dec 8, Dec 15) -> projects MaxFuture=2 (Dec 22, Dec 29).
	if err := st.UpsertEntity(ctx, Entity{
		ID: "custom-series", LibraryID: libCustom.ID, Kind: "series", Title: "Weekly Feed",
		Fields: []EntityField{{Name: "run-state", Type: EntityFieldText, Text: "Ongoing"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, Entity{
		ID: "custom-future", LibraryID: libCustom.ID, Kind: "series", Title: "Future Event",
		Fields: []EntityField{{Name: "event-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 19, 0, 0, 0, 0, time.UTC)}},
	}); err != nil {
		t.Fatal(err)
	}
	c1 := addMedia(libCustom.ID, "Delta Issue", []MediaField{
		{Name: "pub-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 8, 0, 0, 0, 0, time.UTC)},
	}, "custom-series")
	c2 := addMedia(libCustom.ID, "Epsilon Issue", []MediaField{
		{Name: "pub-date", Type: EntityFieldDate, Date: time.Date(2026, time.December, 15, 0, 0, 0, 0, time.UTC)},
	}, "custom-series")

	// Also seed a "Returning Series" show in libPodcast (Projection == nil) — must NOT project!
	if err := st.UpsertEntity(ctx, Entity{
		ID: "pod-show", LibraryID: libPodcast.ID, Kind: "show", Title: "No Project Show",
		Fields: []EntityField{{Name: "status", Type: EntityFieldText, Text: "Returning Series"}},
	}); err != nil {
		t.Fatal(err)
	}
	podShowEp := addMedia(libPodcast.ID, "Zeta Show Ep", []MediaField{
		{Name: "published-at", Type: EntityFieldDate, Date: time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC)},
	}, "pod-show")

	items, err := st.SourceItems(ctx, LibraryFilter{AllowedIDs: []LibraryID{libPodcast.ID, libPhotos.ID, libCustom.ID}}, SourceQuery{
		Kind:      "calendar",
		Value:     "2026-12-01..2027-01-10",
		ProfileID: "profile-default",
		Limit:     300,
		CalendarRules: map[LibraryID]CalendarLibraryRule{
			libPodcast.ID: {
				Enabled:    true,
				DateFields: []string{"published-at", "release-date"},
			},
			libPhotos.ID: {
				Enabled: false,
			},
			libCustom.ID: {
				Enabled:          true,
				DateFields:       []string{"pub-date"},
				EntityDateFields: []string{"event-date"},
				Projection: &CalendarProjectionRule{
					StatusField:    "run-state",
					ActiveStatuses: []string{"Ongoing"},
					DateField:      "pub-date",
					LookbackDays:   28,
					MaxFuture:      2,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("SourceItems(calendar): %v", err)
	}

	type entry struct {
		id       MediaID
		kind     string
		subtitle string
	}
	var got []entry
	for _, it := range items {
		got = append(got, entry{id: it.ID, kind: it.Kind, subtitle: it.Subtitle["en"]})
	}
	want := []entry{
		{c1, "media", "2026-12-08|aired"},
		{podShowEp, "media", "2026-12-11|aired"},
		{pod2, "media", "2026-12-12|aired"},
		{pod1, "media", "2026-12-14|aired"},
		{c2, "media", "2026-12-15|aired"},
		{"custom-future", "entity", "2026-12-19|upcoming"},
		{"custom-series", "entity", "2026-12-22|expected"},
		{"custom-series", "entity", "2026-12-29|expected"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("calendar entries =\n  %+v\nwant\n  %+v", got, want)
	}
}
