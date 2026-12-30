package graph

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// childNames returns the sorted child field names of a nested schema entry,
// or nil if the entry has no children.
func childNames(children []NestedField) []string {
	names := make([]string, 0, len(children))
	for _, c := range children {
		names = append(names, c.Name)
	}
	return names
}

func argumentNames(args []NestedArgument) []string {
	names := make([]string, 0, len(args))
	for _, a := range args {
		names = append(names, a.Name)
	}
	return names
}

func topLevel(t *testing.T, field string) NestedSchemaField {
	t.Helper()
	for _, e := range NestedSchema() {
		if e.Field == field {
			return e
		}
	}
	t.Fatalf("NestedSchema() missing top-level field %q", field)
	return NestedSchemaField{}
}

// TestNestedSchemaCoversEveryDispatchedField asserts the nested schema is
// complete: every field the dispatcher routes (serverInfo + every scopedField)
// has exactly one entry, so the artifact can never silently omit a field
// execute() actually serves. The init() completeness guard already panics on a
// missing resultTypes entry at package load; this pins the end-to-end coverage.
func TestNestedSchemaCoversEveryDispatchedField(t *testing.T) {
	t.Parallel()
	schema := NestedSchema()
	got := map[string]int{}
	for _, e := range schema {
		got[e.Field]++
	}
	want := map[string]bool{"serverinfo": true}
	for name := range scopedFields {
		want[name] = true
	}
	for name := range want {
		if got[name] != 1 {
			t.Errorf("field %q appears %d times in NestedSchema, want exactly 1", name, got[name])
		}
	}
	for _, e := range schema {
		if !want[e.Field] {
			t.Errorf("NestedSchema has unexpected non-dispatched field %q", e.Field)
		}
	}
}

// TestNestedSchemaDeterministic asserts two generations are byte-identical and
// every children slice is sorted by name — the property the golden gate depends
// on (an unstable order would flap CI).
func TestNestedSchemaDeterministic(t *testing.T) {
	t.Parallel()
	a, b := NestedSchema(), NestedSchema()
	if !reflect.DeepEqual(a, b) {
		t.Fatal("NestedSchema() is not deterministic across calls")
	}
	rawA, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		t.Fatalf("marshal first NestedSchema: %v", err)
	}
	rawB, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		t.Fatalf("marshal second NestedSchema: %v", err)
	}
	if !bytes.Equal(rawA, rawB) {
		t.Fatal("NestedSchema() JSON encoding is not byte-identical across calls")
	}
	if !slices.IsSortedFunc(a, func(x, y NestedSchemaField) int {
		return cmpStr(x.Field, y.Field)
	}) {
		t.Error("top-level fields are not sorted by name")
	}
	for _, e := range a {
		if !slices.IsSortedFunc(e.Arguments, func(x, y NestedArgument) int {
			return cmpStr(x.Name, y.Name)
		}) {
			t.Errorf("%s arguments not sorted: %v", e.Field, argumentNames(e.Arguments))
		}
	}
	var walk func(fields []NestedField)
	walk = func(fields []NestedField) {
		if !slices.IsSortedFunc(fields, func(x, y NestedField) int { return cmpStr(x.Name, y.Name) }) {
			t.Errorf("nested children not sorted: %v", childNames(fields))
		}
		for _, f := range fields {
			walk(f.Children)
		}
	}
	for _, e := range a {
		walk(e.Children)
	}
}

func cmpStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func TestNestedSchemaSourceItemsArguments(t *testing.T) {
	t.Parallel()
	si := topLevel(t, "sourceitems")
	wantNames := []string{
		"creditRole", "entityFilter", "entityID", "entityKind", "excludeEditionGroupOf", "fieldFilters", "filters",
		"home", "homeFocus", "kind", "layoutID", "libraryID", "libraryIDs", "limit", "mode", "offset", "playedAfter",
		"playedBefore", "progressFilter", "query", "sectionID", "seed", "sortCreditRole", "sortKey", "timeZone", "value",
	}
	if got := argumentNames(si.Arguments); !slices.Equal(got, wantNames) {
		t.Fatalf("sourceItems arguments = %v, want %v", got, wantNames)
	}
	ambient := topLevel(t, "ambientqueue")
	if !reflect.DeepEqual(ambient.Arguments, si.Arguments) {
		t.Fatalf("ambientQueue arguments = %#v, want shared Source arguments %#v", ambient.Arguments, si.Arguments)
	}
	media := topLevel(t, "media")
	if want := []NestedArgument{{Name: "id", Kind: "string"}}; !reflect.DeepEqual(media.Arguments, want) {
		t.Fatalf("media arguments = %#v, want %#v", media.Arguments, want)
	}
	searchResult := topLevel(t, "searchresult")
	want := []NestedArgument{
		{Name: "libraryIDs", Kind: "list", Optional: true, Elem: &NestedArgument{Kind: "string"}},
		{Name: "limit", Kind: "int", Optional: true},
		{Name: "mode", Kind: "string", Optional: true, Enum: []string{"auto", "keyword", "recommend", "semantic"}},
		{Name: "offset", Kind: "int", Optional: true},
		{Name: "query", Kind: "string", Optional: true},
		{Name: "timeZone", Kind: "string", Optional: true},
	}
	if !reflect.DeepEqual(searchResult.Arguments, want) {
		t.Fatalf("searchResult arguments = %#v, want %#v", searchResult.Arguments, want)
	}
}

func TestNestedSchemaLivePageContracts(t *testing.T) {
	t.Parallel()
	lineup := topLevel(t, "livesourcepage")
	if got, want := argumentNames(lineup.Arguments), []string{"at", "cursor", "ifVersion", "libraryID", "limit"}; !slices.Equal(got, want) {
		t.Fatalf("liveSourcePage arguments = %v, want %v", got, want)
	}
	if got, want := childNames(lineup.Children), []string{"at", "items", "nextCursor", "notModified", "truncated", "version"}; !slices.Equal(got, want) {
		t.Fatalf("liveSourcePage fields = %v, want %v", got, want)
	}
	guide := topLevel(t, "liveschedulepage")
	if got, want := argumentNames(guide.Arguments), []string{"cursor", "from", "ifVersion", "libraryID", "limit", "liveSourceIDs", "to"}; !slices.Equal(got, want) {
		t.Fatalf("liveSchedulePage arguments = %v, want %v", got, want)
	}
	if got, want := childNames(guide.Children), []string{"from", "nextCursor", "notModified", "slots", "to", "truncated", "version"}; !slices.Equal(got, want) {
		t.Fatalf("liveSchedulePage fields = %v, want %v", got, want)
	}
}

// TestNestedSchemaLiveLibrariesIsProviderNeutral pins the liveLibraries
// projection to an argument-free list of ID and title only (CORE-4128): no
// plugin, provider, locator or setup field may join it.
func TestNestedSchemaLiveLibrariesIsProviderNeutral(t *testing.T) {
	t.Parallel()
	field := topLevel(t, "livelibraries")
	if len(field.Arguments) != 0 {
		t.Fatalf("liveLibraries arguments = %v, want none", argumentNames(field.Arguments))
	}
	if got, want := childNames(field.Children), []string{"id", "title"}; !slices.Equal(got, want) {
		t.Fatalf("liveLibraries fields = %v, want %v", got, want)
	}
}

// TestNestedSchemaSourceItemShape pins the sourceItems wire shape — the H17/H2
// client-drift case. The reflected SourceItem has id/kind/title/summary/
// artworkSlots/artwork plus restricted (FIDELITY-IOS-REVEAL-QA: the Library-level
// restricted flag the iOS per-poster tag consumes; emitted ONLY to a Revealed
// scope, ADR-0004 §4), locked (ACCESS-1, ADR-0113 §2.1: the per-item
// enforced-filter lock affordance, set on a visible-but-blocked item under a
// locked certification ceiling), and muted (ADR-0054 §2.7: the per-item
// Per-Profile Mute badge on deliberately-surfaced / Favorite-overridden items),
// engagement (CORE-1192: the acting Profile's playback state for the card).
// `libraryID` carries the item's owning Library (CORE-1496).
// `mediaClass` was added deliberately by CORE-1492 for class-aware
// card placeholders, `artwork.dominantColor` by CORE-0315 for a poster's
// tint, `year` by CORE-2269 so a card can state it, and `byline` by CORE-2362
// so an audio card can name its people, `subtitle`, `sequence`, `index` and
// `durationSeconds` by CORE-1226/CORE-2386 so sibling items in a folder can be
// told apart, ordered and timed, and `certification` and `audienceScore` by
// CORE-2398 so a card can state its rating, and `audienceScoreLabel` and
// `audienceScoreVotes` by CORE-2415 so it can name the score's source, and
// `container` by CORE-2524 so it can name and group by what holds it, and
// `playsAlone` by CORE-3147 so a client never queues past it, and
// `placeholderIcon` by CORE-3336 so an artless card draws its plugin's icon, and
// `selectPlays` by CORE-3307 so a client plays it on Select, and `stackCount`
// by CORE-0308 so a stacked photo card can count its members. Any further
// field must be added
// the same way, alongside the golden.
func TestNestedSchemaSourceItemShape(t *testing.T) {
	t.Parallel()
	si := topLevel(t, "sourceitems")
	if si.Kind != "object" {
		t.Fatalf("sourceItems kind = %q, want object", si.Kind)
	}
	want := []string{"artwork", "artworkSlots", "audienceScore", "audienceScoreLabel", "audienceScoreVotes", "browseTitleKey", "byline", "certification", "container", "durationSeconds", "engagement", "id", "index", "kind", "libraryID", "locked", "mediaClass", "muted", "placeholderIcon", "playsAlone", "restricted", "selectPlays", "sequence", "stackCount", "subtitle", "summary", "title", "year"}
	if got := childNames(si.Children); !slices.Equal(got, want) {
		t.Fatalf("sourceItems fields = %v, want %v", got, want)
	}
	for _, c := range si.Children {
		switch c.Name {
		case "artwork":
			if c.Kind != "object" || !slices.Equal(childNames(c.Children), []string{"dominantColor", "poster"}) {
				t.Errorf("sourceItems.artwork = %v (%s), want object{dominantColor, poster}", childNames(c.Children), c.Kind)
			}
		case "container":
			if c.Kind != "object" || !slices.Equal(childNames(c.Children), []string{"artwork", "id", "title"}) {
				t.Errorf("sourceItems.container = %v (%s), want object{artwork, id, title}", childNames(c.Children), c.Kind)
			}
		case "artworkSlots":
			if c.Kind != "map" || c.Elem == nil || c.Elem.Kind != "scalar" {
				t.Errorf("sourceItems.artworkSlots = %+v, want map with scalar value", c)
			}
		}
	}
}

func TestNestedSchemaSourceItemOptionalFields(t *testing.T) {
	t.Parallel()
	si := topLevel(t, "sourceitems")
	want := map[string]bool{
		"artwork":            true,
		"artworkSlots":       true,
		"audienceScore":      true,
		"audienceScoreLabel": true,
		"audienceScoreVotes": true,
		"browseTitleKey":     true,
		"certification":      true,
		"container":          true,
		"id":                 false,
		"kind":               false,
		"libraryID":          true,
		"locked":             true,
		"muted":              true,
		"placeholderIcon":    true,
		"playsAlone":         true,
		"selectPlays":        true,
		"restricted":         true,
		"summary":            true,
		"title":              false,
		"year":               true,
	}
	for _, field := range si.Children {
		optional, ok := want[field.Name]
		if !ok {
			continue
		}
		if field.Optional != optional {
			t.Errorf("sourceItems.%s optional = %v, want %v", field.Name, field.Optional, optional)
		}
		if field.Name == "artwork" && !field.Nullable {
			t.Errorf("sourceItems.artwork nullable = false, want true for pointer result field")
		}
		if field.Name == "artwork" {
			wantArtwork := map[string]bool{"dominantColor": true, "poster": false}
			for _, child := range field.Children {
				if child.Optional != wantArtwork[child.Name] {
					t.Errorf("sourceItems.artwork.%s optional = %v, want %v", child.Name, child.Optional, wantArtwork[child.Name])
				}
			}
		}
	}
}

// TestNestedSchemaFlattensEmbedded asserts embedded result structs are promoted
// inline the way encoding/json serializes them: RelatedEntityInfo embeds
// EntityInfo, so entitiesForMedia must expose EntityInfo's fields plus its own
// attributes and relation fields (CORE-3131) — not a nested "entityInfo" object.
func TestNestedSchemaFlattensEmbedded(t *testing.T) {
	t.Parallel()
	e := topLevel(t, "entitiesformedia")
	want := []string{"archetype", "attributes", "fields", "id", "kind", "kindDisplayName", "operatorLocked", "relation", "sortOrder", "title", "undeclared"}
	if got := childNames(e.Children); !slices.Equal(got, want) {
		t.Fatalf("entitiesForMedia fields = %v, want %v (embedded EntityInfo flattened)", got, want)
	}
}

// TestNestedSchemaScalarClassification pins the JSON-serialization-aware rules:
// time.Time is scalar, while named map types retain their dynamic value shape.
func TestNestedSchemaScalarClassification(t *testing.T) {
	t.Parallel()
	m := topLevel(t, "navigationmanifest")
	for _, c := range m.Children {
		if c.Name == "generatedAt" && c.Kind != "scalar" {
			t.Errorf("navigationManifest.generatedAt kind = %q, want scalar (time.Time)", c.Kind)
		}
	}
	p := topLevel(t, "plugins")
	for _, c := range p.Children {
		if c.Name == "mediaClassLabels" && (c.Kind != "map" || c.Elem == nil || c.Elem.Kind != "map" || c.Elem.Elem == nil || c.Elem.Elem.Kind != "scalar") {
			t.Errorf("plugins.mediaClassLabels = %+v, want nested maps with scalar leaf", c)
		}
	}
}

func nestedChild(t *testing.T, fields []NestedField, name string) NestedField {
	t.Helper()
	for _, field := range fields {
		if field.Name == name {
			return field
		}
	}
	t.Fatalf("nested fields missing %q", name)
	return NestedField{}
}

func nestedArgument(t *testing.T, arguments []NestedArgument, name string) NestedArgument {
	t.Helper()
	for _, argument := range arguments {
		if argument.Name == name {
			return argument
		}
	}
	t.Fatalf("nested arguments missing %q", name)
	return NestedArgument{}
}

func TestNestedSchemaHasCorrectedRecursiveMetadata(t *testing.T) {
	t.Parallel()
	schema := topLevel(t, "sourceitems")
	if artworkSlots := nestedChild(t, schema.Children, "artworkSlots"); artworkSlots.Kind != "map" || artworkSlots.Elem == nil || artworkSlots.Elem.Kind != "scalar" {
		t.Fatalf("artworkSlots = %+v, want map with scalar value", artworkSlots)
	}

	fieldFilters := nestedArgument(t, schema.Arguments, "fieldFilters")
	if fieldFilters.Kind != "map" || fieldFilters.Elem == nil || fieldFilters.Elem.Kind != "union" || len(fieldFilters.Elem.AnyOf) != 2 {
		t.Fatalf("candidate fieldFilters = %+v, want map of scalar-or-range union", fieldFilters)
	}
	filters := nestedArgument(t, schema.Arguments, "filters")
	if filters.Elem == nil || filters.Elem.Kind != "object" || len(filters.Elem.Fields) != 3 {
		t.Fatalf("candidate filters = %+v, want list of field/type/value objects", filters)
	}
	mode := nestedArgument(t, schema.Arguments, "mode")
	if !slices.Equal(mode.Enum, []string{"auto", "keyword", "recommend", "semantic"}) {
		t.Fatalf("candidate mode enum = %v", mode.Enum)
	}
	entityFilter := nestedArgument(t, schema.Arguments, "entityFilter")
	if entityFilter.Kind != "object" || !slices.Equal(argumentNames(entityFilter.Fields), []string{"kind", "name"}) {
		t.Fatalf("entityFilter = %+v, want object with kind/name fields", entityFilter)
	}
	if query := nestedArgument(t, schema.Arguments, "query"); query.Kind != "string" || !query.Optional {
		t.Fatalf("query = %+v, want optional string", query)
	}

	children := nestedChild(t, topLevel(t, "foldertree").Children, "children")
	if children.Elem == nil || children.Elem.Kind != "object" || !children.Elem.Recursive {
		t.Fatalf("candidate foldertree.children = %+v, want recursive object element", children)
	}
}

// CORE-3367: libraryItems publishes its open "field:<name>" sort beside the
// closed enum, and libraryEntities, which refuses that form, does not.
func TestLibraryItemsPublishesFieldSort(t *testing.T) {
	t.Parallel()
	sort := nestedArgument(t, topLevel(t, "libraryitems").Arguments, "sort")
	if !slices.Equal(sort.Prefixes, []string{"field:"}) || !slices.Contains(sort.Enum, "title") {
		t.Fatalf("libraryItems sort = %+v, want title in enum and field: prefix", sort)
	}
	if entities := nestedArgument(t, topLevel(t, "libraryentities").Arguments, "sort"); len(entities.Prefixes) != 0 {
		t.Fatalf("libraryEntities sort prefixes = %v, want none", entities.Prefixes)
	}
	for _, line := range catalogArguments("libraryitems") {
		if strings.HasPrefix(line, "sort: ") {
			if !strings.Contains(line, "|field:<name>)") {
				t.Fatalf("catalog sort = %q, want field:<name>", line)
			}
			return
		}
	}
	t.Fatal("catalog libraryItems has no sort argument")
}

// TestNestedSchemaPublishesTheHistoryGuardArguments pins CORE-3619: the offline
// history guard is wire contract, so reportPlayback and deleteMyEngagement
// publish their arguments, guard fields included, in the nested schema.
func TestNestedSchemaPublishesTheHistoryGuardArguments(t *testing.T) {
	t.Parallel()
	want := map[string][]string{
		"reportplayback":     {"eventID", "eventTimeMS", "expectedHistoryToken", "mediaID", "positionSeconds"},
		"deletemyengagement": {"expectedHistoryToken", "pin", "scope"},
	}
	for field, names := range want {
		got := map[string]bool{}
		for _, arg := range topLevel(t, field).Arguments {
			got[arg.Name] = arg.Optional
			if arg.Name == "expectedHistoryToken" && !arg.Optional {
				t.Errorf("%s publishes expectedHistoryToken as required", field)
			}
		}
		for _, name := range names {
			if _, ok := got[name]; !ok {
				t.Errorf("NestedSchema() %s omits argument %q", field, name)
			}
		}
	}
}

// TestNestedSchemaOfflinePackMutationArguments asserts every offline pack
// mutation publishes, in the wire snapshot, each argument its
// fieldArgumentRegistry entry declares, so a consumer never needs an
// unrecorded-argument workaround for one (CORE-4478).
func TestNestedSchemaOfflinePackMutationArguments(t *testing.T) {
	t.Parallel()
	for _, field := range []string{
		"createofflinepack", "issueofflinepackdownloadgrant", "retryofflinepack",
		"revokeofflinepack", "syncofflinepackprogress",
	} {
		declared := fieldArgumentRegistry[field]
		if len(declared) == 0 {
			t.Fatalf("fieldArgumentRegistry[%q] declares no arguments", field)
		}
		if got := topLevel(t, field).Arguments; !reflect.DeepEqual(got, declared) {
			t.Errorf("%s wire arguments = %v, want declared %v", field, argumentNames(got), argumentNames(declared))
		}
	}
}

// TestNestedSchemaPluginsListsEveryMarshaledKey proves the plugins shape
// covers what PluginInfo.MarshalJSON writes, including the libraryDefaults
// object it emits only for a restricted default.
func TestNestedSchemaPluginsListsEveryMarshaledKey(t *testing.T) {
	t.Parallel()
	info := PluginInfo{ID: "p", Presentation: &PluginPresentationInfo{}}
	info.libraryDefaults.Restricted = true
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, field := range NestedSchema() {
		if field.Field == "plugins" {
			for _, child := range field.Children {
				declared[child.Name] = true
			}
		}
	}
	if _, ok := wire["libraryDefaults"]; !ok {
		t.Fatalf("restricted plugin JSON %s lacks libraryDefaults", raw)
	}
	for key := range wire {
		if !declared[key] {
			t.Errorf("plugins shape omits marshaled key %q", key)
		}
	}
}

// TestNestedSchemaSearchResultItemsNoDuplicateFields asserts embedded struct
// shadowing follows encoding/json so SearchResultItem does not emit duplicate
// mediaClass or year entries from its embedded SourceItem.
func TestNestedSchemaSearchResultItemsNoDuplicateFields(t *testing.T) {
	t.Parallel()
	sr := topLevel(t, "searchresult")
	items := nestedChild(t, sr.Children, "items")
	seen := map[string]int{}
	for _, child := range items.Children {
		seen[child.Name]++
		if seen[child.Name] > 1 {
			t.Errorf("searchresult.items lists duplicate field %q", child.Name)
		}
	}
	if items.Elem == nil {
		t.Fatal("searchresult.items missing elem")
	}
	elemSeen := map[string]int{}
	for _, child := range items.Elem.Children {
		elemSeen[child.Name]++
		if elemSeen[child.Name] > 1 {
			t.Errorf("searchresult.items.elem lists duplicate field %q", child.Name)
		}
	}
}

// TestNestedSchemaHomeConfigRecursiveInputMetadata verifies saveHomeConfig,
// saveDefaultHomeTemplate, and previewHomeShelf publish recursive SmartRuleGroup
// input metadata in NestedSchema().
func TestNestedSchemaHomeConfigRecursiveInputMetadata(t *testing.T) {
	t.Parallel()
	assertRecursiveRules := func(field string, source NestedArgument) {
		t.Helper()
		rules := nestedArgument(t, source.Fields, "rules")
		if rules.Kind != "object" || !rules.Optional {
			t.Fatalf("%s rules = %+v, want optional object", field, rules)
		}
		conds := nestedArgument(t, rules.Fields, "conditions")
		if conds.Kind != "list" || conds.Elem == nil || conds.Elem.Kind != "object" {
			t.Fatalf("%s rules.conditions = %+v, want list of objects", field, conds)
		}
		group := nestedArgument(t, conds.Elem.Fields, "group")
		if group.Kind != "object" || !group.Optional || !group.Recursive || group.RecursiveUp != 1 {
			t.Fatalf("%s rules.conditions[].group = %+v, want optional recursive object (RecursiveUp=1)", field, group)
		}
	}

	for _, field := range []string{"savehomeconfig", "savedefaulthometemplate"} {
		cfg := nestedArgument(t, topLevel(t, field).Arguments, "config")
		hero := nestedArgument(t, cfg.Fields, "hero")
		assertRecursiveRules(field+".hero", nestedArgument(t, hero.Fields, "source"))
		shelves := nestedArgument(t, cfg.Fields, "shelves")
		if shelves.Elem == nil {
			t.Fatalf("%s shelves missing elem", field)
		}
		assertRecursiveRules(field+".shelves", nestedArgument(t, shelves.Elem.Fields, "source"))
	}

	shelf := nestedArgument(t, topLevel(t, "previewhomeshelf").Arguments, "shelf")
	assertRecursiveRules("previewhomeshelf.shelf", nestedArgument(t, shelf.Fields, "source"))
}

func TestFieldArgumentRegistryNodeInvariants(t *testing.T) {
	t.Parallel()
	var check func(field string, args []NestedArgument, ancestors []NestedArgument, checkOrder bool)
	check = func(field string, args []NestedArgument, ancestors []NestedArgument, checkOrder bool) {
		if checkOrder && !slices.IsSortedFunc(args, func(a, b NestedArgument) int { return strings.Compare(a.Name, b.Name) }) {
			t.Errorf("%s nested argument nodes not sorted: %v", field, argumentNames(args))
		}
		for _, arg := range args {
			if !validArgumentKind(arg.Kind) {
				t.Errorf("%s argument %q has invalid kind %q", field, arg.Name, arg.Kind)
			}
			if !slices.IsSorted(arg.Enum) {
				t.Errorf("%s argument %q enum not sorted: %v", field, arg.Name, arg.Enum)
			}
			if !slices.IsSorted(arg.Prefixes) {
				t.Errorf("%s argument %q prefixes not sorted: %v", field, arg.Name, arg.Prefixes)
			}
			if arg.Recursive && (arg.RecursiveUp < 0 || arg.RecursiveUp >= len(ancestors)) {
				t.Errorf("%s argument %q has invalid recursive target", field, arg.Name)
			}
			next := ancestors
			if arg.Kind == "object" && len(arg.Fields) > 0 {
				next = append(slices.Clone(ancestors), arg)
			}
			if arg.Elem != nil {
				check(field, []NestedArgument{*arg.Elem}, next, true)
			}
			check(field, arg.AnyOf, next, true)
			check(field, arg.Fields, next, true)
		}
	}
	for field, args := range fieldArgumentRegistry {
		check(field, args, nil, false)
	}
}
