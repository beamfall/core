package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	sdk "github.com/beamfall/plugin-sdk"
)

// Every file management operation finishes while a writer waits for the store
// lock (CORE-5042). The plugin lookup used to take the read lock again, which
// never returns once a writer is queued between the two.
func TestFileManagementFinishesWithWriterWaiting(t *testing.T) {
	ctx := context.Background()
	const lib = LibraryID("library-local")
	filter := LibraryFilter{AllLibraries: true}
	now := time.Unix(1700260000, 0).UTC()
	organize := OrganizeOptions{Template: "Named/{title}.{ext}"}

	type fixture struct {
		st             *Store
		id             MediaID
		root, dir, src string
	}
	plan := func(f fixture, req FilePlanRequest) (FilePlanRequest, error) {
		req.LibraryID = lib
		preview, err := f.st.FilePlanPreview(ctx, req, nil, filter)
		req.ExpectedPlanHash = preview.PlanHash
		return req, err
	}
	for _, op := range []struct {
		name string
		run  func(f fixture) error
	}{
		{"ResolveFileUnit", func(f fixture) error {
			_, err := f.st.ResolveFileUnit(ctx, lib, f.src, nil)
			return err
		}},
		{"FilePlanPreview", func(f fixture) error {
			_, err := plan(f, FilePlanRequest{Kind: FilePlanOrganize, Organize: &organize})
			return err
		}},
		{"FilePlanApply", func(f fixture) error {
			req, err := plan(f, FilePlanRequest{Kind: FilePlanTrash, Paths: []string{f.src}})
			if err == nil {
				_, _, err = f.st.FilePlanApply(ctx, req, nil, filter, now)
			}
			return err
		}},
		{"AuditLibraryDiskHygiene", func(f fixture) error {
			_, err := f.st.AuditLibraryDiskHygiene(ctx, lib, nil, filter)
			return err
		}},
		{"OrganizePreviewWithOptions", func(f fixture) error {
			_, err := f.st.OrganizePreviewWithOptions(ctx, lib, organize, filter)
			return err
		}},
		{"OrganizeApplyWithOptions", func(f fixture) error {
			_, err := f.st.OrganizeApplyWithOptions(ctx, lib, organize, filter, now)
			return err
		}},
		{"MediaManagerItems", func(f fixture) error {
			_, err := f.st.MediaManagerItems(ctx, filter, MediaManagerItemQuery{LibraryID: lib, Filter: "duplicates"})
			return err
		}},
		{"MediaDiskTags", func(f fixture) error {
			_, err := f.st.MediaDiskTags(ctx, lib, f.id, f.src, nil, filter)
			return err
		}},
		{"PreviewManagedMediaMove", func(f fixture) error {
			_, err := f.st.PreviewManagedMediaMove(ctx, lib, []string{f.src}, lib, f.dir, filter)
			return err
		}},
		{"ExecuteManagedMediaMove", func(f fixture) error {
			_, err := f.st.ExecuteManagedMediaMove(ctx, lib, []string{f.src}, lib, f.dir, filter, now)
			return err
		}},
		{"RenameManagedPath", func(f fixture) error {
			_, err := f.st.RenameManagedPath(ctx, lib, f.src, "renamed.mp4", filter)
			return err
		}},
		{"BatchRenameManagedPaths", func(f fixture) error {
			_, err := f.st.BatchRenameManagedPaths(ctx, lib, []ManagedPathRename{{Path: f.src, Name: "renamed.mp4"}}, filter, now)
			return err
		}},
		{"MoveManagedPath", func(f fixture) error {
			_, err := f.st.MoveManagedPath(ctx, lib, f.src, f.dir, filter)
			return err
		}},
		{"DeleteManagedPath", func(f fixture) error {
			_, err := f.st.DeleteManagedPath(ctx, lib, f.src, filter, now)
			return err
		}},
	} {
		t.Run(op.name, func(t *testing.T) {
			st := openSeeded(t)
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetLibraryRoots(ctx, lib, []string{root}); err != nil {
				t.Fatal(err)
			}
			f := fixture{st: st, root: root, dir: filepath.Join(root, "dest"), src: filepath.Join(root, "in", "item.mp4")}
			if err := os.MkdirAll(f.dir, 0o750); err != nil {
				t.Fatal(err)
			}
			f.id = importFileOnDisk(t, st, lib, f.src, "Item", "oshash-lock")

			// The first lookup leaves a writer queued behind the lock the
			// operation holds, as any write would.
			lookups := 0
			st.SetFileManagementResolver(func(string) FileManagementPlugin {
				if lookups++; lookups == 1 {
					go func() {
						st.mu.Lock()
						defer st.mu.Unlock()
					}()
					for st.mu.TryRLock() {
						st.mu.RUnlock()
						time.Sleep(time.Millisecond)
					}
				}
				return FileManagementPlugin{Spec: &sdk.FileManagementSpec{StorageBacked: true}}
			})
			done := make(chan error, 1)
			go func() { done <- op.run(f) }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
				if lookups == 0 {
					t.Fatal("the operation never looked up its plugin")
				}
			case <-time.After(20 * time.Second):
				// Closing the store would wait for the same lock.
				panic("deadlock: the operation did not finish while a writer waited")
			}
		})
	}
}
