package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

var homeLayoutTestSmart = []SmartCollection{
	{ID: "sc-kids", LibraryID: "lib-a", Name: "Kids"},
	{ID: "sc-noir", LibraryID: "lib-b", Name: "Noir"},
}

// v1EffectiveHomeConfig is manifest.EffectiveHomeConfig's precedence: the
// Profile's home_config, else its CORE-1972 preference over the defaults
// (ignoring the template), else the template, else the defaults.
func v1EffectiveHomeConfig(smart []SmartCollection, tmpl, prof *HomeConfig, pref *SectionOverrideData) HomeConfig {
	switch {
	case prof != nil:
		return *prof
	case pref != nil:
		return ProjectHomeLayoutLegacyPref(homeConfigWithSmart(smart), *pref)
	case tmpl != nil:
		return *tmpl
	default:
		return homeConfigWithSmart(smart)
	}
}

func testShelf(id, title string, src HomeShelfSource) HomeShelf {
	return HomeShelf{ID: id, Title: title, HideWhenEmpty: true, Display: HomeShelfDisplay{Style: "shelf", ArtworkSlot: "auto", Limit: 20}, Source: src}
}

func shelvesByID(cfg HomeConfig, ids ...string) []HomeShelf {
	byID := map[string]HomeShelf{}
	for _, sh := range cfg.Shelves {
		byID[sh.ID] = sh
	}
	out := make([]HomeShelf, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

func roundTripHomeLayout(t *testing.T, doc HomeLayoutDocument) *HomeLayoutDocument {
	t.Helper()
	raw, err := encodeHomeLayoutDocument(doc)
	if err != nil {
		t.Fatal(err)
	}
	out, err := decodeHomeLayoutDocument(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestConvertHomeLayoutsV1ResolvesToSameHome(t *testing.T) {
	t.Parallel()
	base := homeConfigWithSmart(homeLayoutTestSmart)
	playlist := testShelf("hs_aaaaaa", "Road Trip", HomeShelfSource{Type: "playlist", PlaylistID: "pl-1"})
	rules := testShelf("hs_bbbbbb", "Short Films", HomeShelfSource{Type: "rules", Rules: &SmartRuleGroup{Match: "all"}, LibraryIDs: []LibraryID{"lib-a"}})

	tmpl := base
	tmpl.Hero = HomeHeroConfig{Enabled: true, Mode: "shelf", Source: &HomeShelfSource{Type: "playlist", PlaylistID: "pl-1"}}
	tmpl.Shelves = append(shelvesByID(base, "watchlist", "continue", "smart-sc-noir", "recent"), playlist)
	tmpl.Shelves[0].Title = "Saved For Later"
	tmpl.Shelves[2].Display.Limit = 10
	tmpl.Shelves[3].Hidden = true

	profWithTemplate := tmpl
	profWithTemplate.Hero = HomeHeroConfig{Enabled: false, Mode: "auto"}
	profWithTemplate.Shelves = append(shelvesByID(base, "your-most-played", "smart-sc-kids", "continue"), rules, playlist)
	profWithTemplate.Shelves[2].HideWhenEmpty = false
	profWithTemplate.Shelves[4].Title = "Driving Mix"

	profAlone := base
	profAlone.Shelves = append(shelvesByID(base, "recent", "next-up"), rules)
	profAlone.Shelves[0].Display = HomeShelfDisplay{Style: "grid", ArtworkSlot: "poster", Limit: 30}
	profAlone.Shelves[1].Source.LibraryIDs = []LibraryID{"lib-b"}

	retyped := base
	retyped.Shelves = shelvesByID(base, "continue", "recent")
	retyped.Shelves[1].Source = HomeShelfSource{Type: "rules", Rules: &SmartRuleGroup{Match: "any"}}

	unknownSmart := base
	unknownSmart.Shelves = append(shelvesByID(base, "continue"), testShelf("smart-sc-sealed", "Sealed", HomeShelfSource{Type: "collection", CollectionID: "sc-sealed", LibraryIDs: []LibraryID{"lib-enc"}}))
	unknownSmart.Shelves[1].Hidden = true

	pref := SectionOverrideData{SectionOrder: []string{"smart-sc-noir", "gone", "recent", "continue", "recent"}, HiddenSectionIDs: []string{"watchlist", "smart-sc-kids", "ghost"}}
	hideOnly := SectionOverrideData{HiddenSectionIDs: []string{"continue-listening"}}

	for _, tc := range []struct {
		name string
		tmpl *HomeConfig
		prof *HomeConfig
		pref *SectionOverrideData
	}{
		{name: "nothing stored"},
		{name: "template only", tmpl: &tmpl},
		{name: "template and profile config", tmpl: &tmpl, prof: &profWithTemplate},
		{name: "profile config without template", prof: &profAlone},
		{name: "source type change", prof: &retyped},
		{name: "smart shelf outside the defaults", tmpl: &tmpl, prof: &unknownSmart},
		{name: "preference without template", pref: &pref},
		{name: "preference hides only", pref: &hideOnly},
		{name: "preference under template", tmpl: &tmpl, pref: &pref},
		{name: "profile config wins over preference", tmpl: &tmpl, prof: &profAlone, pref: &pref},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configs := map[homeConfigKey]HomeConfig{}
			if tc.tmpl != nil {
				configs[homeConfigKey{HomeConfigScopeServerTemplate, ""}] = *tc.tmpl
			}
			if tc.prof != nil {
				configs[homeConfigKey{HomeConfigScopeProfile, "p1"}] = *tc.prof
			}
			prefs := map[string]SectionOverrideData{}
			if tc.pref != nil {
				prefs["p1"] = *tc.pref
			}
			docs := convertHomeLayoutsV1(homeLayoutTestSmart, configs, prefs)
			var layers []*HomeLayoutDocument
			for _, key := range []homeConfigKey{{HomeLayoutScopeServerTemplate, ""}, {HomeLayoutScopeProfile, "p1"}} {
				if doc, ok := docs[key]; ok {
					layers = append(layers, roundTripHomeLayout(t, doc))
				} else {
					layers = append(layers, nil)
				}
			}
			got := ResolveHomeLayout(HomeLayoutDefaults(homeLayoutTestSmart), layers...)
			want := homeLayoutFromConfig(v1EffectiveHomeConfig(homeLayoutTestSmart, tc.tmpl, tc.prof, tc.pref))
			if !reflect.DeepEqual(got, want) {
				gotJSON, _ := json.MarshalIndent(got, "", " ")
				wantJSON, _ := json.MarshalIndent(want, "", " ")
				t.Fatalf("resolved Home differs\ngot  %s\nwant %s", gotJSON, wantJSON)
			}
			for key, doc := range docs {
				if err := ValidateHomeLayoutDocument(&doc); err != nil {
					t.Fatalf("converted %v fails validation: %v", key, err)
				}
			}
		})
	}
}

func TestResolveHomeLayoutAnchorsUnorderedRows(t *testing.T) {
	t.Parallel()
	base := HomeLayoutDefaults(nil)
	// The template moves watchlist first; a Profile saved before then only
	// ordered recent ahead of continue.
	tmpl := &HomeLayoutDocument{Order: []string{"watchlist", "continue", "next-up", "continue-listening", "recent", "your-most-played"}}
	prof := &HomeLayoutDocument{
		Order: []string{"recent", "continue", "next-up"},
		Added: []HomeLayoutAddedRow{{Key: "custom.abc", CatalogKind: "playlist", Params: HomeLayoutParams{HomeLayoutSourceParams: HomeLayoutSourceParams{PlaylistID: "pl"}}}},
	}
	got := ResolveHomeLayout(base, tmpl, prof)
	var keys []string
	for _, row := range got.Rows {
		keys = append(keys, row.Key)
	}
	want := []string{"watchlist", "recent", "your-most-played", "custom.abc", "continue", "next-up", "continue-listening"}
	if !slices.Equal(keys, want) {
		t.Fatalf("order = %v, want %v", keys, want)
	}
}

func TestValidateHomeLayoutDocument(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", MaxHomeLayoutTitleLen+1)
	for _, tc := range []struct {
		name string
		doc  HomeLayoutDocument
	}{
		{name: "bad key", doc: HomeLayoutDocument{Order: []string{"nope"}}},
		{name: "duplicate order", doc: HomeLayoutDocument{Order: []string{"recent", "recent"}}},
		{name: "ordered and removed", doc: HomeLayoutDocument{Order: []string{"recent"}, Removed: []string{"recent"}}},
		{name: "long title", doc: HomeLayoutDocument{Rows: map[string]HomeLayoutRowOverride{"recent": {Title: map[string]string{"en": long}}}}},
		{name: "bad style", doc: HomeLayoutDocument{Rows: map[string]HomeLayoutRowOverride{"recent": {Params: &HomeLayoutParams{Style: "carousel"}}}}},
		{name: "bad catalog kind", doc: HomeLayoutDocument{Added: []HomeLayoutAddedRow{{Key: "custom.a", CatalogKind: "magic"}}}},
		{name: "incomplete source", doc: HomeLayoutDocument{Added: []HomeLayoutAddedRow{{Key: "custom.a", CatalogKind: "playlist"}}}},
		{name: "plugin row added", doc: HomeLayoutDocument{Added: []HomeLayoutAddedRow{{Key: "plugin.p.r", CatalogKind: "playlist", Params: HomeLayoutParams{HomeLayoutSourceParams: HomeLayoutSourceParams{PlaylistID: "x"}}}}}},
		{name: "wrong version", doc: HomeLayoutDocument{Version: 1}},
	} {
		if err := ValidateHomeLayoutDocument(&tc.doc); err == nil {
			t.Errorf("%s: validation passed", tc.name)
		}
	}
	ok := HomeLayoutDocument{
		Order:   []string{"library.lib-a.recent", "smart.sc-1", "plugin.p.row", "custom.abc", "favorites"},
		Rows:    map[string]HomeLayoutRowOverride{"recent": {Title: map[string]string{"en": " New ", "fr": "Nouveau"}}},
		Removed: []string{"watchlist"},
		Added:   []HomeLayoutAddedRow{{Key: "custom.abc", CatalogKind: "builtin", Params: HomeLayoutParams{HomeLayoutSourceParams: HomeLayoutSourceParams{BuiltinKind: "watchlist"}}}},
	}
	if err := ValidateHomeLayoutDocument(&ok); err != nil {
		t.Fatal(err)
	}
	if ok.Version != HomeLayoutDocumentVersion || ok.Rows["recent"].Title["en"] != "New" {
		t.Fatalf("normalized = %+v", ok)
	}
}

func homeLayoutWrite(scope, scopeID string, base int64) HomeLayoutWrite {
	return HomeLayoutWrite{Scope: scope, ScopeID: scopeID, BaseRevision: base, Actor: "profile:profile-default"}
}

func hideRows(keys ...string) HomeLayoutDocument {
	doc := HomeLayoutDocument{Rows: map[string]HomeLayoutRowOverride{}}
	hidden := true
	for _, key := range keys {
		doc.Rows[key] = HomeLayoutRowOverride{Hidden: &hidden}
	}
	return doc
}

func TestHomeLayoutRevisionsResetRestoreAndConflict(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.UnixMilli(1_000_000)
	const p = "profile-default"

	rev, err := st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 0), hideRows("recent"), now)
	if err != nil || rev != 1 {
		t.Fatalf("first save = %d, %v", rev, err)
	}
	_, err = st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 0), hideRows("watchlist"), now)
	var conflict *HomeLayoutConflictError
	if !errors.As(err, &conflict) || conflict.CurrentRevision != 1 || !errors.Is(err, ErrHomeLayoutConflict) {
		t.Fatalf("stale save err = %v", err)
	}
	if rev, err = st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 1), hideRows("watchlist"), now.Add(time.Second)); err != nil || rev != 2 {
		t.Fatalf("second save = %d, %v", rev, err)
	}
	state, err := st.HomeLayout(ctx, HomeLayoutScopeProfile, p)
	if err != nil || state.Revision != 2 || state.Document == nil || state.Document.BaseRevision != 1 || state.Document.Actor != "profile:profile-default" {
		t.Fatalf("state = %+v, %v", state, err)
	}
	if _, ok := state.Document.Rows["watchlist"]; !ok {
		t.Fatalf("document = %+v", state.Document)
	}
	if rev, err = st.ResetHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 2), now); err != nil || rev != 3 {
		t.Fatalf("reset = %d, %v", rev, err)
	}
	if state, _ = st.HomeLayout(ctx, HomeLayoutScopeProfile, p); state.Document != nil || state.Revision != 3 {
		t.Fatalf("after reset = %+v", state)
	}
	if rev, err = st.RestoreHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 3), 2, now); err != nil || rev != 4 {
		t.Fatalf("restore = %d, %v", rev, err)
	}
	if state, _ = st.HomeLayout(ctx, HomeLayoutScopeProfile, p); state.Document == nil || state.Document.Rows["watchlist"].Hidden == nil {
		t.Fatalf("after restore = %+v", state)
	}
	if rev, err = st.RestoreHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 4), 3, now); err != nil || rev != 5 {
		t.Fatalf("restore of reset = %d, %v", rev, err)
	}
	if rev, err = st.ResetHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 5), now); err != nil || rev != 5 {
		t.Fatalf("reset without document = %d, %v", rev, err)
	}
	history, err := st.HomeLayoutHistory(ctx, HomeLayoutScopeProfile, p)
	if err != nil || len(history) != 5 {
		t.Fatalf("history = %d entries, %v", len(history), err)
	}
	if h := history[0]; h.Kind != HomeLayoutRevisionRestore || h.RestoredFrom != 3 || h.Document != nil {
		t.Fatalf("newest = %+v", h)
	}
	if h := history[2]; h.Kind != HomeLayoutRevisionReset || h.BaseRevision != 2 {
		t.Fatalf("reset entry = %+v", h)
	}

	// The template scope keeps its own revisions; any scope ID is dropped.
	tmplRev, err := st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeServerTemplate, "ignored", 0), hideRows("recent"), now)
	if err != nil || tmplRev != 1 {
		t.Fatalf("template save = %d, %v", tmplRev, err)
	}
	for range 24 {
		if tmplRev, err = st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeServerTemplate, "", tmplRev), hideRows("recent"), now); err != nil {
			t.Fatal(err)
		}
	}
	history, err = st.HomeLayoutHistory(ctx, HomeLayoutScopeServerTemplate, "")
	if err != nil || len(history) != HomeLayoutRetainedRevisions || history[0].Revision != 25 || history[len(history)-1].Revision != 6 {
		t.Fatalf("template history = %d entries (first %d), %v", len(history), history[0].Revision, err)
	}
	if _, err := st.RestoreHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeServerTemplate, "", 25), 2, now); err == nil {
		t.Fatal("restore of a pruned revision passed")
	}
}

func TestHomeLayoutSaveRejectsOversizeDocument(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	doc := HomeLayoutDocument{Rows: map[string]HomeLayoutRowOverride{}}
	for i := range 200 {
		doc.Rows["custom."+strings.Repeat("a", 3)+string(rune('a'+i%26))+strings.Repeat("b", i/26)] = HomeLayoutRowOverride{
			Title: map[string]string{"en": strings.Repeat("t", 120), "de": strings.Repeat("u", 120)},
		}
	}
	_, err := st.SaveHomeLayout(context.Background(), homeLayoutWrite(HomeLayoutScopeProfile, "profile-default", 0), doc, time.Now())
	if err == nil || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("oversize save err = %v", err)
	}
}

func TestHomeLayoutRowLimitCountsResolvedRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.UnixMilli(5_000)
	const p = "profile-default"
	addRows := func(prefix string, n int) HomeLayoutDocument {
		var doc HomeLayoutDocument
		for i := range n {
			doc.Added = append(doc.Added, HomeLayoutAddedRow{
				Key:         fmt.Sprintf("custom.%s%d", prefix, i),
				CatalogKind: "playlist",
				Params:      HomeLayoutParams{HomeLayoutSourceParams: HomeLayoutSourceParams{PlaylistID: "pl"}},
			})
		}
		return doc
	}
	refused := func(name string, err error) {
		t.Helper()
		var invalid ValidationError
		if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "at most 40 rows") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	template := func(base int64, doc HomeLayoutDocument) (int64, error) {
		return st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeServerTemplate, "", base), doc, now)
	}
	profile := func(base int64, doc HomeLayoutDocument) (int64, error) {
		return st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, base), doc, now)
	}

	// The template counts the default rows, and the Profile the template's.
	free := MaxHomeShelves - len(HomeLayoutDefaults(nil).Rows)
	_, err := template(0, addRows("t", free+1))
	refused("template over the limit", err)
	tmplRev, err := template(0, addRows("t", free-2))
	if err != nil {
		t.Fatal(err)
	}
	_, err = profile(0, addRows("p", 3))
	refused("profile over the limit", err)
	if state, err := st.HomeLayout(ctx, HomeLayoutScopeProfile, p); err != nil || state.Revision != 0 {
		t.Fatalf("refused save left %+v, %v", state, err)
	}
	rev, err := profile(0, addRows("p", 2))
	if err != nil {
		t.Fatalf("profile at the limit: %v", err)
	}

	// A removed row frees a place; a hidden one does not.
	swap := addRows("p", 3)
	swap.Rows = hideRows("recent").Rows
	_, err = profile(rev, swap)
	refused("hidden row", err)
	swap.Removed = []string{"watchlist"}
	if rev, err = profile(rev, swap); err != nil {
		t.Fatalf("removed row: %v", err)
	}

	// The template grows to its own limit, which puts the Profile over it.
	if _, err = template(tmplRev, addRows("t", free)); err != nil {
		t.Fatal(err)
	}
	swap.Rows = hideRows("recent", "continue").Rows
	if rev, err = profile(rev, swap); err != nil {
		t.Fatalf("edit that adds no row: %v", err)
	}
	more := addRows("p", 4)
	more.Removed = swap.Removed
	_, err = profile(rev, more)
	refused("growing a layout already over the limit", err)
	fewer := addRows("p", 1)
	fewer.Removed = swap.Removed
	if rev, err = profile(rev, fewer); err != nil {
		t.Fatalf("shrinking: %v", err)
	}
	_, err = st.RestoreHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, rev), 1, now)
	refused("restore over the limit", err)

	// Smart Collections push upstream itself over the limit. Returning to it
	// adds the removed row back, and still passes by reset or by restore.
	library, err := st.CreateLibrary(ctx, "Smart", false, "", p)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := st.CreateSmartCollection(ctx, SmartCollection{LibraryID: library.ID, Name: "Smart"}, now); err != nil {
			t.Fatal(err)
		}
	}
	remove := HomeLayoutDocument{Removed: []string{"watchlist"}}
	if rev, err = profile(rev, remove); err != nil {
		t.Fatalf("removing a row over the limit: %v", err)
	}
	resetRev, err := st.ResetHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, rev), now)
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if rev, err = profile(resetRev, remove); err != nil {
		t.Fatalf("removing the row again: %v", err)
	}
	if _, err = st.RestoreHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, rev), resetRev, now); err != nil {
		t.Fatalf("restoring a reset: %v", err)
	}
}

func TestHomeLayoutLocks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.UnixMilli(5_000)
	const p = "profile-default"
	save := func(base int64, doc HomeLayoutDocument, manager bool) (int64, error) {
		w := homeLayoutWrite(HomeLayoutScopeProfile, p, base)
		w.IgnoreLocks = manager
		return st.SaveHomeLayout(ctx, w, doc, now)
	}

	// Hidden before any lock exists.
	rev, err := save(0, hideRows("continue"), false)
	if err != nil {
		t.Fatal(err)
	}
	lock := HomeLayoutLock{Mode: HomeLayoutLockRows, LockedRows: []string{"continue", "watchlist"}, Actor: "profile:manager"}
	if err := st.SetHomeLayoutLock(ctx, HomeLayoutScopeServerTemplate, "", lock, now); err != nil {
		t.Fatal(err)
	}
	if got, err := st.EffectiveHomeLayoutLock(ctx, p); err != nil || got.Mode != HomeLayoutLockRows || !slices.Equal(got.LockedRows, lock.LockedRows) || got.AtMs != now.UnixMilli() {
		t.Fatalf("effective lock = %+v, %v", got, err)
	}
	// An unrelated change keeps the pre-lock state of locked rows.
	if rev, err = save(rev, hideRows("continue", "recent"), false); err != nil {
		t.Fatalf("unrelated change: %v", err)
	}
	for name, doc := range map[string]HomeLayoutDocument{
		"hide locked":   hideRows("continue", "recent", "watchlist"),
		"remove locked": {Rows: hideRows("continue", "recent").Rows, Removed: []string{"watchlist"}},
		"move locked":   {Rows: hideRows("continue", "recent").Rows, Order: []string{"watchlist", "continue"}},
	} {
		if _, err := save(rev, doc, false); !errors.Is(err, ErrHomeLayoutLocked) {
			t.Fatalf("%s: err = %v", name, err)
		}
		if state, _ := st.HomeLayout(ctx, HomeLayoutScopeProfile, p); state.Revision != rev {
			t.Fatalf("%s changed revision to %d", name, state.Revision)
		}
	}
	// Returning a locked row to the template's state is allowed.
	if rev, err = save(rev, hideRows("recent"), false); err != nil {
		t.Fatalf("unhide locked: %v", err)
	}
	// A Manager may change locked rows.
	if rev, err = save(rev, hideRows("watchlist"), true); err != nil {
		t.Fatalf("manager save: %v", err)
	}
	// A Profile opt-out record overrides the template lock.
	if err := st.SetHomeLayoutLock(ctx, HomeLayoutScopeProfile, p, HomeLayoutLock{Mode: HomeLayoutLockNone, Actor: "profile:manager"}, now); err != nil {
		t.Fatal(err)
	}
	if rev, err = save(rev, hideRows("continue"), false); err != nil {
		t.Fatalf("opted-out save: %v", err)
	}
	if err := st.ClearHomeLayoutLock(ctx, HomeLayoutScopeProfile, p); err != nil {
		t.Fatal(err)
	}
	if err := st.SetHomeLayoutLock(ctx, HomeLayoutScopeServerTemplate, "", HomeLayoutLock{Mode: HomeLayoutLockAll, Actor: "profile:manager"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := save(rev, hideRows("recent"), false); !errors.Is(err, ErrHomeLayoutLocked) {
		t.Fatalf("all lock save err = %v", err)
	}
	if _, err := st.ResetHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, rev), now); !errors.Is(err, ErrHomeLayoutLocked) {
		t.Fatalf("all lock reset err = %v", err)
	}
	if err := st.SetHomeLayoutLock(ctx, HomeLayoutScopeServerTemplate, "", HomeLayoutLock{Mode: HomeLayoutLockRows, Actor: "a"}, now); err == nil {
		t.Fatal("empty rows lock accepted")
	}
}

func TestPrivacyDeleteRemovesHomeLayouts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.UnixMilli(9_000)
	const p = "profile-default"
	if _, err := st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeProfile, p, 0), hideRows("recent"), now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveHomeLayout(ctx, homeLayoutWrite(HomeLayoutScopeServerTemplate, "", 0), hideRows("watchlist"), now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetHomeLayoutLock(ctx, HomeLayoutScopeProfile, p, HomeLayoutLock{Mode: HomeLayoutLockAll, Actor: "profile:" + p}, now); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProfileFootprintAudited(ctx, p, historyDeleteEntry("op-home-layout", MyDataDeleteAll)); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"home_layout_document", "home_layout_revision", "home_layout_lock"} {
		var n int
		// #nosec G202 -- table is drawn from the closed literal list above.
		if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE scope = 'profile' AND scope_id = ?`, p).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rows = %d, %v", table, n, err)
		}
		// #nosec G202 -- table is drawn from the closed literal list above.
		if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE actor = ?`, "profile:"+p).Scan(&n); err != nil || n != 0 {
			t.Fatalf("%s rows still naming the Profile = %d, %v", table, n, err)
		}
	}
	state, err := st.HomeLayout(ctx, HomeLayoutScopeServerTemplate, "")
	if err != nil || state.Document == nil || state.Document.Actor != "" {
		t.Fatalf("template after delete = %+v, %v", state, err)
	}
}

func TestCatalogMigration0177ConvertsV1HomeState(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "catalog.db")
	db, err := openSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	backupDir := filepath.Join(dir, "backups")
	if err := os.Mkdir(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, slog.Default(), db, path, "catalog", migrationsBefore(t, catalogMigrations, "migrate/catalog", "0177"), "migrate/catalog", backupDir); err != nil {
		t.Fatal(err)
	}
	base := DefaultHomeConfig()
	tmpl := base
	tmpl.Shelves = shelvesByID(base, "recent", "continue")
	prof := base
	prof.Shelves = append(shelvesByID(base, "watchlist"), testShelf("hs_cccccc", "Mine", HomeShelfSource{Type: "playlist", PlaylistID: "pl"}))
	pref := NavOverrideData{LayoutSectionOverrides: map[string]SectionOverrideData{"layout-home": {SectionOrder: []string{"recent"}, HiddenSectionIDs: []string{"continue"}}}}
	insert := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustJSON := func(v any) string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	insert(`INSERT INTO home_config (scope, scope_id, version, data_json, updated_at_ms) VALUES ('server_template', '', 1, ?, 1), ('profile', 'p-config', 1, ?, 1)`, mustJSON(tmpl), mustJSON(prof))
	insert(`INSERT INTO nav_override (scope, scope_id, data, updated_at) VALUES ('profile', 'p-pref', ?, 'x'), ('profile', 'p-config', ?, 'x'), ('profile', 'p-other', '{"hiddenNodeIDs":["a"]}', 'x')`, mustJSON(pref), mustJSON(pref))
	if err := migrate(ctx, slog.Default(), db, path, "catalog", catalogMigrations, "migrate/catalog", backupDir); err != nil {
		t.Fatal(err)
	}

	defaults := HomeLayoutDefaults(nil)
	layer := func(scope, scopeID string) *HomeLayoutDocument {
		t.Helper()
		state, err := homeLayoutStateTx(ctx, db, scope, scopeID)
		if err != nil {
			t.Fatal(err)
		}
		if state.Document != nil && (state.Revision != 1 || state.Document.Actor != HomeLayoutMigrationActor) {
			t.Fatalf("%s/%s state = %+v", scope, scopeID, state)
		}
		return state.Document
	}
	tmplDoc := layer(HomeLayoutScopeServerTemplate, "")
	if tmplDoc == nil {
		t.Fatal("template not converted")
	}
	for _, tc := range []struct {
		profile string
		want    HomeConfig
	}{
		{"p-config", prof},
		{"p-pref", ProjectHomeLayoutLegacyPref(base, pref.LayoutSectionOverrides["layout-home"])},
		{"p-none", tmpl},
		{"p-other", tmpl},
	} {
		got := ResolveHomeLayout(defaults, tmplDoc, layer(HomeLayoutScopeProfile, tc.profile))
		if want := homeLayoutFromConfig(tc.want); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s resolved = %+v, want %+v", tc.profile, got, want)
		}
	}
	var kinds int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM home_layout_revision WHERE kind = 'migrate' AND revision = 1 AND base_revision = 0`).Scan(&kinds); err != nil || kinds != 3 {
		t.Fatalf("migrate revisions = %d, %v", kinds, err)
	}
}
