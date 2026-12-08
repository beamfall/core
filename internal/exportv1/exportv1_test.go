package exportv1_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/exportv1"
)

func TestEmbeddedSchemasMatchContracts(t *testing.T) {
	gotManifest, gotRecord, err := exportv1.EmbeddedSchemas()
	if err != nil {
		t.Fatal(err)
	}
	wantManifest, err := os.ReadFile(filepath.Join("..", "..", "contracts", "export", "v1", "schema", "manifest.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantRecord, err := os.ReadFile(filepath.Join("..", "..", "contracts", "export", "v1", "schema", "record.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotManifest, wantManifest) {
		t.Fatalf("embedded manifest schema differs from contracts/export/v1/schema/manifest.schema.json")
	}
	if !bytes.Equal(gotRecord, wantRecord) {
		t.Fatalf("embedded record schema differs from contracts/export/v1/schema/record.schema.json")
	}
}

func TestValidateFullStateFixture(t *testing.T) {
	fixtureDir := filepath.Join("..", "..", "contracts", "export", "v1", "fixtures", "full-state")
	pkg, err := exportv1.ValidatePackage(fixtureDir)
	if err != nil {
		t.Fatalf("ValidatePackage(full-state fixture) failed: %v", err)
	}
	if len(pkg.Manifest.DataFiles) != 15 {
		t.Fatalf("expected 15 dataFiles, got %d", len(pkg.Manifest.DataFiles))
	}
	if len(pkg.Records) != 15 {
		t.Fatalf("expected 15 records, got %d", len(pkg.Records))
	}
	if len(pkg.Manifest.MediaObjects) != 1 {
		t.Fatalf("expected 1 mediaObject, got %d", len(pkg.Manifest.MediaObjects))
	}
}

func TestWritePackageDeterministicAndRoundTrip(t *testing.T) {
	ts := time.Date(2026, 7, 11, 12, 30, 0, 0, time.UTC)
	pluginID := "org.example.generic"
	profileID := "profile-1"
	var nilID *string
	endSec := 12.5
	segKind := "intro"
	rating := 4.5

	records := []exportv1.Record{
		// Deliberately out of canonical class and record ID order to verify WritePackage canonicalizes.
		mustRec(t, exportv1.ClassObjectHistory, "hist-2", ts, exportv1.ObjectHistoryPayload{
			Target:         exportv1.Reference{Class: exportv1.ClassMedia, ID: "media-2"},
			ActorProfileID: &profileID,
			Kind:           "field-edited",
			OccurredAt:     ts.Format(time.RFC3339Nano),
			Before:         map[string]any{"title": "Old"},
			After:          map[string]any{"title": "New"},
		}),
		mustRec(t, exportv1.ClassLibrary, "lib-2", ts, exportv1.LibraryPayload{
			Title:         "Second Library",
			PluginID:      nil,
			Restricted:    true,
			Configuration: map[string]any{"secret": "portable-field-ok"},
		}),
		mustRec(t, exportv1.ClassLibrary, "lib-1", ts, exportv1.LibraryPayload{
			Title:         "Primary Library",
			PluginID:      &pluginID,
			Restricted:    false,
			Configuration: map[string]any{"scanMode": "scheduled"},
		}),
		mustRec(t, exportv1.ClassProfile, profileID, ts, exportv1.ProfilePayload{
			Name:       "Household Member",
			Kind:       "member",
			LibraryIDs: []string{"lib-1", "lib-2"},
		}),
		mustRec(t, exportv1.ClassProfilePolicy, "policy-1", ts, exportv1.ProfilePolicyPayload{
			ProfileID:     profileID,
			Configuration: map[string]any{"autoplay": false},
		}),
		mustRec(t, exportv1.ClassMedia, "media-2", ts, exportv1.MediaPayload{
			LibraryID: "lib-1",
			Title:     "Media Two",
			Fields:    map[string]any{"secret": "user-tag-ok", "year": 2025}, // #nosec G101 -- test fixture tag key
			Relations: []map[string]any{},
			Objects:   []exportv1.MediaObjectRef{{Path: "media/lib-1/b.bin"}},
		}),
		mustRec(t, exportv1.ClassMedia, "media-1", ts, exportv1.MediaPayload{
			LibraryID: "lib-1",
			Title:     "Media One",
			Fields:    map[string]any{"durationSeconds": 120},
			Relations: []map[string]any{},
			Objects:   []exportv1.MediaObjectRef{{Path: "media/lib-1/a.bin"}},
		}),
		mustRec(t, exportv1.ClassEntity, "entity-1", ts, exportv1.EntityPayload{
			LibraryID: "lib-1",
			Kind:      "contributor",
			Title:     "Contributor One",
			Fields:    map[string]any{"role": "creator"},
			Relations: []map[string]any{
				{"relation": "contributed-to", "target": map[string]any{"class": exportv1.ClassMedia, "id": "media-1"}},
			},
		}),
		mustRec(t, exportv1.ClassMetadataEdit, "edit-1", ts, exportv1.MetadataEditPayload{
			Target:    exportv1.Reference{Class: exportv1.ClassMedia, ID: "media-1"},
			Field:     "title",
			Value:     "Curated Title",
			ProfileID: &profileID,
		}),
		mustRec(t, exportv1.ClassDisposition, "disp-1", ts, exportv1.DispositionPayload{
			Target:    exportv1.Reference{Class: exportv1.ClassMedia, ID: "media-1"},
			ProfileID: nilID,
			Value:     "favorite",
		}),
		mustRec(t, exportv1.ClassTag, "tag-2", ts, exportv1.TagPayload{
			Name:        "Child",
			ParentTagID: ptr("tag-1"),
		}),
		mustRec(t, exportv1.ClassTag, "tag-1", ts, exportv1.TagPayload{
			Name:        "Root",
			ParentTagID: nil,
		}),
		mustRec(t, exportv1.ClassTagAssignment, "ta-1", ts, exportv1.TagAssignmentPayload{
			TagID:  "tag-2",
			Target: exportv1.Reference{Class: exportv1.ClassMedia, ID: "media-1"},
		}),
		mustRec(t, exportv1.ClassCollection, "coll-1", ts, exportv1.CollectionPayload{
			LibraryID:          "lib-1",
			Name:               "Favourites",
			ParentCollectionID: nil,
			SortOrder:          0,
		}),
		mustRec(t, exportv1.ClassCollectionItem, "ci-1", ts, exportv1.CollectionItemPayload{
			CollectionID: "coll-1",
			Target:       exportv1.Reference{Class: exportv1.ClassMedia, ID: "media-1"},
			SortOrder:    1,
		}),
		mustRec(t, exportv1.ClassMarker, "marker-1", ts, exportv1.MarkerPayload{
			MediaID:      "media-1",
			Title:        "Opening",
			StartSeconds: 0,
			EndSeconds:   &endSec,
			SegmentKind:  &segKind,
		}),
		mustRec(t, exportv1.ClassWatchState, "ws-1", ts, exportv1.WatchStatePayload{
			ProfileID:       profileID,
			MediaID:         "media-1",
			PositionSeconds: 42,
			DurationSeconds: 120,
			Watched:         false,
			Rating:          &rating,
			PlayCount:       1,
		}),
		mustRec(t, exportv1.ClassFieldLock, "lock-1", ts, exportv1.FieldLockPayload{
			Target:    exportv1.Reference{Class: exportv1.ClassMedia, ID: "media-1"},
			Field:     "title",
			Locked:    true,
			ProfileID: &profileID,
		}),
	}

	blobs := []exportv1.MediaBlob{
		{MediaID: "media-2", Path: "media/lib-1/b.bin", Protection: exportv1.ProtectionEncrypted, Content: []byte("enc-bytes-2")},
		{MediaID: "media-1", Path: "media/lib-1/a.bin", Protection: exportv1.ProtectionPlaintext, Content: []byte("plain-bytes-1")},
	}

	input := exportv1.Package{
		ExportID:                            "export-roundtrip-1",
		CreatedAt:                           ts.Format(time.RFC3339),
		Generator:                           exportv1.Generator{Name: "beamfall-test", Version: "1.0.0"},
		HouseholdDataDisclosureAcknowledged: true,
		Records:                             records,
		MediaBlobs:                          blobs,
	}

	dirA := filepath.Join(t.TempDir(), "pkg-a")
	dirB := filepath.Join(t.TempDir(), "pkg-b")

	mA, err := exportv1.WritePackage(dirA, input)
	if err != nil {
		t.Fatalf("WritePackage(dirA): %v", err)
	}
	if _, err := exportv1.WritePackage(dirB, input); err != nil {
		t.Fatalf("WritePackage(dirB): %v", err)
	}
	if len(mA.DataFiles) != 15 {
		t.Fatalf("expected 15 dataFiles, got %d", len(mA.DataFiles))
	}
	if mA.MediaObjects[0].Path != "media/lib-1/a.bin" || mA.MediaObjects[1].Path != "media/lib-1/b.bin" {
		t.Fatalf("mediaObjects not sorted by path: %+v", mA.MediaObjects)
	}

	// Deterministic byte equality across two runs.
	rawA, err := os.ReadFile(filepath.Join(dirA, "manifest.json")) // #nosec G304 -- test TempDir
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := os.ReadFile(filepath.Join(dirB, "manifest.json")) // #nosec G304 -- test TempDir
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rawA, rawB) {
		t.Fatalf("manifest.json output was not deterministic across repeated WritePackage calls")
	}
	for _, df := range mA.DataFiles {
		fa, err := os.ReadFile(filepath.Join(dirA, filepath.FromSlash(df.Path))) // #nosec G304 -- test TempDir
		if err != nil {
			t.Fatal(err)
		}
		fb, err := os.ReadFile(filepath.Join(dirB, filepath.FromSlash(df.Path))) // #nosec G304 -- test TempDir
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(fa, fb) {
			t.Fatalf("%s differed between deterministic exports", df.Path)
		}
	}

	validated, err := exportv1.ValidatePackage(dirA)
	if err != nil {
		t.Fatalf("ValidatePackage(dirA): %v", err)
	}
	if len(validated.Records) != len(records) {
		t.Fatalf("validated record count = %d, want %d", len(validated.Records), len(records))
	}
}

func TestValidatePackageRejections(t *testing.T) {
	copyFixture := func(t *testing.T) string {
		t.Helper()
		src := filepath.Join("..", "..", "contracts", "export", "v1", "fixtures", "full-state")
		dst := filepath.Join(t.TempDir(), "pkg")
		err := filepath.WalkDir(src, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			target := filepath.Join(dst, rel)
			if d.IsDir() {
				return os.MkdirAll(target, 0o750)
			}
			raw, err := os.ReadFile(p) // #nosec G122,G304 -- test fixture walk
			if err != nil {
				return err
			}
			return os.WriteFile(target, raw, 0o600) // #nosec G703 -- test TempDir target
		})
		if err != nil {
			t.Fatal(err)
		}
		return dst
	}

	t.Run("duplicate JSON key in manifest", func(t *testing.T) {
		dir := copyFixture(t)
		raw, err := os.ReadFile(filepath.Join(dir, "manifest.json")) // #nosec G304 -- test TempDir // #nosec G304 -- test TempDir
		if err != nil {
			t.Fatal(err)
		}
		mutated := strings.Replace(string(raw), `"exportID": "fixture-full-state-v1",`, `"exportID": "fixture-full-state-v1", "exportID": "dup",`, 1)
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(mutated), 0o600); err != nil { // #nosec G703 -- test TempDir
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected duplicate JSON key in manifest to fail")
		}
	})

	t.Run("duplicate JSON key nested in record payload", func(t *testing.T) {
		dir := copyFixture(t)
		p := filepath.Join(dir, "records", "tag.jsonl")
		badLine := `{"formatVersion":"1.0.0","class":"tag","id":"tag-1","updatedAt":"2026-07-11T00:00:00Z","payload":{"name":"Keep","name":"Dup","parentTagID":null}}` + "\n"
		writeRehashedDataFile(t, dir, "records/tag.jsonl", badLine)
		_ = p
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected duplicate JSON key in record payload to fail")
		}
	})

	t.Run("disclosure acknowledged false rejected", func(t *testing.T) {
		dir := copyFixture(t)
		raw, _ := os.ReadFile(filepath.Join(dir, "manifest.json")) // #nosec G304 -- test TempDir
		mutated := strings.Replace(string(raw), `"householdDataDisclosureAcknowledged": true`, `"householdDataDisclosureAcknowledged": false`, 1)
		_ = os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(mutated), 0o600) // #nosec G703 -- test TempDir
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected householdDataDisclosureAcknowledged=false to fail")
		}
	})

	t.Run("non-canonical dataFiles order rejected", func(t *testing.T) {
		dir := copyFixture(t)
		m := readManifest(t, dir)
		m.DataFiles[0], m.DataFiles[1] = m.DataFiles[1], m.DataFiles[0]
		writeManifest(t, dir, m)
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected non-canonical dataFiles order to fail")
		}
	})

	t.Run("non-canonical exclusions order rejected", func(t *testing.T) {
		dir := copyFixture(t)
		m := readManifest(t, dir)
		m.Exclusions[0], m.Exclusions[1] = m.Exclusions[1], m.Exclusions[0]
		writeManifest(t, dir, m)
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected non-canonical exclusions order to fail")
		}
	})

	t.Run("missing mandatory exclusion rejected", func(t *testing.T) {
		dir := copyFixture(t)
		m := readManifest(t, dir)
		m.Exclusions = m.Exclusions[:1]
		writeManifest(t, dir, m)
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected missing face-biometric-templates exclusion to fail")
		}
	})

	t.Run("bad digest and byteLength rejected", func(t *testing.T) {
		dir := copyFixture(t)
		if err := os.WriteFile(filepath.Join(dir, "media", "library-1", "example-media.bin"), []byte("tampered"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected tampered media blob to fail byteLength/sha256 check")
		}
	})

	t.Run("tampered embedded schema copy rejected", func(t *testing.T) {
		dir := copyFixture(t)
		if err := os.WriteFile(filepath.Join(dir, "schema", "record.schema.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected modified schema/record.schema.json to fail")
		}
	})

	t.Run("symlink inside package rejected", func(t *testing.T) {
		dir := copyFixture(t)
		outside := filepath.Join(t.TempDir(), "outside.bin")
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "media", "library-1", "example-media.bin")
		_ = os.Remove(target)
		if err := os.Symlink(outside, target); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected symlink inside package to fail")
		}
	})

	t.Run("dangling reference target rejected", func(t *testing.T) {
		dir := copyFixture(t)
		badLine := `{"formatVersion":"1.0.0","class":"tagAssignment","id":"tag-assignment-1","updatedAt":"2026-07-11T00:00:00Z","payload":{"tagID":"tag-1","target":{"class":"media","id":"missing-media"}}}` + "\n"
		writeRehashedDataFile(t, dir, "records/tag-assignment.jsonl", badLine)
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected dangling target reference to fail")
		}
	})

	t.Run("undeclared file under media rejected", func(t *testing.T) {
		dir := copyFixture(t)
		if err := os.WriteFile(filepath.Join(dir, "media", "library-1", "extra.bin"), []byte("unindexed"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dir); err == nil {
			t.Fatal("expected undeclared media file to fail")
		}
	})

	t.Run("unexpected entries in package root rejected", func(t *testing.T) {
		dirFile := copyFixture(t)
		if err := os.WriteFile(filepath.Join(dirFile, "stray.txt"), []byte("extra"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dirFile); err == nil || !strings.Contains(err.Error(), "unexpected entry") {
			t.Fatalf("expected unexpected root file error, got %v", err)
		}

		dirSub := copyFixture(t)
		if err := os.Mkdir(filepath.Join(dirSub, "extra"), 0o750); err != nil {
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dirSub); err == nil || !strings.Contains(err.Error(), "unexpected entry") {
			t.Fatalf("expected unexpected root dir error, got %v", err)
		}
	})

	t.Run("symlink in package root rejected", func(t *testing.T) {
		dir := copyFixture(t)
		outside := filepath.Join(t.TempDir(), "outside.dir")
		if err := os.MkdirAll(outside, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(dir, "records-link")); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		if _, err := exportv1.ValidatePackage(dir); err == nil || !strings.Contains(err.Error(), "symlink forbidden") {
			t.Fatalf("expected root symlink error, got %v", err)
		}
	})

	t.Run("media object sha256 and byteLength mismatches rejected via streaming check", func(t *testing.T) {
		dirHash := copyFixture(t)
		target := filepath.Join(dirHash, "media", "library-1", "example-media.bin")
		raw, err := os.ReadFile(target) // #nosec G304 -- test TempDir
		if err != nil || len(raw) == 0 {
			t.Fatalf("read fixture media object: %v (len=%d)", err, len(raw))
		}
		raw[0] ^= 0xff
		if err := os.WriteFile(target, raw, 0o600); err != nil { // #nosec G703 -- test TempDir
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dirHash); err == nil || !strings.Contains(err.Error(), "sha256=") {
			t.Fatalf("expected media sha256 mismatch error, got %v", err)
		}

		dirLen := copyFixture(t)
		targetLen := filepath.Join(dirLen, "media", "library-1", "example-media.bin")
		if err := os.WriteFile(targetLen, []byte("short"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := exportv1.ValidatePackage(dirLen); err == nil || !strings.Contains(err.Error(), "byteLength=") {
			t.Fatalf("expected media byteLength mismatch error, got %v", err)
		}
	})

	t.Run("forbidden biometric or signing key field rejected", func(t *testing.T) {
		ts := time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC)
		for _, badField := range []string{"faceBiometricTemplates", "signingKey", "privateKey", "deviceBoundSecrets"} {
			_, err := exportv1.NewRecord(exportv1.ClassMedia, "media-1", ts, exportv1.MediaPayload{
				LibraryID: "lib-1",
				Title:     "Bad",
				Fields:    map[string]any{badField: "opaque"},
				Relations: []map[string]any{},
				Objects:   []exportv1.MediaObjectRef{},
			})
			if err == nil {
				t.Fatalf("expected excluded field name %q to be rejected", badField)
			}
		}
	})
}

func mustRec(t *testing.T, class, id string, ts time.Time, payload any) exportv1.Record {
	t.Helper()
	rec, err := exportv1.NewRecord(class, id, ts, payload)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func ptr(s string) *string { return &s }

func readManifest(t *testing.T, dir string) exportv1.Manifest {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json")) // #nosec G304 -- test TempDir
	if err != nil {
		t.Fatal(err)
	}
	var m exportv1.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func writeManifest(t *testing.T, dir string, m exportv1.Manifest) {
	t.Helper()
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeRehashedDataFile(t *testing.T, dir, relPath, content string) {
	t.Helper()
	dst := filepath.Join(dir, filepath.FromSlash(relPath))
	raw := []byte(content)
	if err := os.WriteFile(dst, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	m := readManifest(t, dir)
	sum := sha256.Sum256(raw)
	hexSum := hex.EncodeToString(sum[:])
	updated := false
	for i := range m.DataFiles {
		if m.DataFiles[i].Path == relPath {
			m.DataFiles[i].ByteLength = int64(len(raw))
			m.DataFiles[i].SHA256 = hexSum
			updated = true
			break
		}
	}
	if !updated {
		t.Fatalf("manifest missing dataFile %q", relPath)
	}
	writeManifest(t, dir, m)
}
