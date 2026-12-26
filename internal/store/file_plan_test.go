package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

func TestFilePlanOrganizeTemplate2HopRelationsTagsFormattersAndRoots(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700200000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootB, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{rootA, rootB}); err != nil {
		t.Fatal(err)
	}

	// Media A in rootA with 2-hop relation (show -> season -> episode), attrs, year, and tags.
	epPathA := filepath.Join(rootA, "inbox", "raw_ep.mp4")
	epA := importFileOnDisk(t, st, "library-local", epPathA, "Pilot", "oshash-ep-a")
	if err := os.WriteFile(filepath.Join(rootA, "inbox", "raw_ep.en.srt"), []byte("sub"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media SET year = 2024 WHERE id = ?`, epA); err != nil {
		t.Fatal(err)
	}

	// Media B in rootB to verify KeepCurrentRoot preserves each file's owning root.
	epPathB := filepath.Join(rootB, "unsorted", "raw_ep2.mp4")
	epB := importFileOnDisk(t, st, "library-local", epPathB, "Second", "oshash-ep-b")

	// Entities: show -> season -> episode.
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO entity(id, library_id, kind, title) VALUES
			('ent-show', 'library-local', 'show', 'Starlight'),
			('ent-s1', 'library-local', 'season', 'Season 1')
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO entity_field_int(entity_id, kind, field, field_type, value)
		VALUES ('ent-s1', 'season', 'number', 'number', 1)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO entity_relation(from_entity_id, relation, to_entity_id, to_media_id, attributes) VALUES
			('ent-show', 'show', 'ent-s1', NULL, NULL),
			('ent-s1', 'season', NULL, ?, '{"episode":2}'),
			('ent-s1', 'season', NULL, ?, '{"episode":3}')
	`, epA, epB); err != nil {
		t.Fatal(err)
	}
	// Tags on epA.
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO tag(id, name, created_at_ms, updated_at_ms) VALUES
			('tag-1', 'Sci-Fi', 1000, 1000),
			('tag-2', 'HDR', 1000, 1000);
		INSERT INTO media_tag(media_id, tag_id) VALUES (?, 'tag-1'), (?, 'tag-2');
	`, epA, epA); err != nil {
		t.Fatal(err)
	}

	tmpl := `{rel.season.show.title}/Season {rel.season.number|pad:2}/{rel.season.show.title} - S{rel.season.number|pad:2}E{rel.season@attr.episode|pad:2} - {title}[ ({year})][ - {tags|sort}]`

	batch, err := st.OrganizeApplyWithOptions(ctx, "library-local", OrganizeOptions{
		Template:        tmpl,
		KeepCurrentRoot: true,
		CollisionPolicy: OrganizeCollisionFail,
		PruneEmptyDirs:  true,
	}, filter, now)
	if err != nil {
		t.Fatalf("OrganizeApplyWithOptions: %v", err)
	}
	if batch.Affected != 2 {
		t.Fatalf("batch.Affected = %d, want 2", batch.Affected)
	}

	wantA := filepath.Join(rootA, "Starlight", "Season 01", "Starlight - S01E02 - Pilot (2024) - HDR, Sci-Fi.mp4")
	wantASRT := filepath.Join(rootA, "Starlight", "Season 01", "Starlight - S01E02 - Pilot (2024) - HDR, Sci-Fi.en.srt")
	wantB := filepath.Join(rootB, "Starlight", "Season 01", "Starlight - S01E03 - Second.mp4")

	for _, p := range []string{wantA, wantASRT, wantB} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected organized file %q: %v", p, err)
		}
	}
	// Empty inbox/unsorted dirs should be pruned.
	if _, err := os.Stat(filepath.Join(rootA, "inbox")); !os.IsNotExist(err) {
		t.Fatalf("expected pruned empty dir %q, err=%v", filepath.Join(rootA, "inbox"), err)
	}
	if _, err := os.Stat(filepath.Join(rootB, "unsorted")); !os.IsNotExist(err) {
		t.Fatalf("expected pruned empty dir %q, err=%v", filepath.Join(rootB, "unsorted"), err)
	}

	// UndoBatch recreates pruned empty dirs and moves files + companions back.
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	for _, p := range []string{epPathA, filepath.Join(rootA, "inbox", "raw_ep.en.srt"), epPathB} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected restored file %q after undo: %v", p, err)
		}
	}
}

func TestFilePlanOrganizeCollisionPoliciesAndIntraMediaCollision(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700210000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	// Existing target on disk colliding with "{title}".
	existing := filepath.Join(root, "Collision.mp4")
	if err := os.WriteFile(existing, []byte("pre-existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(root, "in", "raw.mp4")
	importFileOnDisk(t, st, "library-local", src, "Collision", "oshash-col-1")

	// 1. Default policy = fail.
	if _, err := st.OrganizeApplyWithOptions(ctx, "library-local", OrganizeOptions{
		Template:        "{title}",
		CollisionPolicy: OrganizeCollisionFail,
	}, filter, now); err == nil {
		t.Fatal("expected fail collision policy to error")
	}

	// 2. Skip policy omits colliding item.
	skipChanges, err := st.OrganizePreviewWithOptions(ctx, "library-local", OrganizeOptions{
		Template:        "{title}",
		CollisionPolicy: OrganizeCollisionSkip,
	}, filter)
	if err != nil {
		t.Fatalf("OrganizePreviewWithOptions(skip): %v", err)
	}
	if len(skipChanges) != 0 {
		t.Fatalf("skip preview = %+v, want 0", skipChanges)
	}

	// 3. Suffix policy allocates "Collision (2).mp4".
	suffixChanges, err := st.OrganizePreviewWithOptions(ctx, "library-local", OrganizeOptions{
		Template:        "{title}",
		CollisionPolicy: OrganizeCollisionSuffix,
	}, filter)
	if err != nil {
		t.Fatalf("OrganizePreviewWithOptions(suffix): %v", err)
	}
	wantSuffix := filepath.Join(root, "Collision (2).mp4")
	if len(suffixChanges) != 1 || suffixChanges[0].NewPath != wantSuffix {
		t.Fatalf("suffix preview = %+v, want %q", suffixChanges, wantSuffix)
	}

	// 4. Trash-existing policy trashes existing target and UndoBatch restores both!
	batch, err := st.OrganizeApplyWithOptions(ctx, "library-local", OrganizeOptions{
		Template:        "{title}",
		CollisionPolicy: OrganizeCollisionTrashExisting,
	}, filter, now)
	if err != nil {
		t.Fatalf("OrganizeApplyWithOptions(trash-existing): %v", err)
	}
	assertFileContent(t, existing, "Collision bytes")
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatalf("UndoBatch(trash-existing): %v", err)
	}
	assertFileContent(t, existing, "pre-existing")
	assertFileContent(t, src, "Collision bytes")
}

func TestFilePlanPruneExplicitFalse(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{AllLibraries: true}
	now := time.Unix(1700260000, 0)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{CustomTemplate: "{title}", PruneEmptyDirs: true}, filter, now); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "source")
	id := importFileOnDisk(t, st, "library-local", filepath.Join(dir, "file.mp3"), "Song", "song")
	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanOrganize, MediaIDs: []MediaID{id}}
	saved, err := st.FilePlanPreview(ctx, req, nil, filter)
	if err != nil || !saved.pruneEmptyDirs {
		t.Fatalf("saved: %+v %v", saved, err)
	}
	req.Organize = &OrganizeOptions{PruneEmptyDirs: false}
	plan, err := st.FilePlanPreview(ctx, req, nil, filter)
	if err != nil || plan.pruneEmptyDirs || len(plan.Actions) != 1 || plan.PlanHash == saved.PlanHash {
		t.Fatalf("explicit: %+v %v", plan, err)
	}
	req.ExpectedPlanHash = plan.PlanHash
	if _, _, err := st.FilePlanApply(ctx, req, nil, filter, now); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("vacated directory: %v %v", entries, err)
	}
}

func TestFilePlanPolicyCRUDAndEncryptedRefusal(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700220000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	// Default policy.
	def, err := st.LibraryFileManagementPolicy(ctx, "library-local", filter)
	if err != nil {
		t.Fatalf("LibraryFileManagementPolicy(default): %v", err)
	}
	if def.TagWritebackMode != TagWritebackOff || !def.KeepCurrentRoot || def.CollisionPolicy != OrganizeCollisionFail {
		t.Fatalf("default policy = %+v", def)
	}

	// Set and read back.
	updated, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{
		PresetID:                "standard",
		CustomTemplate:          "{title}[ ({year})]",
		CollisionPolicy:         OrganizeCollisionSuffix,
		PruneEmptyDirs:          true,
		KeepCurrentRoot:         true,
		TagWritebackMode:        TagWritebackManualOnly,
		SidecarWritebackEnabled: true,
	}, filter, now)
	if err != nil {
		t.Fatalf("SetLibraryFileManagementPolicy: %v", err)
	}
	got, err := st.LibraryFileManagementPolicy(ctx, "library-local", filter)
	if err != nil {
		t.Fatalf("LibraryFileManagementPolicy(after set): %v", err)
	}
	if got.PresetID != "standard" || got.TagWritebackMode != TagWritebackManualOnly || !got.PruneEmptyDirs || !got.SidecarWritebackEnabled {
		t.Fatalf("round-trip policy = %+v, want %+v", got, updated)
	}

	// Encrypted library strictly refuses file management operations.
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE library SET encrypted = 1 WHERE id = 'library-local'`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{TagWritebackMode: TagWritebackManualOnly}, filter, now); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Fatalf("SetLibraryFileManagementPolicy on encrypted library = %v, want encrypted refusal", err)
	}
	if _, err := st.AuditLibraryDiskHygiene(ctx, "library-local", nil, filter); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Fatalf("AuditLibraryDiskHygiene on encrypted library = %v, want encrypted refusal", err)
	}
	if _, err := st.FilePlanPreview(ctx, FilePlanRequest{LibraryID: "library-local", Kind: FilePlanHygiene}, nil, filter); err == nil || !strings.Contains(err.Error(), "encrypted") {
		t.Fatalf("FilePlanPreview on encrypted library = %v, want encrypted refusal", err)
	}
}

func TestFilePlanAuditDiskHygieneAllCategories(t *testing.T) {
	st := openSeeded(t)
	st.AllowEmbeddedTagWritesForTest()
	ctx := context.Background()
	now := time.Unix(1700230000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	// Policy with template + manual-only tag writeback to trigger naming-drift and tag-drift.
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{
		CustomTemplate:   "Organized/{title}",
		TagWritebackMode: TagWritebackManualOnly,
	}, filter, now); err != nil {
		t.Fatal(err)
	}

	// Duplicate pair sharing oshash.
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "dup1.mp4"), "Movie One", "oshash-dup-shared")
	importFileOnDisk(t, st, "library-local", filepath.Join(root, "dup2.mp4"), "Movie Two", "oshash-dup-shared")

	// Orphan sidecar, junk file, and empty dir.
	if err := os.WriteFile(filepath.Join(root, "orphan.en.srt"), []byte("orphan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Thumbs.db"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "empty-folder"), 0o750); err != nil {
		t.Fatal(err)
	}

	spec := &sdk.FileManagementSpec{
		StorageBacked: true,
		TagWriteback:  tagWriteSpec("mp4", "©nam").TagWriteback,
		HygieneRules: &sdk.DiskHygieneSpec{
			JunkGlobs:             []string{"Thumbs.db"},
			FlagUnmatchedSidecars: true,
		},
	}

	report, err := st.AuditLibraryDiskHygiene(ctx, "library-local", spec, filter)
	if err != nil {
		t.Fatalf("AuditLibraryDiskHygiene: %v", err)
	}

	for _, cat := range []DiskHygieneCategory{
		HygieneOrphanSidecars,
		HygieneEmptyDirs,
		HygieneJunkFiles,
		HygieneTagDrift,
		HygieneNamingDrift,
		HygieneDuplicates,
	} {
		if report.Counts[string(cat)] == 0 {
			t.Fatalf("expected >0 findings for %q, counts=%+v findings=%+v", cat, report.Counts, report.Findings)
		}
	}
}

func TestFilePlanPreviewApplyHashCheckUndoAndRecentBatches(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700240000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	junk := filepath.Join(root, "Thumbs.db")
	emptyDir := filepath.Join(root, "unused-dir")
	if err := os.WriteFile(junk, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyDir, 0o750); err != nil {
		t.Fatal(err)
	}

	spec := &sdk.FileManagementSpec{
		StorageBacked: true,
		HygieneRules: &sdk.DiskHygieneSpec{
			JunkGlobs:             []string{"Thumbs.db"},
			FlagUnmatchedSidecars: true,
		},
	}

	req := FilePlanRequest{
		LibraryID:         "library-local",
		Kind:              FilePlanHygiene,
		HygieneCategories: []DiskHygieneCategory{HygieneJunkFiles, HygieneEmptyDirs},
	}
	plan1, err := st.FilePlanPreview(ctx, req, spec, filter)
	if err != nil {
		t.Fatalf("FilePlanPreview: %v", err)
	}
	plan2, err := st.FilePlanPreview(ctx, req, spec, filter)
	if err != nil {
		t.Fatalf("FilePlanPreview(2): %v", err)
	}
	if plan1.PlanHash == "" || plan1.PlanHash != plan2.PlanHash {
		t.Fatalf("PlanHash not deterministic: %q vs %q", plan1.PlanHash, plan2.PlanHash)
	}
	if len(plan1.Actions) != 2 {
		t.Fatalf("plan actions = %+v, want 2", plan1.Actions)
	}

	// Stale/wrong PlanHash is refused.
	badReq := req
	badReq.ExpectedPlanHash = "sha256:deadbeef"
	if _, _, err := st.FilePlanApply(ctx, badReq, spec, filter, now); err == nil {
		t.Fatal("expected PlanHash mismatch error")
	}

	// Apply with exact PlanHash.
	req.ExpectedPlanHash = plan1.PlanHash
	batch, results, err := st.FilePlanApply(ctx, req, spec, filter, now)
	if err != nil {
		t.Fatalf("FilePlanApply: %v", err)
	}
	if batch.ID == "" || batch.Affected != 2 || len(results) != 2 {
		t.Fatalf("apply batch=%+v results=%+v", batch, results)
	}
	if _, err := os.Stat(junk); !os.IsNotExist(err) {
		t.Fatalf("expected junk trashed, stat err=%v", err)
	}
	if _, err := os.Stat(emptyDir); !os.IsNotExist(err) {
		t.Fatalf("expected emptyDir removed, stat err=%v", err)
	}

	// RecentBatches lists the applied batch.
	recent, err := st.RecentBatches(ctx, "library-local", 10, filter)
	if err != nil {
		t.Fatalf("RecentBatches: %v", err)
	}
	if len(recent) == 0 || recent[0].ID != batch.ID || !recent[0].CanUndo {
		t.Fatalf("RecentBatches = %+v, want head %q CanUndo=true", recent, batch.ID)
	}

	// UndoBatch restores both the trashed junk file and the removed empty dir!
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	assertFileContent(t, junk, "junk")
	if info, err := os.Stat(emptyDir); err != nil || !info.IsDir() {
		t.Fatalf("expected emptyDir restored, err=%v", err)
	}
}

func TestFilePlanRekeyMediaFileFingerprintTx(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700250000, 0).UTC()

	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, "track.flac")
	importFileOnDisk(t, st, "library-local", p, "Track", "oshash-old")
	oldFP := HashMediaFilePath(p)
	newFP := "sha256:rekeyed-new-fingerprint-0001"

	// Populate all dependent tables keyed by content_fingerprint / media_fingerprint.
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media_file_stream(content_fingerprint, stream_index, stream_type, codec)
		VALUES (?, 0, 'audio', 'flac');
		INSERT INTO media_file_sidecar_caption(content_fingerprint, rel_path, format, language)
		VALUES (?, 'track.en.srt', 'srt', 'en');
		INSERT INTO media_file_font_attachment(content_fingerprint, filename, mime_type)
		VALUES (?, 'font.ttf', 'font/ttf');
		INSERT INTO media_embedding(media_fingerprint, embedding_kind, dims, vector, indexed_at_ms)
		VALUES (?, 'sonic', 4, X'00010203', 1000);
	`, oldFP, oldFP, oldFP, oldFP); err != nil {
		t.Fatal(err)
	}

	tx, err := st.catalogW.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	if err := RekeyMediaFileFingerprintTx(ctx, tx, RekeyMediaFileFingerprintParams{
		OldFingerprint: oldFP,
		NewFingerprint: newFP,
		OSHash:         "oshash-new",
		SizeBytes:      4096,
		LastTagHash:    "taghash-abc",
		LastTagSyncAt:  now,
	}); err != nil {
		t.Fatalf("RekeyMediaFileFingerprintTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var gotOSHash, gotTagHash string
	var gotSize, gotSync int64
	if err := st.catalogR.QueryRowContext(ctx, `
		SELECT oshash, size_bytes, last_tag_hash, last_tag_sync_ms
		FROM media_file WHERE content_fingerprint = ? AND missing_at_ms IS NULL
	`, newFP).Scan(&gotOSHash, &gotSize, &gotTagHash, &gotSync); err != nil {
		t.Fatalf("query new media_file: %v", err)
	}
	if gotOSHash != "oshash-new" || gotSize != 4096 || gotTagHash != "taghash-abc" || gotSync != timeToMillis(now) {
		t.Fatalf("rekeyed row = (%q, %d, %q, %d)", gotOSHash, gotSize, gotTagHash, gotSync)
	}

	for _, tc := range []struct {
		table string
		col   string
	}{
		{"media_file_stream", "content_fingerprint"},
		{"media_file_sidecar_caption", "content_fingerprint"},
		{"media_file_font_attachment", "content_fingerprint"},
		{"media_embedding", "media_fingerprint"},
	} {
		var oldCount, newCount int
		if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tc.table+` WHERE `+tc.col+` = ?`, oldFP).Scan(&oldCount); err != nil {
			t.Fatal(err)
		}
		if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+tc.table+` WHERE `+tc.col+` = ?`, newFP).Scan(&newCount); err != nil {
			t.Fatal(err)
		}
		if oldCount != 0 || newCount != 1 {
			t.Fatalf("%s counts = (old=%d, new=%d), want (0, 1)", tc.table, oldCount, newCount)
		}
	}
}

func TestFilePlanWriteTagsUndoExcludedAndRecentBatchesScope(t *testing.T) {
	st := openSeeded(t)
	st.AllowEmbeddedTagWritesForTest()
	ctx := context.Background()
	now := time.Unix(1700260000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetLibraryFileManagementPolicy(ctx, "library-local", FileManagementPolicy{
		TagWritebackMode: TagWritebackManualOnly, SidecarWritebackEnabled: true,
	}, filter, now); err != nil {
		t.Fatal(err)
	}

	lrcA := filepath.Join(root, "a.lrc")
	lrcB := filepath.Join(root, "b.lrc")
	importFileOnDisk(t, st, "library-local", lrcA, "New A", "oshash-a")
	importFileOnDisk(t, st, "library-local", lrcB, "New B", "oshash-b")
	if err := os.WriteFile(lrcA, []byte("[ti:Old A]\n[00:01.00]Line A\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lrcB, []byte("[ti:Old B]\n[00:01.00]Line B\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	spec := &sdk.FileManagementSpec{
		StorageBacked: true,
		TagWriteback: &sdk.TagWritebackSpec{
			Formats: []string{"lrc-sidecar"},
			FieldMappings: []sdk.TagFieldMappingSpec{
				{Source: "title", FormatKeys: map[string]string{"lrc-sidecar": "ti"}, Writable: true},
			},
		},
	}

	req := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanWriteTags}
	plan, err := st.FilePlanPreview(ctx, req, spec, filter)
	if err != nil {
		t.Fatalf("FilePlanPreview: %v", err)
	}
	if len(plan.Actions) != 2 {
		t.Fatalf("plan actions = %d, want 2", len(plan.Actions))
	}

	// Exclude b.lrc while keeping ExpectedPlanHash of the full plan.
	exclIdx := -1
	for i, act := range plan.Actions {
		if act.SourcePath == lrcB {
			exclIdx = i
			break
		}
	}
	if exclIdx < 0 {
		t.Fatalf("b.lrc not found in plan actions: %+v", plan.Actions)
	}
	req.ExpectedPlanHash = plan.PlanHash
	req.ExcludedIndices = []int{exclIdx}
	batch, results, err := st.FilePlanApply(ctx, req, spec, filter, now)
	if err != nil {
		t.Fatalf("FilePlanApply: %v", err)
	}
	if batch.Affected != 1 || len(results) != 1 {
		t.Fatalf("batch=%+v results=%+v, want 1 applied", batch, results)
	}
	gotA, _ := os.ReadFile(lrcA) //nolint:gosec // G304: test temp path
	gotB, _ := os.ReadFile(lrcB) //nolint:gosec // G304: test temp path
	if !strings.Contains(string(gotA), "[ti:New A]") {
		t.Fatalf("expected a.lrc updated, got %q", string(gotA))
	}
	if !strings.Contains(string(gotB), "[ti:Old B]") {
		t.Fatalf("expected excluded b.lrc unchanged, got %q", string(gotB))
	}

	// UndoBatch restores a.lrc back to "[ti:Old A]".
	if _, err := st.UndoBatch(ctx, batch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatalf("UndoBatch: %v", err)
	}
	restoredA, _ := os.ReadFile(lrcA) //nolint:gosec // G304: test temp path
	if !strings.Contains(string(restoredA), "[ti:Old A]") {
		t.Fatalf("expected a.lrc restored on undo, got %q", string(restoredA))
	}

	// RecentBatches with empty libraryID must not expose batches outside filter.
	emptyFilter := LibraryFilter{AllowedIDs: []LibraryID{"nonexistent-lib"}}
	hidden, err := st.RecentBatches(ctx, "", 10, emptyFilter)
	if err != nil {
		t.Fatalf("RecentBatches(emptyFilter): %v", err)
	}
	if len(hidden) != 0 {
		t.Fatalf("expected 0 batches for hidden-library filter, got %+v", hidden)
	}
}

func TestFilePlanFolderMoveCrossLibraryTrashExistingExclusionAndReadTags(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Unix(1700270000, 0).UTC()
	filter := LibraryFilter{AllLibraries: true}

	rootA, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootB, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{rootA}); err != nil {
		t.Fatal(err)
	}
	profiles, err := st.Profiles(ctx)
	if err != nil || len(profiles) == 0 {
		t.Fatalf("profiles: %v", err)
	}
	libB, err := st.CreateLibrary(ctx, "Dest Lib", false, "", profiles[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, libB.ID, []string{rootB}); err != nil {
		t.Fatal(err)
	}

	// 1. Folder move updating descendant media_file.path + undo
	srcDir := filepath.Join(rootA, "FolderOld")
	dstDir := filepath.Join(rootA, "FolderNew")
	if err := os.MkdirAll(srcDir, 0o750); err != nil {
		t.Fatal(err)
	}
	childFile := filepath.Join(srcDir, "child.mkv")
	childItem := importFileOnDisk(t, st, "library-local", childFile, "Child Item", "oshash-child")
	folderPlan, err := st.FilePlanPreview(ctx, FilePlanRequest{
		LibraryID: "library-local",
		Kind:      FilePlanRename,
		Renames:   []ManagedPathRename{{Path: srcDir, Name: "FolderNew"}},
	}, nil, filter)
	if err != nil {
		t.Fatalf("FilePlanPreview(folder rename): %v", err)
	}
	folderBatch, _, err := st.FilePlanApply(ctx, FilePlanRequest{
		LibraryID:        "library-local",
		Kind:             FilePlanRename,
		Renames:          []ManagedPathRename{{Path: srcDir, Name: "FolderNew"}},
		ExpectedPlanHash: folderPlan.PlanHash,
	}, nil, filter, now)
	if err != nil {
		t.Fatalf("FilePlanApply(folder rename): %v", err)
	}
	var gotPath string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT path FROM media_file WHERE media_id = ? AND missing_at_ms IS NULL`, childItem).Scan(&gotPath); err != nil {
		t.Fatal(err)
	}
	if gotPath != filepath.Join(dstDir, "child.mkv") {
		t.Fatalf("descendant media_file path = %q, want %q", gotPath, filepath.Join(dstDir, "child.mkv"))
	}
	if _, err := st.UndoBatch(ctx, folderBatch.ID, filter, now.Add(time.Minute)); err != nil {
		t.Fatalf("UndoBatch(folder rename): %v", err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT path FROM media_file WHERE media_id = ? AND missing_at_ms IS NULL`, childItem).Scan(&gotPath); err != nil {
		t.Fatal(err)
	}
	if gotPath != childFile {
		t.Fatalf("restored descendant media_file path = %q, want %q", gotPath, childFile)
	}

	// 2. Cross-library FilePlanMove with companion sidecar + media.library_id update + undo
	xFile := filepath.Join(rootA, "cross.mkv")
	xSidecar := filepath.Join(rootA, "cross.en.srt")
	xItem := importFileOnDisk(t, st, "library-local", xFile, "Cross", "oshash-cross")
	if err := os.WriteFile(xSidecar, []byte("1\n00:00:00,000 --> 00:00:01,000\nHi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	xReq := FilePlanRequest{
		LibraryID:          "library-local",
		Kind:               FilePlanMove,
		Paths:              []string{xFile},
		DestinationLibrary: libB.ID,
		DestinationFolder:  rootB,
	}
	xPlan, err := st.FilePlanPreview(ctx, xReq, nil, filter)
	if err != nil {
		t.Fatalf("FilePlanPreview(cross-lib move): %v", err)
	}
	xReq.ExpectedPlanHash = xPlan.PlanHash
	xBatch, _, err := st.FilePlanApply(ctx, xReq, nil, filter, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("FilePlanApply(cross-lib move): %v", err)
	}
	if _, err := st.UndoBatch(ctx, xBatch.ID, LibraryFilter{AllowedIDs: []LibraryID{libB.ID}}, now); err == nil {
		t.Fatal("undo allowed restoration into hidden source")
	}
	var gotLib string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT library_id FROM media WHERE id = ?`, xItem).Scan(&gotLib); err != nil {
		t.Fatal(err)
	}
	if gotLib != string(libB.ID) {
		t.Fatalf("cross-lib media.library_id = %q, want %q", gotLib, libB.ID)
	}
	if _, err := os.Stat(filepath.Join(rootB, "cross.en.srt")); err != nil {
		t.Fatalf("expected companion moved to rootB: %v", err)
	}
	if _, err := st.UndoBatch(ctx, xBatch.ID, filter, now.Add(3*time.Minute)); err != nil {
		t.Fatalf("UndoBatch(cross-lib move): %v", err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT library_id FROM media WHERE id = ?`, xItem).Scan(&gotLib); err != nil {
		t.Fatal(err)
	}
	if gotLib != "library-local" {
		t.Fatalf("restored media.library_id = %q, want library-local", gotLib)
	}

	// 3. OrganizeCollisionTrashExisting in FilePlanApply
	orgSrc := filepath.Join(rootA, "src-org.mkv")
	orgTarget := filepath.Join(rootA, "SameTitle.mkv")
	orgSrcItem := importFileOnDisk(t, st, "library-local", orgSrc, "SameTitle", "oshash-orgsrc")
	if err := os.WriteFile(orgTarget, []byte("old-target"), 0o600); err != nil {
		t.Fatal(err)
	}
	orgReq := FilePlanRequest{
		LibraryID: "library-local",
		Kind:      FilePlanOrganize,
		MediaIDs:  []MediaID{orgSrcItem},
		Organize: &OrganizeOptions{
			Template:        "{title}",
			CollisionPolicy: OrganizeCollisionTrashExisting,
		},
	}
	orgPlan, err := st.FilePlanPreview(ctx, orgReq, nil, filter)
	if err != nil || orgPlan.HasConflicts || len(orgPlan.Actions) != 1 || !orgPlan.Actions[0].TrashExisting {
		t.Fatalf("FilePlanPreview(trashExisting): plan=%+v err=%v", orgPlan, err)
	}
	orgReq.ExpectedPlanHash = orgPlan.PlanHash
	if _, err := st.catalogW.Exec(`CREATE TRIGGER fail_move BEFORE UPDATE OF path ON media_file
		BEGIN SELECT RAISE(ABORT, 'forced move failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.FilePlanApply(ctx, orgReq, nil, filter, now); err == nil || !strings.Contains(err.Error(), "forced move failure") {
		t.Fatalf("expected injected failure, got %v", err)
	}
	assertFileContent(t, orgSrc, "SameTitle bytes")
	assertFileContent(t, orgTarget, "old-target")
	if _, err := st.catalogW.Exec("DROP TRIGGER fail_move"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.FilePlanApply(ctx, orgReq, nil, filter, now.Add(4*time.Minute)); err != nil {
		t.Fatalf("FilePlanApply(trashExisting): %v", err)
	}

	// 4. Excluding Action 0 in an intra-batch collision allows Action 1 to apply cleanly
	colA := filepath.Join(rootA, "colA.mkv")
	colB := filepath.Join(rootA, "colB.mkv")
	importFileOnDisk(t, st, "library-local", colA, "ColA", "oshash-cola")
	importFileOnDisk(t, st, "library-local", colB, "ColB", "oshash-colb")
	colReq := FilePlanRequest{
		LibraryID: "library-local",
		Kind:      FilePlanRename,
		Renames: []ManagedPathRename{
			{Path: colA, Name: "SharedName.mkv"},
			{Path: colB, Name: "SharedName.mkv"},
		},
	}
	colPlan, err := st.FilePlanPreview(ctx, colReq, nil, filter)
	if err != nil || !colPlan.HasConflicts {
		t.Fatalf("FilePlanPreview(intra-batch collision): plan=%+v err=%v", colPlan, err)
	}
	colReq.ExpectedPlanHash = colPlan.PlanHash
	colReq.ExcludedIndices = []int{0}
	if _, _, err := st.FilePlanApply(ctx, colReq, nil, filter, now.Add(5*time.Minute)); err != nil {
		t.Fatalf("FilePlanApply(excluded colliding action 0): %v", err)
	}
	if _, err := os.Stat(filepath.Join(rootA, "SharedName.mkv")); err != nil {
		t.Fatalf("expected colB renamed to SharedName.mkv: %v", err)
	}

	// 5. FilePlanReadTags deterministic PlanHash + apply
	lrcPath := filepath.Join(rootA, "readback.lrc")
	lrcItem := importFileOnDisk(t, st, "library-local", lrcPath, "Old Catalog Title", "oshash-lrc-rb")
	if err := os.WriteFile(lrcPath, []byte("[ti:Disk Title]\n[00:01.00]Lyric\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rbSpec := &sdk.FileManagementSpec{
		StorageBacked: true,
		TagWriteback: &sdk.TagWritebackSpec{
			Formats: []string{"lrc-sidecar"},
			FieldMappings: []sdk.TagFieldMappingSpec{
				{Source: "title", FormatKeys: map[string]string{"lrc-sidecar": "ti"}, Writable: true},
			},
		},
	}
	rbReq := FilePlanRequest{LibraryID: "library-local", Kind: FilePlanReadTags, MediaIDs: []MediaID{lrcItem}}
	rb1, err := st.FilePlanPreview(ctx, rbReq, rbSpec, filter)
	if err != nil {
		t.Fatalf("FilePlanPreview(read-tags): %v", err)
	}
	rb2, err := st.FilePlanPreview(ctx, rbReq, rbSpec, filter)
	if err != nil || rb1.PlanHash != rb2.PlanHash || len(rb1.Actions) != 1 || len(rb1.Actions[0].TagDiffs) == 0 {
		t.Fatalf("FilePlanPreview(read-tags) determinism/diffs: rb1=%+v rb2=%+v err=%v", rb1, rb2, err)
	}
	rbReq.ExpectedPlanHash = rb1.PlanHash
	rbBatch, _, err := st.FilePlanApply(ctx, rbReq, rbSpec, filter, now.Add(6*time.Minute))
	if err != nil {
		t.Fatalf("FilePlanApply(read-tags): %v", err)
	}
	var gotTitle string
	if err := st.catalogR.QueryRowContext(ctx, `SELECT title FROM media WHERE id = ?`, lrcItem).Scan(&gotTitle); err != nil {
		t.Fatal(err)
	}
	if gotTitle != "Disk Title" {
		t.Fatalf("read-tags updated title = %q, want Disk Title", gotTitle)
	}
	if _, err := st.UndoBatch(ctx, rbBatch.ID, filter, now.Add(7*time.Minute)); err != nil {
		t.Fatalf("UndoBatch(read-tags): %v", err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT title FROM media WHERE id = ?`, lrcItem).Scan(&gotTitle); err != nil {
		t.Fatal(err)
	}
	if gotTitle != "Old Catalog Title" {
		t.Fatalf("read-tags undo title = %q, want Old Catalog Title", gotTitle)
	}
}
