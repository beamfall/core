package mediahttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// catalogPrimary catalogs path as media-alpha's primary file, gives its Library
// a root elsewhere so the file lies outside every Library root, and returns a
// fetch of the direct route plus the file's recorded last sighting.
func catalogPrimary(t *testing.T, path string) (*Handler, func() *httptest.ResponseRecorder, store.LibraryID, time.Time) {
	t.Helper()
	ctx := context.Background()
	handler, token := newTestHandler(t, "session-default", "media-alpha")
	if err := handler.store.SetPrimaryMediaFile(ctx, "media-alpha", path); err != nil {
		t.Fatal(err)
	}
	filter := store.LibraryFilter{AllLibraries: true, Revealed: true}
	media, err := handler.store.Media(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.store.SetLibraryRoots(ctx, media.LibraryID, []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	file, err := handler.store.PrimaryMediaFile(ctx, "media-alpha", filter)
	if err != nil {
		t.Fatal(err)
	}
	if file.LastSeenAt.IsZero() {
		t.Fatal("cataloged primary has no last sighting")
	}
	fetch := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
		return rec
	}
	return handler, fetch, media.LibraryID, file.LastSeenAt
}

// waitPast returns once the wall clock is clearly past at, so a link made next
// carries a change time after it even on a filesystem whose timestamps come from
// a coarse kernel clock.
func waitPast(at time.Time) {
	for time.Now().Before(at.Add(25 * time.Millisecond)) {
		time.Sleep(time.Millisecond)
	}
}

func writeMediaFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestDirectRefusesAPrimaryWhoseDirectoryIsSwappedForALink proves CORE-3652: a
// directory on the primary file's catalog path replaced by a link to a
// directory outside the Library, holding a file of the same name, yields 404
// and none of the outside bytes, whether the link is made in place or made
// earlier and renamed into place.
func TestDirectRefusesAPrimaryWhoseDirectoryIsSwappedForALink(t *testing.T) {
	for _, renamed := range []bool{false, true} {
		name := "link made in place"
		if renamed {
			name = "older link renamed into place"
		}
		t.Run(name, func(t *testing.T) {
			library := t.TempDir()
			dir := filepath.Join(library, "title")
			outside := t.TempDir()
			writeMediaFile(t, filepath.Join(outside, "media.bin"), "outside bytes")
			staged := filepath.Join(library, "staged")
			if renamed {
				if err := os.Symlink(outside, staged); err != nil {
					t.Fatal(err)
				}
				info, err := os.Lstat(staged)
				if err != nil {
					t.Fatal(err)
				}
				changed, ok := linkChangedAt(info)
				if !ok {
					t.Skip("platform reports no link change time")
				}
				waitPast(changed)
			}
			writeMediaFile(t, filepath.Join(dir, "media.bin"), "library bytes")
			_, fetch, _, seenAt := catalogPrimary(t, filepath.Join(dir, "media.bin"))
			if rec := fetch(); rec.Code != http.StatusOK || rec.Body.String() != "library bytes" {
				t.Fatalf("primary before the swap = %d %q, want the library bytes", rec.Code, rec.Body.String())
			}
			waitPast(seenAt)
			if err := os.Rename(dir, filepath.Join(library, "moved")); err != nil {
				t.Fatal(err)
			}
			if renamed {
				if err := os.Rename(staged, dir); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(outside, dir); err != nil {
				t.Fatal(err)
			}
			if rec := fetch(); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "outside") {
				t.Fatalf("primary through a swapped directory = %d %q, want 404 without bytes", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestDirectServesAPromotedProxyArchiveFileOutsideTheLibraryRoots keeps a file
// the server promoted into DataDir/proxy-archive serving although no Library
// root contains it, here with the data directory itself reached through a link
// that predates the file.
func TestDirectServesAPromotedProxyArchiveFileOutsideTheLibraryRoots(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	if err := os.Mkdir(filepath.Join(base, "volume"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("volume", dataDir); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if changed, ok := linkChangedAt(info); ok {
		waitPast(changed)
	}
	path := filepath.Join(dataDir, "proxy-archive", "feed-1", "item.bin")
	writeMediaFile(t, path, "archived bytes")
	_, fetch, _, _ := catalogPrimary(t, path)
	if rec := fetch(); rec.Code != http.StatusOK || rec.Body.String() != "archived bytes" {
		t.Fatalf("promoted proxy-archive primary = %d %q, want the archived bytes", rec.Code, rec.Body.String())
	}
}

// TestDirectServesARemovedSubscriptionsRetainedDownload keeps a download a
// Subscription left in its external folder serving after the Subscription is
// removed: the file stays cataloged, and nothing about its directory changed.
func TestDirectServesARemovedSubscriptionsRetainedDownload(t *testing.T) {
	ctx := context.Background()
	feedRoot := t.TempDir()
	path := filepath.Join(feedRoot, "Show", "episode.bin")
	writeMediaFile(t, path, "feed bytes")
	handler, fetch, libraryID, _ := catalogPrimary(t, path)
	subscription, err := handler.store.AddSubscription(ctx, store.Subscription{LibraryID: libraryID, FeedURL: "https://feeds.example.test/show.xml", Root: feedRoot}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if rec := fetch(); rec.Code != http.StatusOK || rec.Body.String() != "feed bytes" {
		t.Fatalf("Subscription download = %d %q, want the feed bytes", rec.Code, rec.Body.String())
	}
	if _, err := handler.store.RemoveSubscription(ctx, subscription.ID); err != nil {
		t.Fatal(err)
	}
	if rec := fetch(); rec.Code != http.StatusOK || rec.Body.String() != "feed bytes" {
		t.Fatalf("retained download after the Subscription was removed = %d %q, want the feed bytes", rec.Code, rec.Body.String())
	}
}

func TestLstatSettledDirFollowsOnlyLinksOlderThanTheSighting(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real", "nested")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	want, err := os.Stat(real)
	if err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"relative": filepath.Join("real", "nested"),
		"absolute": real,
		"dotdot":   filepath.Join("real", "nested", "..", "nested"),
		"chained":  "relative",
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(base, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("loop-b", filepath.Join(base, "loop-a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop-a", filepath.Join(base, "loop-b")); err != nil {
		t.Fatal(err)
	}
	later, earlier := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	if _, ok := linkChangedAt(mustLstat(t, filepath.Join(base, "relative"))); !ok {
		t.Skip("platform reports no link change time")
	}
	for name := range links {
		got, err := lstatSettledDir(filepath.Join(base, name), later)
		if err != nil || !os.SameFile(got, want) {
			t.Fatalf("%s link older than the sighting = %v, %v; want the real directory", name, got, err)
		}
		if _, err := lstatSettledDir(filepath.Join(base, name), earlier); !errors.Is(err, errRootScope) {
			t.Fatalf("%s link younger than the sighting = %v, want errRootScope", name, err)
		}
	}
	if _, err := lstatSettledDir(filepath.Join(base, "loop-a"), later); !errors.Is(err, errRootScope) {
		t.Fatalf("link loop = %v, want errRootScope", err)
	}
	if got, err := lstatSettledDir(real, earlier); err != nil || !os.SameFile(got, want) {
		t.Fatalf("path without links = %v, %v; want the directory whatever the sighting", got, err)
	}
	if _, err := lstatSettledDir(filepath.Join("real", "nested"), later); !errors.Is(err, errRootScope) {
		t.Fatalf("relative path = %v, want errRootScope", err)
	}
}

func mustLstat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

// TestVerifyRootSettledRefusesAHeldRootItsNameNoLongerReaches covers a swap
// racing the open: the directory os.OpenRoot holds is renamed away and another
// real directory takes its name, with no link anywhere.
func TestVerifyRootSettledRefusesAHeldRootItsNameNoLongerReaches(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "title")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	verify := verifyRootSettled(time.Now().Add(time.Hour))
	if err := verify(root, dir); err != nil {
		t.Fatalf("unchanged root = %v, want accepted", err)
	}
	if err := os.Rename(dir, dir+"-held"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := verify(root, dir); !errors.Is(err, errRootScope) {
		t.Fatalf("held root whose name now reaches another directory = %v, want errRootScope", err)
	}
}
