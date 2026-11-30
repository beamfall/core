package artwork

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// changeOnNormalize changes live scope or Library state while the upload
// normalizes, which CORE-3748 requires to happen with no lock held.
type changeOnNormalize struct {
	scalerFunc
	change func()
}

func (c changeOnNormalize) NormalizeArtwork(_ context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	c.change()
	return data, nil
}

// artworkDirSnapshot records every file under the Media's artwork directory
// with its size and modification time.
func artworkDirSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	snapshot := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		snapshot[path] = info.ModTime().String() + "/" + strconv.FormatInt(info.Size(), 10)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

// TestArtworkPinRefusesScopeChangedDuringNormalization covers CORE-3748: a
// Manager demotion, profile kind change, Reveal loss or Library encryption
// while an upload normalizes refuses the pin and leaves files and catalog
// unchanged. Normalization holds no lock, so each change completes.
func TestArtworkPinRefusesScopeChangedDuringNormalization(t *testing.T) {
	const (
		id     = store.MediaID("media-alpha")
		owner  = store.LibraryID("library-local")
		source = "beamfall-upload://sha256/changed-during-normalize"
	)
	revealRestricted := func(t *testing.T, st *store.Store) {
		if err := st.UpdateLibraryRestricted(t.Context(), owner, true); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSessionRevealed(t.Context(), "session-manager", true); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]struct {
		setup  func(t *testing.T, st *store.Store)
		change func(ctx context.Context, st *store.Store) error
	}{
		"manager demoted": {
			change: func(ctx context.Context, st *store.Store) error {
				_, err := st.SetDeviceRole(ctx, "device-mac", store.DeviceRoleViewer)
				return err
			},
		},
		"profile no longer adult": {
			setup: revealRestricted,
			change: func(ctx context.Context, st *store.Store) error {
				kind := store.ProfileManaged
				_, err := st.UpdateProfileSettings(ctx, "profile-default", store.ProfileSettings{Kind: &kind})
				return err
			},
		},
		"reveal lost": {
			setup: revealRestricted,
			change: func(ctx context.Context, st *store.Store) error {
				return st.SetSessionRevealed(ctx, "session-manager", false)
			},
		},
		"library encrypted": {
			change: func(ctx context.Context, st *store.Store) error {
				return st.SetLibraryBacking(ctx, owner, false, true)
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dataDir := storetest.MigratedDataDir(t)
			st := storetest.OpenAt(t, dataDir)
			ctx := t.Context()
			if tc.setup != nil {
				tc.setup(t, st)
			}
			changed := false
			svc := NewService(st, changeOnNormalize{change: func() {
				// A change that waits on a lock the pin holds would hang
				// here; bound it so a regression fails instead.
				done := make(chan error, 1)
				go func() { done <- tc.change(context.WithoutCancel(ctx), st) }()
				select {
				case err := <-done:
					if err != nil {
						t.Errorf("change during normalization: %v", err)
					}
					changed = true
				case <-time.After(5 * time.Second):
					t.Error("change blocked: normalization ran under a lock")
				}
			}}, dataDir)
			dir := filepath.Dir(svc.PosterPath(id))
			before := artworkDirSnapshot(t, dir)
			err := st.ApplyArtworkCandidate(ctx, store.ArtworkCandidateApply{
				WriteFilter: store.LibraryFilter{AllLibraries: true, Revealed: true}.
					WithWriteScope("profile-default", "session-manager", store.LibraryWriteManager),
				MediaID: id, Slot: SlotPoster, SourceURL: source,
				Activity: store.ActivityEntry{LibraryID: owner},
				WithPublication: func(ctx context.Context, apply func(store.ArtworkFilePublication) error) error {
					return svc.WithArtworkPublication(ctx, id, owner, SlotPoster, source, []byte("changed"), true, apply)
				},
			})
			if !changed {
				t.Fatal("the change did not complete during normalization")
			}
			if err == nil {
				t.Fatal("pin after a scope change during normalization succeeded")
			}
			if after := artworkDirSnapshot(t, dir); len(after) != len(before) {
				t.Fatalf("artwork files after refused pin = %v, want %v", after, before)
			} else {
				for path, stamp := range before {
					if after[path] != stamp {
						t.Fatalf("artwork file %s changed by refused pin", path)
					}
				}
			}
			if _, err := os.Stat(svc.PosterPath(id)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("refused pin published a poster: %v", err)
			}
			candidates, err := st.ArtworkCandidates(ctx, id, SlotPoster, store.LibraryFilter{AllLibraries: true, Revealed: true})
			if err != nil && !errors.Is(err, store.ErrArtworkProtected) {
				t.Fatal(err)
			}
			for _, candidate := range candidates {
				if candidate.SourceURL == source {
					t.Fatalf("refused pin recorded candidate %#v", candidate)
				}
			}
		})
	}
}
