package graph

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/manifest"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/tagwrite"
	sdk "github.com/beamfall/plugin-sdk"
)

func TestFileManagementCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name     string
		formats  []string
		embedded bool
		sidecars bool
	}{
		{"plain", nil, false, false},
		{"embedded", []string{"xmp-embedded"}, true, false},
		{"sidecar", []string{"xmp-sidecar"}, false, true},
		{"mixed", []string{"vorbis", "mp4", "lrc-sidecar"}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := &sdk.FileManagementSpec{StorageBacked: true}
			if tc.formats != nil {
				spec.TagWriteback = &sdk.TagWritebackSpec{Formats: tc.formats}
			}
			caps := fileManagementCapabilities(spec, true, true)
			if slices.Contains(caps, "manage.files.tags.embedded") != tc.embedded ||
				slices.Contains(caps, "manage.files.sidecars") != tc.sidecars {
				t.Fatalf("capabilities = %v", caps)
			}
			caps = fileManagementCapabilities(spec, true, false)
			if slices.Contains(caps, "manage.files.tags.embedded") || slices.Contains(caps, "manage.files.sidecars") != tc.sidecars {
				t.Fatalf("capabilities with embedded writes off = %v", caps)
			}
			if got := fileManagementCapabilities(spec, false, true); got == nil || len(got) != 0 {
				t.Fatalf("disabled capabilities = %#v, want []", got)
			}
		})
	}
}

func TestFilePlanPreviewPruning(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "original", "old.flac")
	if err := os.Mkdir(filepath.Dir(source), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: source, Title: "New", Class: store.MediaClassAudio,
		Container: "flac", Codec: "flac", ContentFingerprint: store.HashMediaFilePath(source),
	})
	if err != nil {
		t.Fatal(err)
	}
	openManagerAdminSession(t, st)
	handler := NewHandler(manifest.NewService(st, nil, nil), auth.NewService(st), st, nil)
	preview := func(kind string, prune *bool) FilePlanPreviewInfo {
		t.Helper()
		vars := map[string]any{
			"libraryID": "library-local", "mediaIDs": []string{string(media.ID)}, "kind": kind,
			"template": "sorted/{title}",
		}
		if prune != nil {
			vars["pruneEmptyDirs"] = *prune
		}
		var plan FilePlanPreviewInfo
		execGraph(t, handler, authorizeManager,
			`query($libraryID:String!,$kind:String!,$mediaIDs:[String!],$template:String,$pruneEmptyDirs:Boolean){
				filePlanPreview(libraryID:$libraryID,kind:$kind,mediaIDs:$mediaIDs,template:$template,
					pruneEmptyDirs:$pruneEmptyDirs){
					planHash actions { oldPath newPath }
				}
			}`, vars, "filePlanPreview", &plan)
		if plan.PlanHash == "" || len(plan.Actions) != 1 || plan.Actions[0].OldPath != source {
			t.Fatalf("unexpected preview: %+v", plan)
		}
		return plan
	}
	t.Logf("rename probe: %+v", preview("rename", nil).Actions)
	yes, no := true, false
	keep := preview("organize", nil)
	prune := preview("organize", &yes)
	if keep.PlanHash == prune.PlanHash {
		t.Fatal("organizing must not opt in to pruning")
	}
	var policy FileManagementPolicyInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$pruneEmptyDirs:Boolean){
			setFileManagementPolicy(libraryID:$libraryID,pruneEmptyDirs:$pruneEmptyDirs){ pruneEmptyDirs }
		}`, map[string]any{"libraryID": "library-local", "pruneEmptyDirs": true}, "setFileManagementPolicy", &policy)
	if !policy.PruneEmptyDirs || preview("organize", nil).PlanHash != prune.PlanHash {
		t.Fatal("omitting pruneEmptyDirs must inherit the saved policy")
	}
	override := preview("organize", &no)
	if override.PlanHash != keep.PlanHash {
		t.Fatal("explicit false must override the saved pruning policy")
	}
	var applied FilePlanApplyResultInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$planHash:String!){
			filePlanApply(libraryID:$libraryID,planHash:$planHash){ appliedCount }
		}`, map[string]any{"libraryID": "library-local", "planHash": override.PlanHash}, "filePlanApply", &applied)
	if applied.AppliedCount != 1 {
		t.Fatalf("apply = %+v", applied)
	}
	if entries, err := os.ReadDir(filepath.Dir(source)); err != nil || len(entries) != 0 {
		t.Fatalf("expected original directory retained and empty: entries=%v err=%v", entries, err)
	}
}

func TestFilePlanPreviewUsesSavedCollisionPolicy(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	source, taken := filepath.Join(root, "old.flac"), filepath.Join(root, "sorted", "New.flac")
	if err := os.Mkdir(filepath.Dir(taken), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{source, taken} {
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: source, Title: "New", Class: store.MediaClassAudio,
		Container: "flac", Codec: "flac", ContentFingerprint: store.HashMediaFilePath(source),
	})
	if err != nil {
		t.Fatal(err)
	}
	openManagerAdminSession(t, st)
	handler := NewHandler(manifest.NewService(st, nil, nil), auth.NewService(st), st, nil)
	preview := func(collision string) FilePlanPreviewInfo {
		t.Helper()
		vars := map[string]any{
			"libraryID": "library-local", "mediaIDs": []string{string(media.ID)},
			"template": "sorted/{title}", "pruneEmptyDirs": false,
		}
		if collision != "" {
			vars["collisionPolicy"] = collision
		}
		var plan FilePlanPreviewInfo
		execGraph(t, handler, authorizeManager,
			`query($libraryID:String!,$mediaIDs:[String!],$template:String,$collisionPolicy:String,$pruneEmptyDirs:Boolean){
				filePlanPreview(libraryID:$libraryID,kind:"organize",mediaIDs:$mediaIDs,template:$template,
					collisionPolicy:$collisionPolicy,pruneEmptyDirs:$pruneEmptyDirs){
					planHash collisionPolicy hasConflicts actions { oldPath newPath }
				}
			}`, vars, "filePlanPreview", &plan)
		return plan
	}
	if plan := preview(""); plan.CollisionPolicy != "fail" || !plan.HasConflicts {
		t.Fatalf("built-in default: %+v, want a fail conflict", plan)
	}
	var policy FileManagementPolicyInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$defaultCollisionPolicy:String){
			setFileManagementPolicy(libraryID:$libraryID,defaultCollisionPolicy:$defaultCollisionPolicy){ defaultCollisionPolicy }
		}`, map[string]any{"libraryID": "library-local", "defaultCollisionPolicy": "suffix"}, "setFileManagementPolicy", &policy)
	saved := preview("")
	if saved.CollisionPolicy != "suffix" || saved.HasConflicts || len(saved.Actions) != 1 || saved.Actions[0].NewPath == taken {
		t.Fatalf("saved default: %+v, want a suffixed target", saved)
	}
	if plan := preview("fail"); plan.CollisionPolicy != "fail" || !plan.HasConflicts {
		t.Fatalf("explicit policy: %+v, want a fail conflict", plan)
	}
	var applied FilePlanApplyResultInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$planHash:String!){
			filePlanApply(libraryID:$libraryID,planHash:$planHash){ appliedCount }
		}`, map[string]any{"libraryID": "library-local", "planHash": saved.PlanHash}, "filePlanApply", &applied)
	if _, err := os.Stat(saved.Actions[0].NewPath); applied.AppliedCount != 1 || err != nil {
		t.Fatalf("apply = %+v, err = %v", applied, err)
	}
}

func TestFileManagementGraphQLIntegration(t *testing.T) {
	ctx := context.Background()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	st.AllowEmbeddedTagWritesForTest()
	storetest.SetLibraryPlugin(t, dataDir, "library-local", "fixture-music")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}

	mediaPath := filepath.Join(root, "Artist - 2024 - Track One.flac")
	sidecarPath := filepath.Join(root, "Artist - 2024 - Track One.en.srt")
	junkPath := filepath.Join(root, "Thumbs.db")

	// Write a minimal valid FLAC file so tagwrite.ReadTags / WriteTags work on it.
	flacHeader := []byte{
		'f', 'L', 'a', 'C',
		0x80, 0x00, 0x00, 0x22, // STREAMINFO (last metadata block, 34 bytes)
		0x10, 0x00, 0x10, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x0a, 0xc4, 0x42, 0xf0, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0x00, 0x00,
	}
	if err := os.WriteFile(mediaPath, flacHeader, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sidecarPath, []byte("1\n00:00:00,000 --> 00:00:01,000\nHi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(junkPath, []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Write an initial tag on disk that differs from catalog title so diskTags detects drift.
	dirRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tagwrite.WriteTags(ctx, tagwrite.TagWriteRequest{
		Root:    dirRoot,
		RelPath: filepath.Base(mediaPath),
		Tags:    map[string][]string{"title": {"Old Disk Title"}},
	}); err != nil {
		_ = dirRoot.Close()
		t.Fatal(err)
	}
	_ = dirRoot.Close()

	imported, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:          "library-local",
		Path:               mediaPath,
		Title:              "Track One",
		Container:          "flac",
		Codec:              "flac",
		Class:              store.MediaClassAudio,
		ContentFingerprint: store.HashMediaFilePath(mediaPath),
		Year:               2024,
	})
	if err != nil {
		t.Fatal(err)
	}

	bundle := sdk.Bundle{
		ID:           "fixture-music",
		Version:      "1.0.0",
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  sdk.LocaleString{"en": "Fixture Music"},
		MediaLabel:   sdk.LocaleString{"en": "Track"},
		MediaClasses: []string{"audio"},
		Layouts: []sdk.LayoutSpec{{
			ID:   "browse",
			Role: "browse",
			Sections: []sdk.SectionSpec{{
				ID:          "all",
				Kind:        "grid",
				Title:       sdk.LocaleString{"en": "All"},
				ArtworkSlot: "poster",
				Source:      sdk.SourceSpec{Kind: "all-items"},
			}},
		}},
		MediaFields: []sdk.FieldSpec{{Name: "take", Type: "number", Label: sdk.LocaleString{"en": "Take"}}},
		FileManagement: &sdk.FileManagementSpec{
			StorageBacked:  true,
			FolderUnitMode: "none",
			Presets: []sdk.NamingPresetSpec{
				{
					ID:          "default",
					DisplayName: sdk.LocaleString{"en": "Default"},
					Template:    "{title} ({year})",
					Default:     true,
				},
			},
			CompanionSidecars: []sdk.CompanionSidecarSpec{
				{Kind: "caption", MatchMode: "stem-dot", Extensions: []string{"srt"}, RenameWithMedia: true},
			},
			TagWriteback: &sdk.TagWritebackSpec{
				Formats: []string{"vorbis"},
				FieldMappings: []sdk.TagFieldMappingSpec{
					{Source: "title", FormatKeys: map[string]string{"vorbis": "TITLE"}, Writable: true},
					{Source: "media.take", FormatKeys: map[string]string{"vorbis": "TAKE"}},
				},
			},
			HygieneRules: &sdk.DiskHygieneSpec{
				JunkGlobs:             []string{"Thumbs.db"},
				FlagUnmatchedSidecars: true,
			},
		},
	}
	reg, err := plugin.NewRegistry([]sdk.Bundle{bundle})
	if err != nil {
		t.Fatal(err)
	}
	openManagerAdminSession(t, st)
	handler := NewHandler(manifest.NewService(st, nil, reg), auth.NewService(st), st, reg)

	// 1. LibraryInfo.fileManagementSpec
	var libs []LibraryInfo
	execGraph(t, handler, authorizeManager,
		`query { libraries { id title fileManagementSpec { storageBacked capabilities folderUnitMode presets { id label template } tagWriteback { supported formats writableFields } } } }`,
		nil, "libraries", &libs,
	)
	var foundSpec *FileManagementSpecInfo
	for _, l := range libs {
		if l.FileManagementSpec != nil {
			foundSpec = l.FileManagementSpec
			break
		}
	}
	if foundSpec == nil || !foundSpec.StorageBacked || len(foundSpec.Presets) != 1 || foundSpec.TagWriteback == nil {
		t.Fatalf("expected fileManagementSpec on bound library, got %+v", libs)
	}
	wantCaps := []string{"manage.files.browse", "manage.files.rename", "manage.files.organize", "manage.files.move",
		"manage.files.tags.embedded", "manage.files.sidecars", "manage.files.trash"}
	if !slices.Equal(foundSpec.Capabilities, wantCaps) {
		t.Fatalf("capabilities = %v, want %v", foundSpec.Capabilities, wantCaps)
	}
	pluginID := "fixture-music"
	encrypted := handler.libraryFileManagementSpec(store.Library{PluginID: &pluginID, Encrypted: true})
	if encrypted.StorageBacked || len(encrypted.Capabilities) != 0 || encrypted.TagWriteback.Supported {
		t.Fatalf("encrypted library advertised disk operations: %+v", encrypted)
	}

	// 2. MediaManagerItemInfo.diskTags & sidecars
	var items MediaManagerItemsResultInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$folderPath:String){ mediaManagerItems(libraryID:$libraryID, folderPath:$folderPath){ total items { id filePath diskTags { field catalogValue diskValue drifted } sidecars { ext relPath kind } } } }`,
		map[string]any{"libraryID": "library-local", "folderPath": root},
		"mediaManagerItems", &items,
	)
	if items.Total != 1 || len(items.Items[0].Sidecars) != 1 {
		t.Fatalf("expected 1 item with 1 sidecar, got %+v", items)
	}
	var sawTitleDrift bool
	for _, dt := range items.Items[0].DiskTags {
		if dt.Field == "title" && dt.Drifted && dt.CatalogValue == "Track One" && dt.DiskValue == "Old Disk Title" {
			sawTitleDrift = true
		}
	}
	if !sawTitleDrift {
		t.Fatalf("expected title drift in diskTags, got %+v", items.Items[0].DiskTags)
	}

	// 3. Policy read & write (both fileManagementPolicy and libraryFileManagementPolicy aliases)
	var pol FileManagementPolicyInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!){ fileManagementPolicy(libraryID:$libraryID){ libraryID tagWritebackMode defaultCollisionPolicy } }`,
		map[string]any{"libraryID": "library-local"},
		"fileManagementPolicy", &pol,
	)
	if pol.TagWritebackMode != "off" || pol.DefaultCollisionPolicy != "fail" {
		t.Fatalf("default policy = %+v", pol)
	}

	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$tagWritebackMode:String,$pruneEmptyDirs:Boolean){ setFileManagementPolicy(libraryID:$libraryID, tagWritebackMode:$tagWritebackMode, pruneEmptyDirs:$pruneEmptyDirs){ libraryID tagWritebackMode pruneEmptyDirs } }`,
		map[string]any{"libraryID": "library-local", "tagWritebackMode": "off", "pruneEmptyDirs": false},
		"setFileManagementPolicy", &pol,
	)
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$tagWritebackMode:String,$pruneEmptyDirs:Boolean){ setLibraryFileManagementPolicy(libraryID:$libraryID, tagWritebackMode:$tagWritebackMode, pruneEmptyDirs:$pruneEmptyDirs){ libraryID tagWritebackMode pruneEmptyDirs } }`,
		map[string]any{"libraryID": "library-local", "tagWritebackMode": "manual-only", "pruneEmptyDirs": true},
		"setLibraryFileManagementPolicy", &pol,
	)
	if pol.TagWritebackMode != "manual-only" || !pol.PruneEmptyDirs {
		t.Fatalf("updated policy = %+v", pol)
	}
	var saved FileManagementPolicyInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!){ libraryFileManagementPolicy(libraryID:$libraryID){ libraryID tagWritebackMode defaultCollisionPolicy defaultPresetID customTemplate pruneEmptyDirs coupleSidecars } }`,
		map[string]any{"libraryID": "library-local"}, "libraryFileManagementPolicy", &saved)
	if saved.LibraryID != "library-local" || saved.TagWritebackMode != "manual-only" || !saved.PruneEmptyDirs || saved.DefaultCollisionPolicy != "fail" {
		t.Fatalf("saved policy = %+v", saved)
	}

	dest := filepath.Join(root, "destination")
	if err := os.Mkdir(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"rename", "move", "trash"} {
		t.Run(kind, func(t *testing.T) {
			vars := map[string]any{"libraryID": "library-local", "kind": kind}
			switch kind {
			case "rename":
				vars["renames"] = []map[string]string{{"path": mediaPath, "name": "new.flac"}}
			case "move":
				vars["paths"] = []string{mediaPath}
				vars["destinationFolder"] = dest
			case "trash":
				vars["paths"] = []string{mediaPath}
			}
			var preview FilePlanPreviewInfo
			execGraph(t, handler, authorizeManager,
				`query($libraryID:String!,$kind:String!,$paths:[String!],$destinationFolder:String,$renames:[FilePlanRenameInput!]){
					filePlanPreview(libraryID:$libraryID,kind:$kind,paths:$paths,destinationFolder:$destinationFolder,renames:$renames){
						planHash kind hasConflicts actions { kind oldPath newPath }
					}
				}`, vars, "filePlanPreview", &preview)
			if preview.PlanHash == "" || preview.Kind != kind || preview.HasConflicts || len(preview.Actions) != 1 ||
				preview.Actions[0].Kind != kind || preview.Actions[0].OldPath != mediaPath {
				t.Fatalf("preview = %+v", preview)
			}
		})
	}

	// 4. filePlanPreview + filePlanApply (write-tags) + recentBatches
	var plan FilePlanPreviewInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$kind:String!,$mediaIDs:[String!]){ filePlanPreview(libraryID:$libraryID, kind:$kind, mediaIDs:$mediaIDs){ planHash kind hasConflicts summary { totalActions tagWriteCount } actions { id mediaID kind oldPath tagDiffs { field oldValue newValue } } } }`,
		map[string]any{"libraryID": "library-local", "kind": "write-tags", "mediaIDs": []string{string(imported.ID)}},
		"filePlanPreview", &plan,
	)
	if plan.PlanHash == "" || plan.Summary.TagWriteCount != 1 || len(plan.Actions) != 1 {
		t.Fatalf("filePlanPreview(write-tags) = %+v", plan)
	}

	var applyRes FilePlanApplyResultInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$planHash:String!){ filePlanApply(libraryID:$libraryID, planHash:$planHash){ batchID planHash kind appliedCount reversible } }`,
		map[string]any{"libraryID": "library-local", "planHash": plan.PlanHash},
		"filePlanApply", &applyRes,
	)
	if applyRes.BatchID == "" || applyRes.AppliedCount != 1 {
		t.Fatalf("filePlanApply = %+v", applyRes)
	}

	var batches []RecentBatchInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$limit:Int){ recentBatches(libraryID:$libraryID, limit:$limit){ batchID kind affected reversible } }`,
		map[string]any{"libraryID": "library-local", "limit": 10},
		"recentBatches", &batches,
	)
	if len(batches) == 0 || batches[0].BatchID != applyRes.BatchID {
		t.Fatalf("recentBatches = %+v, want head %q", batches, applyRes.BatchID)
	}

	// 5. parseFilenamesPreview + parseFilenamesApply
	var parsePreview ParseFilenamesPreviewInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!,$mediaIDs:[String!]!,$mask:String!){ parseFilenamesPreview(libraryID:$libraryID, mediaIDs:$mediaIDs, mask:$mask){ matchedCount unmatchedCount rows { mediaID matched fields { field value } } } }`,
		map[string]any{"libraryID": "library-local", "mediaIDs": []string{string(imported.ID)}, "mask": "{artist} - {year} - {title}"},
		"parseFilenamesPreview", &parsePreview,
	)
	if parsePreview.MatchedCount != 1 || len(parsePreview.Rows[0].Fields) != 3 {
		t.Fatalf("parseFilenamesPreview = %+v", parsePreview)
	}

	var parseApply ParseFilenamesApplyResultInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$mediaIDs:[String!]!,$mask:String!,$lockOnApply:Boolean){ parseFilenamesApply(libraryID:$libraryID, mediaIDs:$mediaIDs, mask:$mask, lockOnApply:$lockOnApply){ batchID updatedCount lockedCount } }`,
		map[string]any{"libraryID": "library-local", "mediaIDs": []string{string(imported.ID)}, "mask": "{artist} - {year} - {title}", "lockOnApply": true},
		"parseFilenamesApply", &parseApply,
	)
	if parseApply.BatchID == "" || parseApply.UpdatedCount != 1 || parseApply.LockedCount != 3 {
		t.Fatalf("parseFilenamesApply = %+v", parseApply)
	}

	// 6. auditLibraryDiskHygiene
	var audit DiskHygieneAuditInfo
	execGraph(t, handler, authorizeManager,
		`query($libraryID:String!){ auditLibraryDiskHygiene(libraryID:$libraryID){ libraryID auditedAt findings { path category message } } }`,
		map[string]any{"libraryID": "library-local"},
		"auditLibraryDiskHygiene", &audit,
	)
	if audit.LibraryID != "library-local" || audit.AuditedAt == "" {
		t.Fatalf("auditLibraryDiskHygiene = %+v", audit)
	}

	// 7. An on-edit policy writes a catalog edit to disk without a plan review.
	var onEdit FileManagementPolicyInfo
	execGraph(t, handler, authorizeManager,
		`mutation($libraryID:String!,$tagWritebackMode:String){ setFileManagementPolicy(libraryID:$libraryID, tagWritebackMode:$tagWritebackMode){ tagWritebackMode } }`,
		map[string]any{"libraryID": "library-local", "tagWritebackMode": "on-edit"},
		"setFileManagementPolicy", &onEdit,
	)
	var edited MediaMetadataInfo
	execGraph(t, handler, authorizeManager,
		`mutation($mediaID:String!,$title:String){ editMediaMetadata(mediaID:$mediaID, title:$title){ title } }`,
		map[string]any{"mediaID": string(imported.ID), "title": "Edited Title"},
		"editMediaMetadata", &edited,
	)
	current, err := st.Media(ctx, imported.ID, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".flac" {
			continue
		}
		tags, _, err := tagwrite.ReadTags(files, entry.Name())
		if err != nil || len(tags["TITLE"]) != 1 || tags["TITLE"][0] != "Edited Title" {
			t.Fatalf("%s (%s) after on-edit: tags=%v err=%v", entry.Name(), current.ID, tags, err)
		}

		// 8. A tag read back is stored in the type the plugin declares.
		if _, err := tagwrite.WriteTags(ctx, tagwrite.TagWriteRequest{
			Root: files, RelPath: entry.Name(), Tags: map[string][]string{"TAKE": {"4/9"}},
		}); err != nil {
			t.Fatal(err)
		}
		var plan FilePlanPreviewInfo
		execGraph(t, handler, authorizeManager,
			`query($libraryID:String!,$kind:String!){ filePlanPreview(libraryID:$libraryID, kind:$kind){ planHash } }`,
			map[string]any{"libraryID": "library-local", "kind": "tag-readback"}, "filePlanPreview", &plan)
		var applied FilePlanApplyResultInfo
		execGraph(t, handler, authorizeManager,
			`mutation($libraryID:String!,$planHash:String!){ filePlanApply(libraryID:$libraryID, planHash:$planHash){ batchID appliedCount } }`,
			map[string]any{"libraryID": "library-local", "planHash": plan.PlanHash}, "filePlanApply", &applied)
		fields, err := st.MediaFields(ctx, current.ID, store.LibraryFilter{AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		want := store.MediaField{Name: "take", Type: store.EntityFieldNumber, Number: 4}
		if !slices.Contains(fields, want) {
			t.Fatalf("fields after the read-back = %+v, want %+v among them", fields, want)
		}

		// 9. Undoing a bulk edit restores the tags it wrote.
		title := func() []string {
			t.Helper()
			tags, _, err := tagwrite.ReadTags(files, entry.Name())
			if err != nil {
				t.Fatal(err)
			}
			return tags["TITLE"]
		}
		bulkEdit := func(value string) BatchResultInfo {
			t.Helper()
			var batch BatchResultInfo
			execGraph(t, handler, authorizeManager,
				`mutation($mediaIDs:[String!]!,$fields:[MediaFieldInput!]!){ bulkEditApply(mediaIDs:$mediaIDs, fields:$fields){ batchID affected } }`,
				map[string]any{"mediaIDs": []string{string(current.ID)}, "fields": []map[string]any{{"name": "title", "type": "text", "value": value}}},
				"bulkEditApply", &batch)
			if got := title(); !slices.Equal(got, []string{value}) {
				t.Fatalf("TITLE after the bulk edit = %v, want %q", got, value)
			}
			return batch
		}
		undo := func(batchID string) (undone BatchResultInfo) {
			t.Helper()
			execGraph(t, handler, authorizeManager,
				`mutation($batchID:String!){ undoBatch(batchID:$batchID){ batchID affected notRestored { path reason } } }`,
				map[string]any{"batchID": batchID}, "undoBatch", &undone)
			return undone
		}
		before := title()
		if undone := undo(bulkEdit("New Artist").BatchID); undone.Affected != 1 || len(undone.NotRestored) != 0 || !slices.Equal(title(), before) {
			t.Fatalf("undo = %+v, TITLE = %v, want %v", undone, title(), before)
		}
		// A later edit keeps its value and its tags, and the undo names both.
		first := bulkEdit("First")
		bulkEdit("Second")
		undone := undo(first.BatchID)
		if fields, err = st.MediaFields(ctx, current.ID, store.LibraryFilter{AllLibraries: true}); err != nil {
			t.Fatal(err)
		}
		second := store.MediaField{Name: "title", Type: store.EntityFieldText, Text: "Second"}
		if len(undone.NotRestored) != 2 || !slices.Contains(fields, second) || !slices.Equal(title(), []string{"Second"}) {
			t.Fatalf("out of order undo = %+v, fields = %+v, TITLE = %v", undone, fields, title())
		}

		// The edited field would hide the title a filename gives.
		if err := st.SetMediaFields(ctx, current.ID, slices.DeleteFunc(fields, func(f store.MediaField) bool { return f == second })); err != nil {
			t.Fatal(err)
		}

		// 10. So does undoing titles taken from filenames.
		unlockTitle := func() {
			t.Helper()
			if _, err := st.SetMediaFieldLock(ctx, current.ID, "title", false, store.LibraryFilter{Revealed: true, AllLibraries: true}); err != nil {
				t.Fatal(err)
			}
		}
		unlockTitle()
		var parsed ParseFilenamesApplyResultInfo
		execGraph(t, handler, authorizeManager,
			`mutation($libraryID:String!,$mediaIDs:[String!]!,$mask:String!){ parseFilenamesApply(libraryID:$libraryID, mediaIDs:$mediaIDs, mask:$mask){ batchID updatedCount } }`,
			map[string]any{"libraryID": "library-local", "mediaIDs": []string{string(current.ID)}, "mask": "{title}"}, "parseFilenamesApply", &parsed)
		if slices.Equal(title(), []string{"Second"}) {
			t.Fatalf("parsing the filename left TITLE = %v", title())
		}
		if undone := undo(parsed.BatchID); len(undone.NotRestored) != 0 || !slices.Equal(title(), []string{"Second"}) {
			t.Fatalf("undo = %+v, TITLE = %v, want Second", undone, title())
		}

		// 11. Only the items the mask changed are written: none that it does not
		// match, and those of the whole library when the request names none.
		drifted := "Drifted"
		if err := st.UpdateMediaMetadata(ctx, current.ID, store.MediaMetadata{Title: &drifted}); err != nil {
			t.Fatal(err)
		}
		parse := func(mask string, mediaIDs []string) {
			t.Helper()
			var got ParseFilenamesApplyResultInfo
			execGraph(t, handler, authorizeManager,
				`mutation($libraryID:String!,$mediaIDs:[String!]!,$mask:String!){ parseFilenamesApply(libraryID:$libraryID, mediaIDs:$mediaIDs, mask:$mask){ batchID updatedCount } }`,
				map[string]any{"libraryID": "library-local", "mediaIDs": mediaIDs, "mask": mask}, "parseFilenamesApply", &got)
		}
		parse("{artist} ~~ {title}", []string{string(current.ID)})
		if !slices.Equal(title(), []string{"Second"}) {
			t.Fatalf("a mask that matches nothing wrote TITLE = %v", title())
		}
		unlockTitle()
		parse("{title}", []string{})
		if slices.Equal(title(), []string{"Second"}) {
			t.Fatal("parsing the whole library wrote no file")
		}
		return
	}
	t.Fatalf("no media file left in %v", entries)
}
