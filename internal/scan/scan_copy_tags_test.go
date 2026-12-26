package scan

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	sdk "github.com/beamfall/plugin-sdk"
)

// Writing tags to one of two equal files parts them: the next scan catalogs the
// one that kept its bytes as an item of its own, whichever comes first.
func TestScanAfterATagWriteCatalogsTheUnchangedCopy(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "store", "testdata", "legacy-tags", "title.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	spec := &sdk.FileManagementSpec{StorageBacked: true, TagWriteback: &sdk.TagWritebackSpec{
		Formats:       []string{"mp4"},
		FieldMappings: []sdk.TagFieldMappingSpec{{Source: "title", FormatKeys: map[string]string{"mp4": "\u00a9nam"}, Writable: true}},
	}}
	for _, names := range [][2]string{{"a.mp4", "b.mp4"}, {"b.mp4", "a.mp4"}} {
		f := newManagedFixture(t)
		written, kept := filepath.Join(f.root, names[0]), filepath.Join(f.root, names[1])
		f.writeBytes(names[0], string(data))
		f.scan()
		f.writeBytes(names[1], string(data))
		f.scan()
		id, all, ctx := f.rowOf(written), store.LibraryFilter{AllLibraries: true}, t.Context()

		if _, err := f.st.SetLibraryFileManagementPolicy(ctx, f.req.LibraryID, store.FileManagementPolicy{TagWritebackMode: store.TagWritebackManualOnly}, all, time.Now()); err != nil {
			t.Fatal(err)
		}
		req := store.FilePlanRequest{LibraryID: f.req.LibraryID, Kind: store.FilePlanWriteTags}
		plan, err := f.st.FilePlanPreview(ctx, req, spec, all)
		if err != nil {
			t.Fatal(err)
		}
		req.ExpectedPlanHash = plan.PlanHash
		batch, _, err := f.st.FilePlanApply(ctx, req, spec, all, time.Now())
		if err != nil || batch.Affected != 1 {
			t.Fatalf("tag write = %+v, %v", batch, err)
		}

		f.scan()
		f.scan()
		if f.rowOf(written) != id {
			t.Errorf("%s left its item", names[0])
		}
		if f.rowOf(kept) == id {
			t.Errorf("%s stands for the bytes of %s", names[1], names[0])
		}
		for _, path := range []string{written, kept} {
			sample, err := store.SampleMediaFileContentChecked(ctx, path, nil)
			if err != nil {
				t.Fatal(err)
			}
			stored, err := f.st.MediaFileFingerprintInLibrary(ctx, f.req.LibraryID, path)
			if err != nil || stored.ContentFingerprint != sample {
				t.Errorf("%s is cataloged as %s, holds %s (%v)", path, stored.ContentFingerprint, sample, err)
			}
		}
	}
}

// A tagged file whose untouched copy is still there comes back from the trash as
// the item it was, whichever way it returns and whether or not a scan ran since.
// So does one whose bytes were replaced outside the server.
func TestTaggedFileWithACopyReturnsFromTheTrash(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "store", "testdata", "legacy-tags", "title.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	spec := &sdk.FileManagementSpec{StorageBacked: true, TagWriteback: &sdk.TagWritebackSpec{
		Formats:       []string{"mp4"},
		FieldMappings: []sdk.TagFieldMappingSpec{{Source: "title", FormatKeys: map[string]string{"mp4": "\u00a9nam"}, Writable: true}},
	}}
	all := store.LibraryFilter{AllLibraries: true}
	for name, tt := range map[string]struct{ rescan, plan, replaced bool }{
		"restore":                  {},
		"undo a plan":              {plan: true},
		"restore after a scan":     {rescan: true},
		"undo a plan after a scan": {rescan: true, plan: true},
		"replaced by hand":         {replaced: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, ctx := newManagedFixture(t), t.Context()
			tagged, copied := filepath.Join(f.root, "a.mp4"), filepath.Join(f.root, "b.mp4")
			f.writeBytes("a.mp4", string(data))
			f.scan()
			f.writeBytes("b.mp4", string(data))
			f.scan()
			id := f.rowOf(tagged)
			if _, err := f.st.SetLibraryFileManagementPolicy(ctx, f.req.LibraryID, store.FileManagementPolicy{TagWritebackMode: store.TagWritebackManualOnly}, all, time.Now()); err != nil {
				t.Fatal(err)
			}
			run := func(req store.FilePlanRequest) store.BulkOpBatch {
				t.Helper()
				req.LibraryID = f.req.LibraryID
				plan, err := f.st.FilePlanPreview(ctx, req, spec, all)
				if err != nil {
					t.Fatal(err)
				}
				req.ExpectedPlanHash = plan.PlanHash
				batch, _, err := f.st.FilePlanApply(ctx, req, spec, all, time.Now())
				if err != nil || batch.Affected != 1 {
					t.Fatalf("%s = %+v, %v", req.Kind, batch, err)
				}
				return batch
			}
			if tt.replaced {
				f.writeBytes("a.mp4", string(data)+"more")
			} else {
				run(store.FilePlanRequest{Kind: store.FilePlanWriteTags, MediaIDs: []store.MediaID{id}})
			}
			if tt.rescan || tt.replaced {
				f.scan()
			}
			if tt.plan {
				batch := run(store.FilePlanRequest{Kind: store.FilePlanTrash, Paths: []string{tagged}})
				if _, err := f.st.UndoBatch(ctx, batch.ID, all, time.Now()); err != nil {
					t.Fatal(err)
				}
			} else {
				trash, err := f.st.DeleteManagedPath(ctx, f.req.LibraryID, tagged, all, time.Now())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.st.RestoreManagedPath(ctx, f.req.LibraryID, trash.TrashID, all, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if _, err := os.Stat(tagged); err != nil {
					t.Fatal(err)
				}
				if got := f.rowOf(tagged); got != id {
					t.Fatalf("the file returned as %s, want %s", got, id)
				}
				sample, err := store.SampleMediaFileContentChecked(ctx, tagged, nil)
				if err != nil {
					t.Fatal(err)
				}
				if stored, err := f.st.MediaFileFingerprintInLibrary(ctx, f.req.LibraryID, tagged); err != nil || stored.ContentFingerprint != sample {
					t.Fatalf("the file is cataloged as %s, holds %s (%v)", stored.ContentFingerprint, sample, err)
				}
				f.scan()
			}
			if got := f.rowOf(copied); got == id {
				t.Error("the copy stands for the tagged file")
			}
		})
	}
}

// A file whose bytes changed can move before the next scan. A copy of the bytes
// it had is then still an item of its own, and the file still returns from the
// trash as the item it was.
func TestChangedFileMovesApartFromItsCopy(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "store", "testdata", "legacy-tags", "title.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	spec := &sdk.FileManagementSpec{StorageBacked: true, TagWriteback: &sdk.TagWritebackSpec{
		Formats:       []string{"mp4"},
		FieldMappings: []sdk.TagFieldMappingSpec{{Source: "title", FormatKeys: map[string]string{"mp4": "\u00a9nam"}, Writable: true}},
	}}
	all := store.LibraryFilter{AllLibraries: true}
	type fixture struct {
		*driveFixture
		run func(req store.FilePlanRequest) store.BulkOpBatch
	}
	undo := func(f fixture, batch store.BulkOpBatch) {
		f.t.Helper()
		if undone, err := f.st.UndoBatch(f.t.Context(), batch.ID, all, time.Now()); err != nil || len(undone.NotRestored) != 0 {
			f.t.Fatalf("undo = %+v, %v", undone, err)
		}
	}
	rename := func(f fixture) store.BulkOpBatch {
		return f.run(store.FilePlanRequest{Kind: store.FilePlanRename, Renames: []store.ManagedPathRename{{Path: f.path("Sub/a.mp4"), Name: "c.mp4"}}})
	}
	moveFolder := func(f fixture) store.BulkOpBatch {
		return f.run(store.FilePlanRequest{Kind: store.FilePlanMove, Paths: []string{f.path("Sub")}, DestinationFolder: f.path("Dest")})
	}
	// Each names the file as it changes, and then moves it to a new name.
	for name, moves := range map[string]struct {
		before func(f fixture) (name string, batch store.BulkOpBatch)
		move   func(f fixture, batch store.BulkOpBatch) string
	}{
		"rename": {move: func(f fixture, _ store.BulkOpBatch) string {
			if _, err := f.st.RenameManagedPath(f.t.Context(), f.req.LibraryID, f.path("Sub/a.mp4"), "c.mp4", all); err != nil {
				f.t.Fatal(err)
			}
			return "Sub/c.mp4"
		}},
		"rename plan": {move: func(f fixture, _ store.BulkOpBatch) string {
			rename(f)
			return "Sub/c.mp4"
		}},
		"rename and undo": {move: func(f fixture, _ store.BulkOpBatch) string {
			undo(f, rename(f))
			return "Sub/a.mp4"
		}},
		"undo of a rename": {
			before: func(f fixture) (string, store.BulkOpBatch) { return "Sub/c.mp4", rename(f) },
			move: func(f fixture, batch store.BulkOpBatch) string {
				undo(f, batch)
				return "Sub/a.mp4"
			},
		},
		"organize": {move: func(f fixture, _ store.BulkOpBatch) string {
			f.run(store.FilePlanRequest{Kind: store.FilePlanOrganize, Paths: []string{f.path("Sub/a.mp4")},
				Organize: &store.OrganizeOptions{Template: "New/item.{ext}", CollisionPolicy: store.OrganizeCollisionFail}})
			return "New/item.mp4"
		}},
		"folder move": {move: func(f fixture, _ store.BulkOpBatch) string {
			if _, err := f.st.MoveManagedPath(f.t.Context(), f.req.LibraryID, f.path("Sub"), f.path("Dest"), all); err != nil {
				f.t.Fatal(err)
			}
			return "Dest/Sub/a.mp4"
		}},
		"folder move plan": {move: func(f fixture, _ store.BulkOpBatch) string {
			moveFolder(f)
			return "Dest/Sub/a.mp4"
		}},
		"undo of a folder move": {
			before: func(f fixture) (string, store.BulkOpBatch) { return "Dest/Sub/a.mp4", moveFolder(f) },
			move: func(f fixture, batch store.BulkOpBatch) string {
				undo(f, batch)
				return "Sub/a.mp4"
			},
		},
	} {
		for changed, tagged := range map[string]bool{"tagged": true, "replaced": false} {
			for when, scanned := range map[string]bool{"trashed after a scan": true, "trashed at once": false} {
				t.Run(name+"/"+changed+"/"+when, func(t *testing.T) {
					var logs bytes.Buffer
					prev := slog.Default()
					slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
					defer slog.SetDefault(prev)
					f, ctx := fixture{driveFixture: newManagedFixture(t)}, t.Context()
					f.run = func(req store.FilePlanRequest) store.BulkOpBatch {
						t.Helper()
						req.LibraryID = f.req.LibraryID
						plan, err := f.st.FilePlanPreview(ctx, req, spec, all)
						if err != nil {
							t.Fatal(err)
						}
						req.ExpectedPlanHash = plan.PlanHash
						batch, _, err := f.st.FilePlanApply(ctx, req, spec, all, time.Now())
						if err != nil || batch.Affected != 1 {
							t.Fatalf("%s = %+v, %v", req.Kind, batch, err)
						}
						return batch
					}
					if _, err := f.st.SetLibraryFileManagementPolicy(ctx, f.req.LibraryID, store.FileManagementPolicy{TagWritebackMode: store.TagWritebackManualOnly}, all, time.Now()); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(f.path("Dest"), 0o700); err != nil {
						t.Fatal(err)
					}
					f.writeBytes("Sub/a.mp4", string(data))
					f.scan()
					id := f.rowOf(f.path("Sub/a.mp4"))
					file, batch := "Sub/a.mp4", store.BulkOpBatch{}
					if moves.before != nil {
						file, batch = moves.before(f)
					}
					if tagged {
						f.writeBytes("b.mp4", string(data))
						f.scan()
						f.run(store.FilePlanRequest{Kind: store.FilePlanWriteTags, MediaIDs: []store.MediaID{id}})
					} else {
						f.writeBytes(file, string(data)+"more")
						f.scan()
					}
					moved := f.path(moves.move(f, batch))
					if !tagged {
						f.writeBytes("b.mp4", string(data))
					}
					check := func() {
						t.Helper()
						for range 2 {
							f.scan()
						}
						if got := f.rowOf(moved); got != id {
							t.Errorf("the moved file is %s, want %s", got, id)
						}
						if got := f.rowOf(f.path("b.mp4")); got == id {
							t.Error("the copy stands for the moved file")
						}
						if strings.Contains(logs.String(), "constraint") {
							t.Errorf("a scan failed:\n%s", logs.String())
						}
					}
					if scanned {
						check()
					}
					trash, err := f.st.DeleteManagedPath(ctx, f.req.LibraryID, moved, all, time.Now())
					if err != nil {
						t.Fatal(err)
					}
					if _, err := f.st.RestoreManagedPath(ctx, f.req.LibraryID, trash.TrashID, all, time.Now()); err != nil {
						t.Fatal(err)
					}
					if got := f.rowOf(moved); got != id {
						t.Errorf("the file returned as %s, want %s", got, id)
					}
					check()
				})
			}
		}
	}
}
