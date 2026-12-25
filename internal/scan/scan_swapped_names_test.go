package scan

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestScanFollowsFilesThatTradeNames: files that swap or shift names in one go
// each keep their Media after a single scan. A path that still exists but holds
// other bytes now is not a copy of what it held before.
func TestScanFollowsFilesThatTradeNames(t *testing.T) {
	for _, test := range []struct {
		name   string
		moves  map[string]string
		edited string
	}{
		{"swap", map[string]string{"one": "two", "two": "one"}, ""},
		{"swap after editing the first", map[string]string{"one": "two", "two": "one"}, "one"},
		{"swap after editing the second", map[string]string{"one": "two", "two": "one"}, "two"},
		{"shift down", map[string]string{"two": "one", "three": "two"}, ""},
		{"shift down after an edit", map[string]string{"two": "one", "three": "two"}, "two"},
		{"rotate", map[string]string{"one": "two", "two": "three", "three": "one"}, ""},
		{"rotate after an edit", map[string]string{"one": "two", "two": "three", "three": "one"}, "one"},
	} {
		for _, workers := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/workers=%d", test.name, workers), func(t *testing.T) {
				root := t.TempDir()
				st := storetest.Open(t)
				libraryID, identifier := imageRuleLibrary(t, st, nil)
				if err := st.SetLibraryRoots(t.Context(), libraryID, []string{root}); err != nil {
					t.Fatal(err)
				}
				path := func(name string) string { return filepath.Join(root, "Show", name+".mp4") }
				want := map[string]store.MediaID{}
				for _, name := range []string{"one", "two", "three"} {
					writeScanFile(t, root, "Show/"+name+".mp4", []byte("the bytes of episode "+name))
				}
				scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
				// An edited file's Media no longer follows from its bytes.
				if test.edited != "" {
					writeScanFile(t, root, "Show/"+test.edited+".mp4", []byte("the edited bytes of episode "+test.edited))
					scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
				}
				for _, name := range []string{"one", "two", "three"} {
					if to, ok := test.moves[name]; ok {
						want[to] = liveMediaAt(t, st, libraryID, path(name))
					}
				}
				for from := range test.moves {
					if err := os.Rename(path(from), path(from)+".moving"); err != nil {
						t.Fatal(err)
					}
				}
				for from, to := range test.moves {
					if err := os.Rename(path(from)+".moving", path(to)); err != nil {
						t.Fatal(err)
					}
				}
				scanImageRuleLibrary(t, st, identifier, libraryID, root, workers)
				for name, media := range want {
					if got := liveMediaAt(t, st, libraryID, path(name)); media == "" || got != media {
						t.Errorf("%s backs Media %q, want %q", name, got, media)
					}
				}
			})
		}
	}
}

// TestScanCatalogsOriginalBytesThatReturn: an edited file keeps the Media its
// first bytes minted. When a copy of those bytes was catalogued, removed and
// later comes back at a new path, it is a Media of its own.
func TestScanCatalogsOriginalBytesThatReturn(t *testing.T) {
	root := t.TempDir()
	st := storetest.Open(t)
	libraryID, identifier := imageRuleLibrary(t, st, nil)
	if err := st.SetLibraryRoots(t.Context(), libraryID, []string{root}); err != nil {
		t.Fatal(err)
	}
	original := []byte("the original bytes")
	// Files that stay, so the missing pass runs once a file goes.
	for i := range 4 {
		writeScanFile(t, root, fmt.Sprintf("Other/keep%d.mp4", i), fmt.Appendf(nil, "a file that stays %d", i))
	}
	film := writeScanFile(t, root, "Films/film.mp4", original)
	scanImageRuleLibrary(t, st, identifier, libraryID, root, 1)
	media := liveMediaAt(t, st, libraryID, film)

	writeScanFile(t, root, "Films/film.mp4", []byte("the edited bytes, longer"))
	backup := writeScanFile(t, root, "Backup/film.mp4", original)
	scanImageRuleLibrary(t, st, identifier, libraryID, root, 1)
	if err := os.Remove(backup); err != nil {
		t.Fatal(err)
	}
	scanImageRuleLibrary(t, st, identifier, libraryID, root, 1)

	returned := writeScanFile(t, root, "Returned/film.mp4", original)
	scanImageRuleLibrary(t, st, identifier, libraryID, root, 1)
	if got := liveMediaAt(t, st, libraryID, film); got != media {
		t.Errorf("edited film backs Media %q, want %q", got, media)
	}
	if got := liveMediaAt(t, st, libraryID, returned); got == "" || got == media {
		t.Errorf("returned original backs Media %q, want one of its own", got)
	}
}

// TestScanFollowsSwappedNamesInAnEncryptedLibrary: an Encrypted Library mints
// random Media IDs, so a swapped file it lost could never get its own back.
func TestScanFollowsSwappedNamesInAnEncryptedLibrary(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	libraryID, identifier := imageRuleLibrary(t, st, nil)
	if err := st.SetLibraryBacking(ctx, libraryID, false, true); err != nil {
		t.Fatal(err)
	}
	cipher := scanCatalogCipher{libencrypt.NewManagerWithParams(scanSecrets{}, libencrypt.TestArgon2Params)}
	if _, err := cipher.Provision(string(libraryID), libencrypt.UnsealModeAuto, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, libraryID, cipher); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	one := writeScanFile(t, root, "Show/one.mp4", []byte("the first episode"))
	two := writeScanFile(t, root, "Show/two.mp4", []byte("the second episode"))
	scanImageRuleLibrary(t, st, identifier, libraryID, root, 1)
	first, second := liveMediaAt(t, st, libraryID, one), liveMediaAt(t, st, libraryID, two)
	if first == "" || second == "" {
		t.Fatalf("files back Media %q and %q, want one each", first, second)
	}
	for _, move := range [][2]string{{one, one + ".moving"}, {two, one}, {one + ".moving", two}} {
		if err := os.Rename(move[0], move[1]); err != nil {
			t.Fatal(err)
		}
	}
	scanImageRuleLibrary(t, st, identifier, libraryID, root, 1)
	if gotOne, gotTwo := liveMediaAt(t, st, libraryID, one), liveMediaAt(t, st, libraryID, two); gotOne != second || gotTwo != first {
		t.Fatalf("after the swap Media = %q and %q, want %q and %q", gotOne, gotTwo, second, first)
	}
}
