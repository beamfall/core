package migrate_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/migrate"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	sdk "github.com/beamfall/plugin-sdk"
)

func member(path, name string, position int) migrate.ForeignItem {
	return migrate.ForeignItem{Path: path, CollectionMember: sdk.CollectionMember{Present: true, Name: name, Position: position}}
}

func runMemberImport(t *testing.T, st *store.Store, byUser map[string][]migrate.ForeignItem, categories []string, change func(*migrate.Payload)) store.Job {
	t.Helper()
	payload := migrate.Payload{
		Version: 1, PluginID: "filmtv", ImporterID: "plex", Categories: categories, ProfileID: "profile-default",
		SourceUserProfileIDs: map[string]string{"alice": "profile-default", "bob": "profile-default"},
	}
	if change != nil {
		change(&payload)
	}
	source := sourceUserItemsSource{fakeSource: fakeSource{categories: categories}, itemsBySourceUser: byUser}
	return enqueuePayloadAndRun(t, st, source, payload, "filmtv:plex:members", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
}

// importedCollections lists a Library's Collections as "name: title, title".
func importedCollections(t *testing.T, st *store.Store, libraryID store.LibraryID) []string {
	t.Helper()
	ctx := context.Background()
	collections, err := st.Collections(ctx, libraryID, true)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, collection := range collections {
		members, err := st.ResolveCollectionMembers(ctx, collection.ID, store.LibraryFilter{AllLibraries: true, Revealed: true})
		if err != nil {
			t.Fatal(err)
		}
		titles := make([]string, 0, len(members))
		for _, m := range members {
			media, err := st.Media(ctx, m.MediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
			if err != nil {
				t.Fatal(err)
			}
			titles = append(titles, media.Title)
		}
		out = append(out, collection.Name+": "+strings.Join(titles, ", "))
	}
	slices.Sort(out)
	return out
}

func assertCollections(t *testing.T, st *store.Store, libraryID store.LibraryID, want ...string) {
	t.Helper()
	if got := importedCollections(t, st, libraryID); !slices.Equal(got, want) {
		t.Fatalf("Collections in %s = %q, want %q", libraryID, got, want)
	}
}

func seedMembers(t *testing.T, st *store.Store, libraryID string, titles ...string) {
	t.Helper()
	for _, title := range titles {
		seedMediaInLibrary(t, st, libraryID, "/films/"+title+".mkv", "fp-member-"+title, title)
	}
}

var collectionsOnly = []string{migrate.CategoryCollections}

// CORE-5105: a source reports its library-wide collections under every source
// user. The import makes one Collection per name, in position order, and counts
// each membership once.
func TestImportCollectionMembersOncePerNameAcrossSourceUsers(t *testing.T) {
	st := storetest.Open(t)
	seedMembers(t, st, "library-local", "Alpha", "Beta", "Gamma")
	members := []migrate.ForeignItem{ // in path order, as the sources list them
		member("/films/Alpha.mkv", "Weekend", 2), member("/films/Alpha.mkv", "Favorites", 0),
		member("/films/Beta.mkv", "Weekend", 0), member("/films/Gamma.mkv", "Weekend", 1),
	}
	done := runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": members, "bob": members}, collectionsOnly, nil)
	assertCollections(t, st, "library-local", "Favorites: Alpha", "Weekend: Beta, Gamma, Alpha")
	if done.Progress.Current != 4 || done.Progress.Total != 4 || !strings.Contains(done.Progress.Message, "collections=4") {
		t.Fatalf("progress = %d of %d, %q; want 4 of 4 and collections=4", done.Progress.Current, done.Progress.Total, done.Progress.Message)
	}

	// The import is additive and repeatable: nothing changes, and an operator's
	// own reordering, renaming and additions stay.
	ctx := context.Background()
	collections, err := st.Collections(ctx, "library-local", true)
	if err != nil {
		t.Fatal(err)
	}
	runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": members, "bob": members}, collectionsOnly, nil)
	again, err := st.Collections(ctx, "library-local", true)
	if err != nil || !slices.Equal(again, collections) {
		t.Fatalf("re-import changed Collections: %+v, %v; want %+v", again, err, collections)
	}
	assertCollections(t, st, "library-local", "Favorites: Alpha", "Weekend: Beta, Gamma, Alpha")

	// A member the source gained since is added at the end.
	seedMembers(t, st, "library-local", "Delta")
	runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": append(members, member("/films/Delta.mkv", "Weekend", 0))}, collectionsOnly, nil)
	assertCollections(t, st, "library-local", "Favorites: Alpha", "Weekend: Beta, Gamma, Alpha, Delta")
}

// An unmapped source user is skipped without costing a membership a mapped
// user reports, whichever comes first; one only it reports is not imported.
func TestImportCollectionMembersSurviveUnmappedSourceUsers(t *testing.T) {
	for _, unmapped := range []string{"aaron", "zoe"} {
		t.Run(unmapped, func(t *testing.T) {
			st := storetest.Open(t)
			seedMembers(t, st, "library-local", "Alpha", "Beta")
			shared := []migrate.ForeignItem{member("/films/Alpha.mkv", "Weekend", 1), member("/films/Beta.mkv", "Weekend", 0)}
			done := runMemberImport(t, st, map[string][]migrate.ForeignItem{
				unmapped: append(slices.Clone(shared), member("/films/Alpha.mkv", "Private", 0)),
				"bob":    shared,
			}, collectionsOnly, nil)
			assertCollections(t, st, "library-local", "Weekend: Beta, Alpha")
			if done.Progress.Current != 2 || !strings.Contains(done.Progress.Message, unmapped+"=unmapped(items=3)") {
				t.Fatalf("progress = %d, %q; want 2 matched and the skipped user reported", done.Progress.Current, done.Progress.Message)
			}
		})
	}

	st := storetest.Open(t)
	seedMembers(t, st, "library-local", "Alpha")
	runMemberImport(t, st, map[string][]migrate.ForeignItem{"zoe": {member("/films/Alpha.mkv", "Weekend", 0)}}, collectionsOnly, nil)
	assertCollections(t, st, "library-local")
}

// An item that also carries watch state is applied for each user and joins the
// collection once. Two files of one title are one member.
func TestImportCollectionMembersBesideWatchState(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	id := seedMediaInLibrary(t, st, "library-local", "/films/Alpha.mkv", "fp-member-Alpha", "Alpha")
	watched := member("/films/Alpha.mkv", "Weekend", 0)
	watched.WatchState = migrate.WatchState{Present: true, Watched: true, DurationSeconds: 600, OccurredAt: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)}
	done := runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": {watched, watched}}, []string{migrate.CategoryWatchState, migrate.CategoryCollections}, nil)
	assertCollections(t, st, "library-local", "Weekend: Alpha")
	if progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", id); err != nil || !ok || !progress.Watched {
		t.Fatalf("watch state = %+v, %v, %v; want watched", progress, ok, err)
	}
	if !strings.Contains(done.Progress.Message, "collections=1") {
		t.Fatalf("message = %q, want one membership", done.Progress.Message)
	}
}

// A Collection belongs to one Library, so an unscoped run keeps a name's
// members in their own Libraries and a scoped run leaves the others unmatched.
// A member that matches nothing is reported once and does not hold back the
// rest.
func TestImportCollectionMembersPerLibrary(t *testing.T) {
	items := []migrate.ForeignItem{
		member("/films/Alpha.mkv", "Weekend", 1), member("/films/Beta.mkv", "Weekend", 0),
		member("/films/Missing.mkv", "Weekend", 2), member("/films/Other.mkv", "Weekend", 3),
	}
	byUser := map[string][]migrate.ForeignItem{"alice": items, "bob": items}
	for _, tc := range []struct {
		scope            string
		matched, archive int
	}{{"", 3, 1}, {"library-local", 2, 0}} {
		t.Run("scope "+tc.scope, func(t *testing.T) {
			st := storetest.Open(t)
			seedMembers(t, st, "library-local", "Alpha", "Beta")
			seedMembers(t, st, "library-archive", "Other")
			done := runMemberImport(t, st, byUser, collectionsOnly, func(p *migrate.Payload) { p.LibraryID = tc.scope })
			assertCollections(t, st, "library-local", "Weekend: Beta, Alpha")
			if got := importedCollections(t, st, "library-archive"); len(got) != tc.archive {
				t.Fatalf("archive Collections = %q, want %d", got, tc.archive)
			}
			if done.Progress.Current != int64(tc.matched) || done.Progress.Total != 4 {
				t.Fatalf("progress = %d of %d, want %d of 4", done.Progress.Current, done.Progress.Total, tc.matched)
			}
		})
	}
}

// A dry run reports every source row and writes no Collection.
func TestImportCollectionMembersDryRun(t *testing.T) {
	st := storetest.Open(t)
	seedMembers(t, st, "library-local", "Alpha")
	items := []migrate.ForeignItem{member("/films/Alpha.mkv", "Weekend", 0), member("/films/Missing.mkv", "Weekend", 1)}
	done := runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": items, "bob": items}, collectionsOnly, func(p *migrate.Payload) { p.DryRun = true })
	assertCollections(t, st, "library-local")
	var want []string
	for _, first := range []int{1, 3} {
		want = append(want, fmt.Sprintf("#%d=would-apply(match=file-path), #%d=skip(match=unmatched,reason=", first, first+1))
	}
	for _, part := range append(want, "collections=1") {
		if !strings.Contains(done.Progress.Message, part) {
			t.Fatalf("message = %q, want %q", done.Progress.Message, part)
		}
	}
	if done.Progress.Current != 1 || done.Progress.Total != 2 {
		t.Fatalf("progress = %d of %d, want 1 of 2", done.Progress.Current, done.Progress.Total)
	}
}

// A file a source lists twice in one collection stands at the first position
// either row states.
func TestImportCollectionMemberListedTwiceKeepsFirstPosition(t *testing.T) {
	st := storetest.Open(t)
	seedMembers(t, st, "library-local", "Alpha", "Beta")
	runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": {
		member("/films/Alpha.mkv", "Weekend", 5), member("/films/Beta.mkv", "Weekend", 1), member("/films/Alpha.mkv", "Weekend", 0),
	}}, collectionsOnly, nil)
	assertCollections(t, st, "library-local", "Weekend: Alpha, Beta")
}

// Importing again never restores a Collection from the trash, and says so.
func TestImportCollectionMembersIntoTrashedCollection(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	seedMembers(t, st, "library-local", "Alpha", "Beta")
	run := func() string {
		return runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": {
			member("/films/Alpha.mkv", "Weekend", 0), member("/films/Beta.mkv", "Favorites", 0),
		}}, collectionsOnly, nil).Progress.Message
	}
	if message := run(); strings.Contains(message, "trash") {
		t.Fatalf("first import = %q, want no word of the trash", message)
	}
	collections, err := st.Collections(ctx, "library-local", false)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(collections, func(c store.Collection) bool { return c.Name == "Weekend" })
	if i < 0 {
		t.Fatalf("Collections = %+v, want Weekend", collections)
	}
	if _, err := st.TrashCollection(ctx, collections[i].ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if message := run(); !strings.Contains(message, "; 1 collections are in the trash") {
		t.Fatalf("second import = %q, want one Collection reported in the trash", message)
	}
	visible, err := st.Collections(ctx, "library-local", false)
	if err != nil || len(visible) != len(collections)-1 {
		t.Fatalf("Collections = %+v, %v; want Weekend left in the trash", visible, err)
	}
}

// plainCipher stands in for an Encrypted Library's cipher: it only moves files.
type plainCipher struct{}

func (plainCipher) UnsealDBFile(_ context.Context, _ store.LibraryID, sealed, working string) error {
	data, err := os.ReadFile(sealed) //nolint:gosec // G304: a path the store made in the test directory.
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(working), 0o700); err != nil {
		return err
	}
	return os.WriteFile(working, data, 0o600) //nolint:gosec // G703: a path the store made in the test directory.
}

func (c plainCipher) SealDBFile(ctx context.Context, id store.LibraryID, working, sealed string) error {
	if err := c.UnsealDBFile(ctx, id, working, sealed); err != nil {
		return err
	}
	return os.Remove(working)
}

// Members in an unlocked Encrypted Library make a Collection there, beside the
// one the same name gets in another Library.
func TestImportCollectionMembersInEncryptedLibrary(t *testing.T) {
	ctx := t.Context()
	st, err := store.OpenOwner(ctx, storetest.MigratedDataDir(t), store.Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, "library-local", plainCipher{}); err != nil {
		t.Fatal(err)
	}
	seedMembers(t, st, "library-local", "Quixotic")
	seedMembers(t, st, "library-archive", "Zebrafish")
	members := []migrate.ForeignItem{member("/films/Zebrafish.mkv", "Weekend", 0), member("/films/Quixotic.mkv", "Weekend", 1)}
	for _, dryRun := range []bool{true, false} {
		done := runMemberImport(t, st, map[string][]migrate.ForeignItem{"alice": members}, collectionsOnly, func(p *migrate.Payload) { p.DryRun = dryRun })
		if done.Error != "" {
			t.Fatalf("dry run %v failed: %s", dryRun, done.Error)
		}
	}
	assertCollections(t, st, "library-archive", "Weekend: Zebrafish")
	assertCollections(t, st, "library-local", "Weekend: Quixotic")
}
