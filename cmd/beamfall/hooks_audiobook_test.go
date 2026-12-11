//go:build !beamfall_appstore

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/store"
	books "github.com/beamfall/plugin-audiobook"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestAudiobookHooksRegisterHydration(t *testing.T) {
	mapper := firstPartyHooks().HydrationMappers[books.PluginID]
	if mapper == nil {
		t.Fatal("audiobook hydration hook missing")
	}
	if mapper.MarkerField() != books.HydratedField {
		t.Fatalf("marker field = %q, want %q", mapper.MarkerField(), books.HydratedField)
	}
	if fields := mapper.(app.HydrationMediaFieldsMapper).HydratedMediaFields(); len(fields) != 0 {
		t.Fatalf("hydrated Media fields = %v, want none", fields)
	}
}

// A tagged book maps to author and narrator credits, a series with its string
// sequence and a genre, every kind, relation and attribute declared by the
// real bundle, and is marked complete so it hydrates once.
func TestAudiobookHydrationMapsCreditsSeriesAndGenre(t *testing.T) {
	tags := map[string]string{
		"album_artist": "Ursula K. Le Guin",
		"narrator":     "Rob Inglis",
		"series":       "Earthsea",
		"series-part":  "4.5",
		"genre":        "Fantasy",
	}
	plan := firstPartyHooks().HydrationMappers[books.PluginID].MapHydration(tags, "/books/Le Guin/Tales from Earthsea/01.m4b")
	if !plan.MarkComplete {
		t.Fatal("plan not marked complete")
	}
	declared := map[string]map[string]bool{}
	for _, kind := range books.Bundle().EntityKinds {
		for _, relation := range kind.Relations {
			attrs := map[string]bool{}
			for _, attr := range relation.Attributes {
				attrs[attr] = true
			}
			declared[kind.Name+" "+relation.Name] = attrs
		}
	}
	got := map[string]app.HydrationRelation{}
	for _, relation := range plan.Relations {
		attrs, ok := declared[relation.From.Kind+" "+relation.Name]
		if !ok {
			t.Fatalf("relation %q from %q is not declared", relation.Name, relation.From.Kind)
		}
		for attr := range relation.Attributes {
			if !attrs[attr] {
				t.Fatalf("attribute %q on %q is not declared", attr, relation.Name)
			}
		}
		if relation.ToEntity != nil {
			t.Fatalf("relation %q targets an Entity, want the Media", relation.Name)
		}
		got[relation.From.Title] = relation
	}
	if r := got["Ursula K. Le Guin"]; r.Attributes[books.AttributeRole] != books.RoleAuthor {
		t.Fatalf("author credit = %+v", r)
	}
	if r := got["Rob Inglis"]; r.Attributes[books.AttributeRole] != books.RoleNarrator {
		t.Fatalf("narrator credit = %+v", r)
	}
	if r := got["Earthsea"]; r.Name != books.RelationContainsBook || r.Attributes[books.AttributeSequence] != "4.5" {
		t.Fatalf("series = %+v", r)
	}
	if r := got["Fantasy"]; r.Name != books.RelationGenreOf {
		t.Fatalf("genre = %+v", r)
	}

	// An untagged file in a plain folder still completes, with nothing written.
	empty := firstPartyHooks().HydrationMappers[books.PluginID].MapHydration(nil, "/books/Untitled/01.mp3")
	if !empty.MarkComplete || len(empty.Relations) != 0 {
		t.Fatalf("untagged plan = %+v", empty)
	}
}

// CORE-3483: the released folder-name grammar reaches the scan parser. An
// untagged book's folder name gives its title, year and position, its ASIN
// and ISBN go to identification as search hints, never into the title, and
// its "{Narrator}" and ISBN fill the narrator and isbn Media fields.
func TestAudiobookScanParserReadsFolderNameGrammar(t *testing.T) {
	parser := firstPartyHooks().Parsers[books.PluginID]
	if parser == nil {
		t.Fatal("audiobook parser hook missing")
	}
	const path = "/books/Erikson, Thomas -- Surrounded by Idiots {Sam Devereaux} [B01N2ZZ0YN] (2019)/book.m4b"
	parsed, ok := parser.Parse(path, sdk.ParseProbe{HasAudio: true})
	if !ok || parsed.Title != "Surrounded by Idiots" || parsed.Year != 2019 || parsed.Hints["asin"] != "B01N2ZZ0YN" {
		t.Fatalf("Parse = (%+v, %v), want title, year and ASIN hint from the folder name", parsed, ok)
	}
	fields, ok := parser.(interface {
		ParseMediaFields(string, sdk.ParseProbe) []sdk.ParsedTextField
	})
	if !ok {
		t.Fatal("audiobook parser does not supply Media fields")
	}
	got := map[string]string{}
	for _, field := range fields.ParseMediaFields("/books/Atomic Habits {Jim Clear} [9780735211292]/01.m4b", sdk.ParseProbe{HasAudio: true}) {
		got[field.Name] = field.Text
	}
	if got["narrator"] != "Jim Clear" || got["isbn"] != "9780735211292" {
		t.Fatalf("folder Media fields = %v, want narrator and isbn from the folder name", got)
	}
}

// CORE-3021: the audiobook mapper keys hydration on the plugin's fingerprint
// field and rule, so a re-tagged book re-hydrates, and opts in to the additive
// replace so scraper credits survive it (audiobooks design §9, decision 7).
func TestAudiobookHooksRehydrateRetaggedBooks(t *testing.T) {
	mapper := firstPartyHooks().HydrationMappers[books.PluginID]
	rehydrator, ok := mapper.(app.HydrationRehydrator)
	if !ok {
		t.Fatal("audiobook mapper does not re-hydrate re-tagged books")
	}
	if rehydrator.FingerprintField() != books.HydratedFingerprintField {
		t.Fatalf("fingerprint field = %q, want %q", rehydrator.FingerprintField(), books.HydratedFingerprintField)
	}
	for _, tc := range []struct {
		recorded, current string
		want              app.HydrationWrite
	}{
		{"", "k1", app.HydrationWriteFresh},
		{"k1", "k1", app.HydrationWriteSkip},
		{"k1", "", app.HydrationWriteSkip},
		{"k1", "k2", app.HydrationWriteReplace},
	} {
		if got := rehydrator.DecideHydrationWrite(tc.recorded, tc.current); got != tc.want {
			t.Errorf("DecideHydrationWrite(%q, %q) = %v, want %v", tc.recorded, tc.current, got, tc.want)
		}
	}
	if _, ok := mapper.(app.HydrationAdditiveMapper); !ok {
		t.Fatal("audiobook replace is not additive: it would drop scraper credits")
	}
}

// CORE-3020: the audiobook mapper reads Audiobookshelf sidecars. metadata.json
// beats the OPF and desc.txt, its credits, series and genres are Media-target
// relations the sidecar owns, and a folder without sidecars has none.
func TestAudiobookHooksReadSidecars(t *testing.T) {
	sidecars, ok := firstPartyHooks().HydrationMappers[books.PluginID].(app.HydrationSidecarMapper)
	if !ok {
		t.Fatal("audiobook mapper does not read sidecars")
	}
	if sidecars.SidecarSignatureField() != books.SidecarSignatureField {
		t.Fatalf("sidecar field = %q, want %q", sidecars.SidecarSignatureField(), books.SidecarSignatureField)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "01.m4b")
	if signature, err := sidecars.SidecarSignature(path); err != nil || signature != "" || sidecars.MapSidecar(path) != nil {
		t.Fatalf("no sidecar: signature %q, %v; want none", signature, err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("metadata.json", `{"title":"Tales from Earthsea","authors":["Ursula K. Le Guin"],"narrators":["Rob Inglis"],
		"series":[{"name":"Earthsea","sequence":"4.5"}],"genres":["Fantasy"],"publishedYear":"2001","publisher":"Harcourt"}`)
	write("desc.txt", "Five stories.")
	signature, err := sidecars.SidecarSignature(path)
	if err != nil || signature == "" {
		t.Fatalf("signature = %q, %v", signature, err)
	}
	local := sidecars.MapSidecar(path)
	if local == nil || local.Unreadable || local.Signature != signature {
		t.Fatalf("MapSidecar = %+v, want a signed parse", local)
	}
	if local.Title != "Tales from Earthsea" || local.Year != 2001 || local.Summary != "Five stories." {
		t.Fatalf("local values = %+v", local)
	}
	fields := map[string]string{}
	for _, field := range local.MediaFields {
		if field.Type != store.EntityFieldText {
			t.Fatalf("field %q type = %q, want text", field.Name, field.Type)
		}
		fields[field.Name] = field.Text
	}
	if fields["narrator"] != "Rob Inglis" || fields["publisher"] != "Harcourt" {
		t.Fatalf("local Media fields = %v", fields)
	}
	relations := map[string]app.HydrationRelation{}
	for _, relation := range local.Relations {
		if relation.ToEntity != nil {
			t.Fatalf("relation %q targets an Entity, want the Media", relation.Name)
		}
		relations[relation.From.Kind+" "+relation.From.Title] = relation
	}
	if r := relations[books.KindPerson+" Ursula K. Le Guin"]; r.Name != books.RelationCreditedOn || r.Attributes[books.AttributeRole] != books.RoleAuthor {
		t.Fatalf("author credit = %+v", r)
	}
	if r := relations[books.KindSeries+" Earthsea"]; r.Name != books.RelationContainsBook || r.Attributes[books.AttributeSequence] != "4.5" {
		t.Fatalf("series = %+v", r)
	}
	if r := relations[books.KindGenre+" Fantasy"]; r.Name != books.RelationGenreOf {
		t.Fatalf("genre = %+v", r)
	}
	owned := map[store.WrittenRelation]bool{}
	for _, relation := range local.OwnedRelations {
		owned[relation] = true
	}
	for _, kind := range books.SidecarOwnedRelations() {
		if !owned[store.WrittenRelation{Kind: kind.FromKind, Name: kind.Name}] {
			t.Fatalf("owned relations %v miss %+v", local.OwnedRelations, kind)
		}
	}

	write("metadata.json", "{not json")
	if local := sidecars.MapSidecar(path); local == nil || !local.Unreadable {
		t.Fatalf("broken metadata.json = %+v, want unreadable", local)
	}
}
