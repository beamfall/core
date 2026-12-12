//go:build !beamfall_appstore

package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	photos "github.com/beamfall/plugin-photos"
	sdk "github.com/beamfall/plugin-sdk"
)

const photosSidecarFixture = `<?xpacket begin="" id="W5M0MpCehiHzreSzNTczkc9d"?>
<x:xmpmeta xmlns:x="adobe:ns:meta/">
 <rdf:RDF xmlns:rdf="http://www.w3.org/1999/02/22-rdf-syntax-ns#">
  <rdf:Description rdf:about="" xmlns:xmp="http://ns.adobe.com/xap/1.0/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmp:Rating="5">
   <dc:description><rdf:Alt><rdf:li xml:lang="x-default">Fireworks over the lake</rdf:li></rdf:Alt></dc:description>
   <dc:subject><rdf:Bag><rdf:li>fireworks</rdf:li><rdf:li>lake</rdf:li><rdf:li>summer</rdf:li></rdf:Bag></dc:subject>
  </rdf:Description>
 </rdf:RDF>
</x:xmpmeta>
<?xpacket end="w"?>`

func photosSidecarMapper(t *testing.T) app.HydrationSidecarMapper {
	t.Helper()
	mapper, ok := firstPartyHooks().HydrationMappers[photos.PluginID].(app.HydrationSidecarMapper)
	if !ok || mapper.SidecarSignatureField() != photos.SidecarSignatureField {
		t.Fatalf("Photos hydration mapper sidecar support = %v", ok)
	}
	return mapper
}

// CORE-0307 AC3: Core wires the Photos plugin's .xmp sidecar hydration. The
// mapper's plan is empty and never marks a Media complete, a photo with no
// sidecar parses to nothing, and a sidecar parses to the text fields the
// bundle declares, signed with the signature the mapper reports for it.
func TestPhotosHydrationCarriesXMPSidecar(t *testing.T) {
	mapper := photosSidecarMapper(t)
	hydration := firstPartyHooks().HydrationMappers[photos.PluginID]
	if marker := hydration.MarkerField(); marker == "" {
		t.Fatal("Photos hydration marker is empty; a backfill scan would fail on it")
	}
	path := filepath.Join(t.TempDir(), "IMG_0001.jpg")
	writeSidecarFixture(t, path, "")
	if plan := hydration.MapHydration(nil, path); !plan.Empty() || plan.MarkComplete {
		t.Fatalf("Photos plan = %+v, want empty and never complete", plan)
	}
	if signature, err := mapper.SidecarSignature(path); err != nil || signature != "" || mapper.MapSidecar(path) != nil {
		t.Fatalf("photo without a sidecar: signature %q, %v; want none", signature, err)
	}

	writeSidecarFixture(t, filepath.Join(filepath.Dir(path), "IMG_0001.xmp"), photosSidecarFixture)
	signature, err := mapper.SidecarSignature(path)
	if err != nil || signature == "" {
		t.Fatalf("sidecar signature %q, %v with a sidecar present", signature, err)
	}
	local := mapper.MapSidecar(path)
	if local == nil || local.Unreadable || local.Signature != signature {
		t.Fatalf("photo sidecar = %+v, want signed %q", local, signature)
	}
	declared := photos.Bundle().MediaFieldTypes()
	got := map[string]string{}
	for _, field := range local.MediaFields {
		if declared[field.Name] != string(field.Type) {
			t.Fatalf("local field %s type %q, declared %q", field.Name, field.Type, declared[field.Name])
		}
		got[field.Name] = field.Text
	}
	want := map[string]string{"caption": "Fireworks over the lake", "keywords": "fireworks, lake, summer", "rating": "5"}
	for name, text := range want {
		if got[name] != text {
			t.Fatalf("local fields = %v, want %s=%q", got, name, text)
		}
	}
	if _, declaredSignature := declared[photos.SidecarSignatureField]; !declaredSignature {
		t.Fatalf("bundle does not declare the %s field", photos.SidecarSignatureField)
	}
}

// CORE-0307 AC3: the mapper's parse of a real .xmp sidecar goes through the
// store exactly as Core applies it. The values land at the locked local tier
// with the plugin's signature recorded, an unchanged sidecar reports the same
// signature (so the scan skips it), a changed one reports a new signature, and
// a manual edit keeps its value.
func TestPhotosSidecarParseAppliesAtLocalTier(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	mapper := photosSidecarMapper(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "IMG_0001.jpg")
	sidecar := filepath.Join(dir, "IMG_0001.xmp")
	writeSidecarFixture(t, path, "")
	writeSidecarFixture(t, sidecar, photosSidecarFixture)
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: "IMG_0001",
		Container: "jpeg", Codec: "mjpeg", ContentFingerprint: "fp-photo-sidecar-wiring",
	})
	if err != nil {
		t.Fatal(err)
	}
	apply := func() string {
		t.Helper()
		local := mapper.MapSidecar(path)
		if local == nil || local.Unreadable {
			t.Fatalf("sidecar parse = %+v", local)
		}
		if err := st.ApplyLocalMetadata(ctx, media.ID, store.LocalMetadata{
			Fields: local.MediaFields, SignatureField: mapper.SidecarSignatureField(), Signature: local.Signature,
		}); err != nil {
			t.Fatal(err)
		}
		return local.Signature
	}
	field := func(name string) string {
		t.Helper()
		fields, err := st.MediaFields(ctx, media.ID, store.LibraryFilter{Revealed: true, AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fields {
			if f.Name == name {
				return f.Text
			}
		}
		return ""
	}

	first := apply()
	if field("caption") != "Fireworks over the lake" || field("keywords") != "fireworks, lake, summer" || field("rating") != "5" {
		t.Fatalf("caption %q keywords %q rating %q", field("caption"), field("keywords"), field("rating"))
	}
	if field(photos.SidecarSignatureField) != first {
		t.Fatalf("recorded signature %q, want %q", field(photos.SidecarSignatureField), first)
	}
	locks, err := st.MediaFieldLocks(ctx, media.ID, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	locked := map[string]bool{}
	for _, lock := range locks {
		locked[lock.Field] = lock.Locked && lock.Local
	}
	if !locked["caption"] || !locked["keywords"] || !locked["rating"] {
		t.Fatalf("locks = %+v, want caption, keywords and rating locked at the local tier", locks)
	}

	// An unchanged sidecar reports the signature Core recorded: no re-read.
	if again, err := mapper.SidecarSignature(path); err != nil || again != first {
		t.Fatalf("unchanged sidecar signature %q, %v; want %q", again, err, first)
	}
	// An operator identification does not overwrite the sidecar's values.
	if err := st.UpsertMediaFieldsWithSource(ctx, media.ID, []store.MediaField{{Name: "caption", Type: store.EntityFieldText, Text: "Identified caption"}}, store.MutationSourceOperator); err != nil {
		t.Fatal(err)
	}
	if field("caption") != "Fireworks over the lake" {
		t.Fatalf("operator write replaced the sidecar caption: %q", field("caption"))
	}
	// An edited sidecar reports a new signature, so the scan reads it again.
	writeSidecarFixture(t, sidecar, photosSidecarFixture+"\n<!-- edited -->")
	if changed, err := mapper.SidecarSignature(path); err != nil || changed == first {
		t.Fatalf("edited sidecar signature %q, %v; want a new one", changed, err)
	}
	// A removed sidecar parses to nothing, which Core reads as a release.
	if err := os.Remove(sidecar); err != nil {
		t.Fatal(err)
	}
	if signature, err := mapper.SidecarSignature(path); err != nil || signature != "" || mapper.MapSidecar(path) != nil {
		t.Fatalf("removed sidecar: signature %q, %v", signature, err)
	}
}

// CORE-0307 (v0.1.19): the Photos library type is declared by the bundle and
// served through the generic library-type path, so Core needs no photos
// special case.
func TestPhotosBundleDeclaresFolderLibraryType(t *testing.T) {
	types := sdk.EffectiveLibraryTypes(photos.Bundle())
	var found bool
	for _, libraryType := range types {
		if libraryType.ID != "photos" {
			continue
		}
		found = true
		if libraryType.Group != sdk.LibraryGroupLocal || libraryType.Setup.Kind != sdk.LibrarySetupFolder || libraryType.Setup.Folders.Min != 1 {
			t.Fatalf("photos library type = %+v, want a local folder type", libraryType)
		}
	}
	if !found {
		t.Fatalf("library types = %+v, want photos", types)
	}
}
