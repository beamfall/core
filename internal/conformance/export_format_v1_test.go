package conformance

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/exportv1"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestExportFormatV1ContractSchemaParity(t *testing.T) {
	wantManifest, wantRecord, err := exportv1.EmbeddedSchemas()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join("..", "..", "contracts", "export", "v1")
	for _, pair := range []struct {
		name string
		rel  string
		want []byte
	}{
		{"contract manifest.schema.json", filepath.Join("schema", "manifest.schema.json"), wantManifest},
		{"contract record.schema.json", filepath.Join("schema", "record.schema.json"), wantRecord},
		{"fixture manifest.schema.json", filepath.Join("fixtures", "full-state", "schema", "manifest.schema.json"), wantManifest},
		{"fixture record.schema.json", filepath.Join("fixtures", "full-state", "schema", "record.schema.json"), wantRecord},
	} {
		got, err := os.ReadFile(filepath.Join(root, pair.rel)) // #nosec G304 -- test fixture table
		if err != nil {
			t.Fatalf("read %s: %v", pair.name, err)
		}
		if !bytes.Equal(got, pair.want) {
			t.Fatalf("%s differs from canonical exportv1 schema", pair.name)
		}
	}
}

func TestExportFormatV1FullStateFixture(t *testing.T) {
	fixtureDir := filepath.Join("..", "..", "contracts", "export", "v1", "fixtures", "full-state")
	pkg, err := exportv1.ValidatePackage(fixtureDir)
	if err != nil {
		t.Fatalf("ValidatePackage(full-state): %v", err)
	}
	if len(pkg.Manifest.DataFiles) != 15 {
		t.Fatalf("dataFiles = %d, want 15", len(pkg.Manifest.DataFiles))
	}
	if len(pkg.Records) != 15 {
		t.Fatalf("records = %d, want 15", len(pkg.Records))
	}
	if len(pkg.Manifest.MediaObjects) != 1 {
		t.Fatalf("mediaObjects = %d, want 1", len(pkg.Manifest.MediaObjects))
	}
}

func TestExportFormatV1CatalogExportRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	now := time.Date(2026, 7, 11, 15, 0, 0, 0, time.UTC)
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}

	mainMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               "/media/library-local/alpha-feature.mp4",
		Title:              "Alpha Feature",
		Container:          "mp4",
		Codec:              "h264",
		ContentFingerprint: "fp-alpha-feature-1",
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(main): %v", err)
	}
	extraMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               "/media/library-local/alpha-bonus.mp4",
		Title:              "Alpha Bonus Clip",
		Container:          "mp4",
		Codec:              "h264",
		ContentFingerprint: "fp-alpha-bonus-2",
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(extra): %v", err)
	}
	if err := st.LinkMediaRelation(ctx, extraMedia.ID, store.MediaRelationExtraOf, mainMedia.ID); err != nil {
		t.Fatalf("LinkMediaRelation: %v", err)
	}
	if err := st.UpsertMediaFields(ctx, mainMedia.ID, []store.MediaField{
		{Name: "secret", Type: store.EntityFieldText, Text: "portable-user-value"},
		{Name: "score", Type: store.EntityFieldNumber, Number: 9.25},
		{Name: "reviewed", Type: store.EntityFieldFlag, Flag: true},
		{Name: "addedDate", Type: store.EntityFieldDate, Date: now},
	}); err != nil {
		t.Fatalf("UpsertMediaFields: %v", err)
	}
	endSec := 18.5
	if _, err := st.CreateMarker(ctx, store.Marker{
		MediaID:      mainMedia.ID,
		Title:        "Opening",
		StartSeconds: 0,
		EndSeconds:   &endSec,
		SegmentKind:  "intro",
		Tags:         []string{"opening"},
	}, filter, now); err != nil {
		t.Fatalf("CreateMarker: %v", err)
	}
	if err := st.UpsertArtworkCandidate(ctx, mainMedia.ID, "poster", "https://artwork.example/alpha.jpg", "plugin.test", "scraper.test"); err != nil {
		t.Fatalf("UpsertArtworkCandidate: %v", err)
	}
	if err := st.MarkArtworkCandidateApplied(ctx, store.ArtworkCandidateID(mainMedia.ID, "poster", "https://artwork.example/alpha.jpg")); err != nil {
		t.Fatalf("MarkArtworkCandidateApplied: %v", err)
	}
	if err := st.UpsertEntity(ctx, store.Entity{
		ID:        "entity-contributor-1",
		LibraryID: "library-local",
		Kind:      "contributor",
		Title:     "Contributor One",
		Fields: []store.EntityField{
			{Name: "role", Type: store.EntityFieldText, Text: "creator"},
		},
	}); err != nil {
		t.Fatalf("UpsertEntity: %v", err)
	}
	if err := st.UpsertEntityRelation(ctx, store.EntityRelation{
		FromEntityID: "entity-contributor-1",
		Name:         "contributed-to",
		ToMediaID:    mainMedia.ID,
		Attributes:   map[string]string{"credit": "lead"},
	}); err != nil {
		t.Fatalf("UpsertEntityRelation: %v", err)
	}
	if _, err := st.CreateSmartCollection(ctx, store.SmartCollection{
		LibraryID:  "library-local",
		Name:       "Alpha Collection",
		SourceExpr: "{}",
		SortExpr:   "{}",
	}, now); err != nil {
		t.Fatalf("CreateSmartCollection: %v", err)
	}

	catalogExport, err := st.ExportCatalog(ctx, filter)
	if err != nil {
		t.Fatalf("ExportCatalog: %v", err)
	}
	profiles, err := st.Profiles(ctx)
	if err != nil {
		t.Fatalf("Profiles: %v", err)
	}

	pkg := catalogExportToPackage(t, catalogExport, profiles, now)
	dirA := filepath.Join(t.TempDir(), "export-a")
	dirB := filepath.Join(t.TempDir(), "export-b")
	manifestA, err := exportv1.WritePackage(dirA, pkg)
	if err != nil {
		t.Fatalf("WritePackage(dirA): %v", err)
	}
	if _, err := exportv1.WritePackage(dirB, pkg); err != nil {
		t.Fatalf("WritePackage(dirB): %v", err)
	}

	rawA, err := os.ReadFile(filepath.Join(dirA, "manifest.json")) // #nosec G304 -- test TempDir
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := os.ReadFile(filepath.Join(dirB, "manifest.json")) // #nosec G304 -- test TempDir
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rawA, rawB) {
		t.Fatalf("catalog export manifest.json is not deterministic across repeated WritePackage calls")
	}

	validated, err := exportv1.ValidatePackage(dirA)
	if err != nil {
		t.Fatalf("ValidatePackage(catalog export): %v", err)
	}
	if len(validated.RecordsByClass[exportv1.ClassLibrary]) != len(catalogExport.Libraries) {
		t.Fatalf("exported libraries = %d, want %d", len(validated.RecordsByClass[exportv1.ClassLibrary]), len(catalogExport.Libraries))
	}
	if len(validated.RecordsByClass[exportv1.ClassMedia]) != len(catalogExport.Media) {
		t.Fatalf("exported media = %d, want %d", len(validated.RecordsByClass[exportv1.ClassMedia]), len(catalogExport.Media))
	}
	if len(manifestA.MediaObjects) != len(catalogExport.Media) {
		t.Fatalf("mediaObjects = %d, want %d", len(manifestA.MediaObjects), len(catalogExport.Media))
	}
	if len(validated.RecordsByClass[exportv1.ClassEntity]) != len(catalogExport.Entities) {
		t.Fatalf("exported entities = %d, want %d", len(validated.RecordsByClass[exportv1.ClassEntity]), len(catalogExport.Entities))
	}
	if len(validated.RecordsByClass[exportv1.ClassCollection]) != len(catalogExport.Collections) {
		t.Fatalf("exported collections = %d, want %d", len(validated.RecordsByClass[exportv1.ClassCollection]), len(catalogExport.Collections))
	}
}

func catalogExportToPackage(t *testing.T, ce store.CatalogExport, profiles []store.Profile, ts time.Time) exportv1.Package {
	t.Helper()

	var records []exportv1.Record
	var blobs []exportv1.MediaBlob

	exportedLibs := make(map[string]struct{}, len(ce.Libraries))
	for _, lib := range ce.Libraries {
		exportedLibs[string(lib.ID)] = struct{}{}
		rec, err := exportv1.NewRecord(exportv1.ClassLibrary, string(lib.ID), ts, exportv1.LibraryPayload{
			Title:      lib.Title,
			PluginID:   lib.PluginID,
			Restricted: lib.IsRestricted,
			Configuration: map[string]any{
				"previewClips": lib.PreviewClips,
				"aiIndexing":   lib.AIIndexing,
				"showOnHome":   lib.ShowOnHome,
				"watchHistory": lib.WatchHistory,
				"custodial":    lib.Custodial,
				"familyScope":  lib.FamilyScope,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, rec)
	}

	for _, p := range profiles {
		libIDs := make([]string, 0, len(p.Library))
		seenLib := make(map[string]struct{}, len(p.Library))
		for _, lid := range p.Library {
			s := string(lid)
			if _, ok := exportedLibs[s]; !ok {
				continue
			}
			if _, dup := seenLib[s]; dup {
				continue
			}
			seenLib[s] = struct{}{}
			libIDs = append(libIDs, s)
		}
		kind := string(p.Kind)
		if kind == "" {
			kind = "member"
		}
		rec, err := exportv1.NewRecord(exportv1.ClassProfile, string(p.ID), ts, exportv1.ProfilePayload{
			Name:       p.Name,
			Kind:       kind,
			LibraryIDs: libIDs,
		})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, rec)
	}

	exportedMedia := make(map[string]struct{}, len(ce.Media))
	for _, em := range ce.Media {
		exportedMedia[string(em.Media.ID)] = struct{}{}
	}
	exportedEntities := make(map[string]struct{}, len(ce.Entities))
	for _, ent := range ce.Entities {
		exportedEntities[string(ent.ID)] = struct{}{}
	}

	mediaRelsByFrom := make(map[string][]map[string]any)
	for _, mr := range ce.MediaRelations {
		if _, ok := exportedMedia[string(mr.ToMediaID)]; !ok {
			continue
		}
		rel := map[string]any{
			"relation": mr.Relation,
			"target": map[string]any{
				"class": exportv1.ClassMedia,
				"id":    string(mr.ToMediaID),
			},
		}
		if len(mr.Attributes) > 0 {
			rel["attributes"] = mr.Attributes
		}
		mediaRelsByFrom[string(mr.FromMediaID)] = append(mediaRelsByFrom[string(mr.FromMediaID)], rel)
	}

	entityRelsByFrom := make(map[string][]map[string]any)
	for _, er := range ce.EntityRelations {
		var target map[string]any
		if er.ToEntityID != "" {
			if _, ok := exportedEntities[string(er.ToEntityID)]; ok {
				target = map[string]any{"class": exportv1.ClassEntity, "id": string(er.ToEntityID)}
			}
		} else if er.ToMediaID != "" {
			if _, ok := exportedMedia[string(er.ToMediaID)]; ok {
				target = map[string]any{"class": exportv1.ClassMedia, "id": string(er.ToMediaID)}
			}
		}
		if target == nil {
			continue
		}
		rel := map[string]any{
			"relation": er.Relation,
			"target":   target,
		}
		if len(er.Attributes) > 0 {
			rel["attributes"] = er.Attributes
		}
		entityRelsByFrom[string(er.FromEntityID)] = append(entityRelsByFrom[string(er.FromEntityID)], rel)
	}

	for _, em := range ce.Media {
		fields := map[string]any{
			"year":            em.Media.Year,
			"durationSeconds": em.Media.DurationSeconds,
			"container":       em.Media.Container,
			"codec":           em.Media.Codec,
		}
		for _, f := range em.Fields {
			fields[f.Name] = mediaFieldValue(f)
		}
		if len(em.ArtworkPin) > 0 {
			fields["artworkPins"] = em.ArtworkPin
		}
		if em.OperatorOrdinal != nil {
			fields["operatorOrdinal"] = map[string]any{
				"sequence": em.OperatorOrdinal.Sequence,
				"index":    em.OperatorOrdinal.Index,
			}
		}
		relPath := fmt.Sprintf("media/%s/%s.bin", em.Media.LibraryID, em.Media.ID)
		rels := mediaRelsByFrom[string(em.Media.ID)]
		if rels == nil {
			rels = []map[string]any{}
		}
		rec, err := exportv1.NewRecord(exportv1.ClassMedia, string(em.Media.ID), ts, exportv1.MediaPayload{
			LibraryID: string(em.Media.LibraryID),
			Title:     em.Media.Title,
			Fields:    fields,
			Relations: rels,
			Objects:   []exportv1.MediaObjectRef{{Path: relPath}},
		})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, rec)
		blobs = append(blobs, exportv1.MediaBlob{
			MediaID:    string(em.Media.ID),
			Path:       relPath,
			Protection: exportv1.ProtectionPlaintext,
			Content:    []byte(fmt.Sprintf("placeholder-bytes:%s", em.Media.ID)),
		})

		for _, mk := range em.Markers {
			var segKind *string
			if mk.SegmentKind != "" && mk.SegmentKind != store.SegmentKindAd {
				sk := mk.SegmentKind
				segKind = &sk
			}
			mRec, err := exportv1.NewRecord(exportv1.ClassMarker, string(mk.ID), ts, exportv1.MarkerPayload{
				MediaID:      string(mk.MediaID),
				Title:        mk.Title,
				StartSeconds: mk.StartSeconds,
				EndSeconds:   mk.EndSeconds,
				SegmentKind:  segKind,
			})
			if err != nil {
				t.Fatal(err)
			}
			records = append(records, mRec)
		}
	}

	for _, ent := range ce.Entities {
		fields := make(map[string]any, len(ent.Fields))
		for _, f := range ent.Fields {
			fields[f.Name] = entityFieldValue(f)
		}
		rels := entityRelsByFrom[string(ent.ID)]
		if rels == nil {
			rels = []map[string]any{}
		}
		rec, err := exportv1.NewRecord(exportv1.ClassEntity, string(ent.ID), ts, exportv1.EntityPayload{
			LibraryID: string(ent.LibraryID),
			Kind:      ent.Kind,
			Title:     ent.Title,
			Fields:    fields,
			Relations: rels,
		})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, rec)
	}

	for idx, col := range ce.Collections {
		rec, err := exportv1.NewRecord(exportv1.ClassCollection, string(col.ID), ts, exportv1.CollectionPayload{
			LibraryID:          string(col.LibraryID),
			Name:               col.Name,
			ParentCollectionID: nil,
			SortOrder:          int64(idx),
		})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, rec)
	}

	return exportv1.Package{
		ExportID:                            "conformance-catalog-export-v1",
		CreatedAt:                           ts.Format(time.RFC3339),
		Generator:                           exportv1.Generator{Name: "beamfall-conformance", Version: "1.0.0"},
		HouseholdDataDisclosureAcknowledged: true,
		Records:                             records,
		MediaBlobs:                          blobs,
	}
}

func mediaFieldValue(f store.MediaField) any {
	switch f.Type {
	case store.EntityFieldNumber:
		return f.Number
	case store.EntityFieldFlag:
		return f.Flag
	case store.EntityFieldDate:
		return f.Date.UTC().Format(time.RFC3339Nano)
	default:
		return f.Text
	}
}

func entityFieldValue(f store.EntityField) any {
	switch f.Type {
	case store.EntityFieldNumber:
		return f.Number
	case store.EntityFieldFlag:
		return f.Flag
	case store.EntityFieldDate:
		return f.Date.UTC().Format(time.RFC3339Nano)
	default:
		return f.Text
	}
}
