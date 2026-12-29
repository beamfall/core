package store

import (
	"context"
	"database/sql"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// libraryEntitiesCeilingFixture extends libraryEntitiesFixture with Media
// above a "low" ceiling (CORE-3832): Lid 2's d, e and f; Delta's own g, also
// held by the maker Que that Alpha names; and Epsilon's only lid, Lid 4,
// holding h.
func libraryEntitiesCeilingFixture(t *testing.T) (*Store, Library, map[string]MediaID) {
	t.Helper()
	st, lib, _, media := libraryEntitiesFixture(t)
	ctx := context.Background()
	upsertRelatedEntity(t, st, "entity-box-d", lib.ID, "box", "Delta")
	upsertRelatedEntity(t, st, "entity-box-e", lib.ID, "box", "Epsilon")
	upsertRelatedEntity(t, st, "entity-lid-4", lib.ID, "lid", "Lid 4")
	upsertRelatedEntity(t, st, "entity-maker-q", lib.ID, "maker", "Que")
	for _, name := range []string{"g", "h"} {
		item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
			LibraryID: lib.ID, Path: "/shelf/" + name + ".flac", Title: name, Container: "flac", Codec: "flac",
			Class: MediaClassAudio, ContentFingerprint: "fp-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		media[name] = item.ID
	}
	zero := 0
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-box-d", Name: "holds", ToMediaID: media["g"]},
		EntityRelation{FromEntityID: "entity-maker-q", Name: "holds", ToMediaID: media["g"]},
		EntityRelation{FromEntityID: "entity-box-a", Name: "made-by", ToEntityID: "entity-maker-q", SortOrder: &zero},
		EntityRelation{FromEntityID: "entity-lid-4", Name: "lid-of", ToEntityID: "entity-box-e"},
		EntityRelation{FromEntityID: "entity-lid-4", Name: "holds", ToMediaID: media["h"]},
	)
	for _, name := range []string{"d", "e", "f", "g", "h"} {
		if err := st.SetMediaFields(ctx, media[name], []MediaField{{Name: "certification", Type: EntityFieldText, Text: "high"}}); err != nil {
			t.Fatal(err)
		}
	}
	return st, lib, media
}

func lowCeiling(locked bool, granted ...MediaID) LibraryFilter {
	return LibraryFilter{
		AllLibraries:    true,
		Certification:   []CertificationConstraint{{PluginID: "shelf", Allowed: []string{"low"}, AllowUnrated: true, Locked: locked}},
		GrantedMediaIDs: granted,
	}
}

// TestLibraryEntitiesCeilingHidesUnreachableEntities pins CORE-3832: under a
// browse ceiling an Entity that reaches Media, its own or a child's, but none
// the ceiling admits is left out of Totals, Total, the page, Letters, parent
// bylines and child counts. An Entity that reaches no Media stays.
func TestLibraryEntitiesCeilingHidesUnreachableEntities(t *testing.T) {
	t.Parallel()
	st, lib, _ := libraryEntitiesCeilingFixture(t)
	ctx := context.Background()
	totals := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"box", "lid", "maker"},
		ReachKinds: map[string][]string{"box": {"lid"}},
	}
	got, err := st.LibraryEntities(ctx, lowCeiling(false), totals)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"box": 3, "lid": 1, "maker": 2}; !reflect.DeepEqual(got.Totals, want) {
		t.Fatalf("restricted Totals = %v, want %v", got.Totals, want)
	}

	page := LibraryEntitiesQuery{LibraryID: lib.ID, Kind: "box", ChildKinds: []string{"lid"}, ParentKinds: []string{"maker"}}
	got, err = st.LibraryEntities(ctx, lowCeiling(false), page)
	if err != nil {
		t.Fatal(err)
	}
	if ids := libraryEntityIDs(got.Items); got.Total != 3 || !reflect.DeepEqual(ids, []MediaID{"entity-box-a", "entity-box-b", "entity-box-c"}) {
		t.Fatalf("restricted page = %v (total %d), want Alpha, beta and Gamma", ids, got.Total)
	}
	var letters []string
	for _, letter := range got.Letters {
		letters = append(letters, letter.Letter)
	}
	if want := []string{"A", "B", "G"}; !reflect.DeepEqual(letters, want) {
		t.Fatalf("restricted Letters = %v, want %v", letters, want)
	}
	alpha := got.Items[0]
	// Lid 2's Media are all above the ceiling; Alpha keeps Lid 1 (a, b, c) and its own.
	if alpha.ChildCount != 1 || alpha.ChildCounts["lid"] != 1 || alpha.MediaCount != 4 {
		t.Fatalf("Alpha counts = %d %v / %d, want 1 lid and 4 visible Media", alpha.ChildCount, alpha.ChildCounts, alpha.MediaCount)
	}
	want := []LibraryEntityRef{{ID: "entity-maker-m", Title: "Em"}, {ID: "entity-maker-z", Title: "Zed"}}
	if !reflect.DeepEqual(alpha.Parents, want) {
		t.Fatalf("Alpha parents = %+v, want %+v (Que hidden)", alpha.Parents, want)
	}
}

// TestLibraryEntitiesCeilingKeepsAdmittedEntities pins that an unrestricted
// read, a Locked ceiling and AccessGrants on the hidden Media keep every
// Entity, as they keep the Media in a Media browse.
func TestLibraryEntitiesCeilingKeepsAdmittedEntities(t *testing.T) {
	t.Parallel()
	st, lib, media := libraryEntitiesCeilingFixture(t)
	ctx := context.Background()
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"box", "lid", "maker"}, Kind: "box",
		ChildKinds: []string{"lid"}, ParentKinds: []string{"maker"},
		ReachKinds: map[string][]string{"box": {"lid"}},
	}
	for name, filter := range map[string]LibraryFilter{
		"unrestricted": {AllLibraries: true},
		"locked":       lowCeiling(true),
		"granted":      lowCeiling(false, media["d"], media["e"], media["f"], media["g"], media["h"]),
	} {
		got, err := st.LibraryEntities(ctx, filter, query)
		if err != nil {
			t.Fatal(err)
		}
		if want := map[string]int{"box": 5, "lid": 3, "maker": 3}; !reflect.DeepEqual(got.Totals, want) {
			t.Fatalf("%s Totals = %v, want %v", name, got.Totals, want)
		}
		if got.Total != 5 || len(got.Items) != 5 {
			t.Fatalf("%s page = %d items (total %d), want all five boxes", name, len(got.Items), got.Total)
		}
		if alpha := got.Items[0]; alpha.ChildCount != 2 || len(alpha.Parents) != 3 || alpha.MediaCount != 7 {
			t.Fatalf("%s Alpha = %d children, %d parents, %d Media; want 2, 3, 7", name, alpha.ChildCount, len(alpha.Parents), alpha.MediaCount)
		}
	}
}

// deepCeilingFixture extends libraryEntitiesCeilingFixture with a hierarchy
// below the box level (CORE-3833): the row "Row" holds the crate "Crate",
// which holds the box Epsilon, whose only Media is Lid 4's h, above the
// ceiling; the row "Row V" holds the crate "Crate V", which holds Alpha.
// Neither row nor crate links Media of its own.
func deepCeilingFixture(t *testing.T) (*Store, Library, map[string]MediaID) {
	t.Helper()
	st, lib, media := libraryEntitiesCeilingFixture(t)
	upsertRelatedEntity(t, st, "entity-crate-c", lib.ID, "crate", "Crate")
	upsertRelatedEntity(t, st, "entity-crate-v", lib.ID, "crate", "Crate V")
	upsertRelatedEntity(t, st, "entity-row-r", lib.ID, "row", "Row")
	upsertRelatedEntity(t, st, "entity-row-v", lib.ID, "row", "Row V")
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-box-e", Name: "in", ToEntityID: "entity-crate-c"},
		EntityRelation{FromEntityID: "entity-crate-c", Name: "on", ToEntityID: "entity-row-r"},
		EntityRelation{FromEntityID: "entity-box-a", Name: "in", ToEntityID: "entity-crate-v"},
		EntityRelation{FromEntityID: "entity-crate-v", Name: "on", ToEntityID: "entity-row-v"},
	)
	return st, lib, media
}

// TestLibraryEntitiesCeilingHidesDeepReach pins CORE-3833: an Entity with no
// Media of its own whose reached Media, three hops down, are all above the
// ceiling is left out of Totals, the page and parent bylines, and each listed
// Entity counts the Media of its whole reach.
func TestLibraryEntitiesCeilingHidesDeepReach(t *testing.T) {
	t.Parallel()
	st, lib, media := deepCeilingFixture(t)
	ctx := context.Background()
	reach := map[string][]string{"row": {"crate"}, "crate": {"box"}, "box": {"lid"}}
	query := LibraryEntitiesQuery{
		LibraryID: lib.ID, Kinds: []string{"row", "crate", "box"}, Kind: "row",
		ChildKinds: []string{"crate"}, ReachKinds: reach,
	}
	for _, tc := range []struct {
		name          string
		filter        LibraryFilter
		rows          []MediaID
		totals        map[string]int
		rowV, rowR    int
		crateParentsV int
	}{
		{"unrestricted", LibraryFilter{AllLibraries: true}, []MediaID{"entity-row-r", "entity-row-v"},
			map[string]int{"row": 2, "crate": 2, "box": 5}, 7, 1, 1},
		{"granted", lowCeiling(false, media["d"], media["e"], media["f"], media["g"], media["h"]), []MediaID{"entity-row-r", "entity-row-v"},
			map[string]int{"row": 2, "crate": 2, "box": 5}, 7, 1, 1},
		{"restricted", lowCeiling(false), []MediaID{"entity-row-v"},
			map[string]int{"row": 1, "crate": 1, "box": 3}, 4, 0, 1},
	} {
		got, err := st.LibraryEntities(ctx, tc.filter, query)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Totals, tc.totals) {
			t.Fatalf("%s Totals = %v, want %v", tc.name, got.Totals, tc.totals)
		}
		if ids := libraryEntityIDs(got.Items); !reflect.DeepEqual(ids, tc.rows) || got.Total != len(tc.rows) {
			t.Fatalf("%s rows = %v (total %d), want %v", tc.name, ids, got.Total, tc.rows)
		}
		for _, item := range got.Items {
			want := tc.rowV
			if item.Item.ID == "entity-row-r" {
				want = tc.rowR
			}
			if item.MediaCount != want {
				t.Fatalf("%s %s MediaCount = %d, want %d", tc.name, item.Item.ID, item.MediaCount, want)
			}
		}
		// A box page names its crate as a parent only when the crate is visible.
		boxes, err := st.LibraryEntities(ctx, tc.filter, LibraryEntitiesQuery{
			LibraryID: lib.ID, Kind: "box", ChildKinds: []string{"lid"}, ParentKinds: []string{"crate"}, ReachKinds: reach,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range boxes.Items {
			named := slices.ContainsFunc(item.Parents, func(p LibraryEntityRef) bool { return p.Title == "Crate" })
			if item.Item.ID == "entity-box-e" && !named {
				t.Fatalf("%s Epsilon parents = %+v, want Crate", tc.name, item.Parents)
			}
			if item.Item.ID == "entity-box-a" && len(item.Parents) != tc.crateParentsV {
				t.Fatalf("%s Alpha parents = %+v, want Crate V", tc.name, item.Parents)
			}
		}
	}
}

// TestEntityCardLinksOmitCeilingHiddenTargets pins CORE-3833 for card links:
// they judge a linked Entity by the predicate and the plugin reach kinds the
// libraryEntities list uses. The tag "Tag" reaches no Media and stays
// visible, but its links to Epsilon (one hop above hidden Media), Row (three
// hops) and Que are named neither in card credits nor in target links for a
// restricted Profile. Que holds only hidden Media; Alpha, whose Media are
// visible, names it as maker, which an incoming-link reach would have counted
// and so leaked a title the list hides. Em stays; an unrestricted read, a
// Locked ceiling and AccessGrants keep every link.
func TestEntityCardLinksOmitCeilingHiddenTargets(t *testing.T) {
	t.Parallel()
	st, lib, media := deepCeilingFixture(t)
	ctx := context.Background()
	reach := map[string][]string{"row": {"crate"}, "crate": {"box"}, "box": {"lid"}}
	st.SetEntityReachKinds(map[string]map[string][]string{"shelf": reach})
	upsertRelatedEntity(t, st, "entity-tag-t", lib.ID, "tag", "Tag")
	relateEntities(t, st,
		EntityRelation{FromEntityID: "entity-tag-t", Name: "tags", ToEntityID: "entity-box-e"},
		EntityRelation{FromEntityID: "entity-tag-t", Name: "tags", ToEntityID: "entity-row-r"},
		EntityRelation{FromEntityID: "entity-tag-t", Name: "tags", ToEntityID: "entity-maker-m"},
		EntityRelation{FromEntityID: "entity-tag-t", Name: "tags", ToEntityID: "entity-maker-q"},
	)
	all := []string{"Em", "Epsilon", "Que", "Row"}
	for _, tc := range []struct {
		name   string
		filter LibraryFilter
		want   []string
	}{
		{"unrestricted", LibraryFilter{AllLibraries: true}, all},
		{"locked", lowCeiling(true), all},
		{"granted", lowCeiling(false, media["g"], media["h"]), all},
		{"restricted", lowCeiling(false), []string{"Em"}},
	} {
		details, err := st.ReadEntityCardDetails(ctx, tc.filter, []EntityID{"entity-tag-t"})
		if err != nil {
			t.Fatal(err)
		}
		card, ok := details["entity-tag-t"]
		if !ok {
			t.Fatalf("%s card details omit the visible Tag", tc.name)
		}
		var credits []string
		for _, credit := range card.Credits {
			credits = append(credits, credit.Title)
		}
		slices.Sort(credits)
		if !slices.Equal(credits, tc.want) {
			t.Fatalf("%s card credits = %v, want %v", tc.name, credits, tc.want)
		}
		targets, err := st.EntityTargetLinksBatch(ctx, tc.filter, []EntityID{"entity-tag-t"})
		if err != nil {
			t.Fatal(err)
		}
		var linked []string
		for _, link := range targets["entity-tag-t"] {
			linked = append(linked, link.Title)
		}
		slices.Sort(linked)
		if !slices.Equal(linked, tc.want) {
			t.Fatalf("%s target links = %v, want %v", tc.name, linked, tc.want)
		}
		// The list, given the same kinds, shows exactly the linked Entities
		// the card names.
		listed := map[string]bool{}
		for _, kind := range []string{"box", "row", "maker"} {
			page, err := st.LibraryEntities(ctx, tc.filter, LibraryEntitiesQuery{LibraryID: lib.ID, Kind: kind, ReachKinds: reach})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range page.Items {
				listed[item.Item.Title] = true
			}
		}
		for _, title := range all {
			if listed[title] != slices.Contains(tc.want, title) {
				t.Fatalf("%s list shows %s = %v, card names it = %v", tc.name, title, listed[title], slices.Contains(tc.want, title))
			}
		}
	}
}

// TestLibraryEntitiesCeilingHidesTrashedExtraAndMissingReach pins CORE-4065:
// under a restricted browse certification ceiling, an Entity whose reached
// Media are all trashed, extras or wholly missing on disk is hidden from
// LibraryEntities (Totals, Items, Letters, and ancestor reach) and from
// entityHiddenByCeilingLocked, on both the catalog and encrypted planes.
// Unrestricted reads remain unchanged.
func TestLibraryEntitiesCeilingHidesTrashedExtraAndMissingReach(t *testing.T) {
	for _, plane := range []string{"catalog", "encrypted"} {
		t.Run(plane, func(t *testing.T) {
			ctx := context.Background()
			var (
				st      *Store
				library Library
				writer  *sql.DB
			)
			if plane == "encrypted" {
				var seed Media
				st, seed = seededEncryptedMedia(t, "ceiling-visibility-seed")
				t.Cleanup(func() {
					if err := st.Close(); err != nil {
						t.Error(err)
					}
				})
				if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET plugin_id = 'shelf' WHERE id = ?`, seed.LibraryID); err != nil {
					t.Fatal(err)
				}
				st.mu.Lock()
				var err error
				library, err = st.libraryByIDLocked(ctx, seed.LibraryID)
				st.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				writer = st.encryptedDBs[library.ID].writer
			} else {
				st, library, _ = relatedFixture(t)
				writer = st.catalogW
			}

			reach := map[string][]string{"crate": {"box"}}
			st.SetEntityReachKinds(map[string]map[string][]string{"shelf": reach})

			for id, title := range map[EntityID]string{
				"box-empty":   "Alpha Empty",
				"box-extra":   "Bravo Extra",
				"box-missing": "Charlie Missing",
				"box-ok":      "Delta Ok",
				"box-trashed": "Echo Trashed",
			} {
				upsertRelatedEntity(t, st, id, library.ID, "box", title)
			}
			upsertRelatedEntity(t, st, "crate-deep", library.ID, "crate", "Crate Deep")

			media := map[string]MediaID{}
			for _, name := range []string{"trashed", "extra", "missing", "ok"} {
				item, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
					LibraryID: library.ID, Path: "/shelf/" + name + ".flac", Title: name,
					Container: "flac", Codec: "flac", Class: MediaClassAudio, ContentFingerprint: "fp-" + name,
				})
				if err != nil {
					t.Fatal(err)
				}
				media[name] = item.ID
			}
			relateEntities(t, st,
				EntityRelation{FromEntityID: "box-trashed", Name: "holds", ToMediaID: media["trashed"]},
				EntityRelation{FromEntityID: "box-extra", Name: "holds", ToMediaID: media["extra"]},
				EntityRelation{FromEntityID: "box-missing", Name: "holds", ToMediaID: media["missing"]},
				EntityRelation{FromEntityID: "box-ok", Name: "holds", ToMediaID: media["ok"]},
				EntityRelation{FromEntityID: "box-trashed", Name: "in", ToEntityID: "crate-deep"},
			)

			execMustUpdate := func(query string, arg any) {
				t.Helper()
				res, err := writer.ExecContext(ctx, query, arg)
				if err != nil {
					t.Fatal(err)
				}
				if n, err := res.RowsAffected(); err != nil || n == 0 {
					t.Fatalf("exec %q updated %d rows (err=%v), want >= 1", query, n, err)
				}
			}
			execMustUpdate(`UPDATE media SET trashed_at_ms = 1 WHERE id = ?`, media["trashed"])
			execMustUpdate(`UPDATE media SET extra = 1 WHERE id = ?`, media["extra"])
			execMustUpdate(`UPDATE media_file SET missing_at_ms = 1 WHERE media_id = ?`, media["missing"])

			restricted := lowCeiling(false)
			query := LibraryEntitiesQuery{
				LibraryID:  library.ID,
				Kinds:      []string{"box", "crate"},
				Kind:       "box",
				ReachKinds: reach,
			}
			got, err := st.LibraryEntities(ctx, restricted, query)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[string]int{"box": 2}; !reflect.DeepEqual(got.Totals, want) {
				t.Fatalf("restricted Totals = %v, want %v", got.Totals, want)
			}
			if ids := libraryEntityIDs(got.Items); got.Total != 2 || !reflect.DeepEqual(ids, []MediaID{"box-empty", "box-ok"}) {
				t.Fatalf("restricted boxes = %v (total %d), want [box-empty box-ok]", ids, got.Total)
			}
			var letters []string
			for _, letter := range got.Letters {
				letters = append(letters, letter.Letter)
			}
			if want := []string{"A", "D"}; !reflect.DeepEqual(letters, want) {
				t.Fatalf("restricted Letters = %v, want %v", letters, want)
			}

			for id, wantHidden := range map[EntityID]bool{
				"box-trashed": true,
				"box-extra":   true,
				"box-missing": true,
				"crate-deep":  true,
				"box-ok":      false,
				"box-empty":   false,
			} {
				st.mu.Lock()
				hidden, err := st.entityHiddenByCeilingLocked(ctx, restricted, library, id)
				st.mu.Unlock()
				if err != nil {
					t.Fatalf("entityHiddenByCeilingLocked(%s): %v", id, err)
				}
				if hidden != wantHidden {
					t.Fatalf("entityHiddenByCeilingLocked(%s) = %v, want %v", id, hidden, wantHidden)
				}
			}

			unrestricted := LibraryFilter{AllLibraries: true}
			allBoxes, err := st.LibraryEntities(ctx, unrestricted, query)
			if err != nil {
				t.Fatal(err)
			}
			if want := map[string]int{"box": 5, "crate": 1}; !reflect.DeepEqual(allBoxes.Totals, want) {
				t.Fatalf("unrestricted Totals = %v, want %v", allBoxes.Totals, want)
			}
			wantAll := []MediaID{"box-empty", "box-extra", "box-missing", "box-ok", "box-trashed"}
			if ids := libraryEntityIDs(allBoxes.Items); allBoxes.Total != 5 || !reflect.DeepEqual(ids, wantAll) {
				t.Fatalf("unrestricted boxes = %v (total %d), want %v", ids, allBoxes.Total, wantAll)
			}
			crates, err := st.LibraryEntities(ctx, unrestricted, LibraryEntitiesQuery{
				LibraryID:  library.ID,
				Kind:       "crate",
				ReachKinds: reach,
			})
			if err != nil {
				t.Fatal(err)
			}
			if ids := libraryEntityIDs(crates.Items); crates.Total != 1 || !reflect.DeepEqual(ids, []MediaID{"crate-deep"}) {
				t.Fatalf("unrestricted crates = %v (total %d), want [crate-deep]", ids, crates.Total)
			}
		})
	}
}

// TestLibraryEntityDirectReachSeeksRelations pins the query plan behind
// libraryEntityDirectReach (CORE-4065): under a restricted certification
// ceiling, the direct-reach query seeks entity_relation through an index
// rather than scanning it, and looks up media by primary key.
func TestLibraryEntityDirectReachSeeksRelations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	certClause, certArgs := certificationFilterSQL(lowCeiling(false).Certification, false, nil)
	args := slices.Concat(certArgs, []any{LibraryID("lib"), LibraryID("lib")})
	rows, err := st.catalogR.QueryContext(ctx, "EXPLAIN QUERY PLAN "+libraryEntityDirectReachSQL(certClause), args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	plan := strings.Join(out, "; ")
	if strings.Contains(plan, "SCAN r") || !strings.Contains(plan, "SEARCH r USING ") || !strings.Contains(plan, "entity_relation_") || !strings.Contains(plan, "(from_entity_id=?") {
		t.Fatalf("direct-reach plan = %q, want entity_relation sought via index on from_entity_id", plan)
	}
	if !strings.Contains(plan, "SEARCH m USING INDEX sqlite_autoindex_media_1 (id=?)") {
		t.Fatalf("direct-reach plan = %q, want media sought by primary key", plan)
	}
}
