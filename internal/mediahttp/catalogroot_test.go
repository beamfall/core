package mediahttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// CORE-3652: the direct route opens a cataloged file through a descriptor on
// the trusted root that holds it, so a directory on the catalog path swapped
// for a link out of that root serves nothing, while the roots themselves (and
// links above them) stay trusted.

func directCatalogFile(t *testing.T, handler *Handler, token string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	handler.Direct(rec, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))
	return rec
}

func writeCatalogFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDirectRefusesCatalogParentSwappedForLinkOutOfRoot(t *testing.T) {
	for _, tc := range []struct {
		name    string
		swapped string // directory under the root replaced by a link
	}{
		{name: "immediate parent", swapped: filepath.Join("show", "season")},
		{name: "enclosing directory renamed", swapped: "show"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, token := newTestHandler(t, "session-default", "media-alpha")
			ctx := context.Background()
			root := t.TempDir()
			cataloged := filepath.Join(root, "show", "season", "episode.bin")
			writeCatalogFile(t, cataloged, "inside bytes")
			if err := handler.store.SetPrimaryMediaFile(ctx, "media-alpha", cataloged); err != nil {
				t.Fatal(err)
			}
			addLibraryRoot(t, handler.store, "library-local", root)

			outside := t.TempDir()
			writeCatalogFile(t, filepath.Join(outside, strings.TrimPrefix(cataloged, filepath.Join(root, tc.swapped)+string(filepath.Separator))), "outside bytes")
			swapped := filepath.Join(root, tc.swapped)
			if err := os.Rename(swapped, swapped+"-moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, swapped); err != nil {
				t.Fatal(err)
			}

			rec := directCatalogFile(t, handler, token)
			if rec.Code < http.StatusBadRequest || strings.Contains(rec.Body.String(), "outside") {
				t.Fatalf("status = %d body = %q, want a refusal with no bytes from outside the root", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestDirectRefusesEncryptedCatalogFileSwappedForLink(t *testing.T) {
	requireSymlinks(t)
	handler, token := newTestHandler(t, "session-default", "media-alpha")
	ctx := context.Background()
	if err := handler.store.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	root, outside := rootWithMember(t, "media.bin", "ciphertext fixture")
	cataloged := filepath.Join(root, "media.bin")
	if err := handler.store.SetPrimaryMediaFile(ctx, "media-alpha", cataloged); err != nil {
		t.Fatal(err)
	}
	addLibraryRoot(t, handler.store, "library-local", root)
	decryptor := &fakeEncryptedStreamingDecryptor{
		fakeEncryptedByteDecryptor: fakeEncryptedByteDecryptor{body: []byte("test plaintext")},
	}
	handler.SetEncryptedBytes(decryptor)
	rec := directCatalogFile(t, handler, token)
	if rec.Code != http.StatusOK || rec.Body.String() != "test plaintext" || decryptor.openCalls != 1 {
		t.Fatalf("initial response = %d, %q, decryptor opens = %d", rec.Code, rec.Body.String(), decryptor.openCalls)
	}

	if err := os.Remove(cataloged); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, cataloged); err != nil {
		t.Fatal(err)
	}
	rec = directCatalogFile(t, handler, token)
	if rec.Code != http.StatusNotFound || decryptor.openCalls != 1 || decryptor.calls != 0 {
		t.Fatalf("response after swap = %d, %q, decryptor opens = %d, buffered calls = %d", rec.Code, rec.Body.String(), decryptor.openCalls, decryptor.calls)
	}
}

func TestDirectServesThroughRecreatedAliasAboveRoot(t *testing.T) {
	handler, token := newTestHandler(t, "session-default", "media-alpha")
	ctx := context.Background()
	base := t.TempDir()
	realDir := filepath.Join(base, "realDir")
	alias := filepath.Join(base, "alias")
	writeCatalogFile(t, filepath.Join(realDir, "show", "episode.bin"), "original bytes")
	if err := os.Symlink(realDir, alias); err != nil {
		t.Fatal(err)
	}
	if err := handler.store.SetPrimaryMediaFile(ctx, "media-alpha", filepath.Join(alias, "show", "episode.bin")); err != nil {
		t.Fatal(err)
	}
	addLibraryRoot(t, handler.store, "library-local", alias)

	// The alias is recreated after the scan, as a boot-time mount link would be.
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, alias); err != nil {
		t.Fatal(err)
	}

	rec := directCatalogFile(t, handler, token)
	if rec.Code != http.StatusOK || rec.Body.String() != "original bytes" {
		t.Fatalf("status = %d body = %q, want 200 with the original bytes", rec.Code, rec.Body.String())
	}
}

func TestDirectServesProxyArchiveFile(t *testing.T) {
	handler, token := newTestHandler(t, "session-default", "media-alpha")
	archive := t.TempDir()
	path := filepath.Join(archive, "ab", "first-play.bin")
	writeCatalogFile(t, path, "archived bytes")
	if err := handler.store.SetPrimaryMediaFile(context.Background(), "media-alpha", path); err != nil {
		t.Fatal(err)
	}
	handler.SetProxyArchiveRoot(archive)

	rec := directCatalogFile(t, handler, token)
	if rec.Code != http.StatusOK || rec.Body.String() != "archived bytes" {
		t.Fatalf("status = %d body = %q, want 200 with the archived bytes", rec.Code, rec.Body.String())
	}
}

func TestDirectServesRetainedDownloadAfterUnsubscribe(t *testing.T) {
	handler, token := newTestHandler(t, "session-default", "media-alpha")
	ctx := context.Background()
	now := time.Unix(100, 0).UTC()
	downloads := t.TempDir()
	path := filepath.Join(downloads, "episode.mp3")
	writeCatalogFile(t, path, "downloaded bytes")
	sub, err := handler.store.AddSubscription(ctx, store.Subscription{LibraryID: "library-local", FeedURL: "https://feeds.example.com/retained.xml", Root: downloads}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.store.MarkSubscriptionEntrySeen(ctx, sub.ID, "guid-retained", "", now); err != nil {
		t.Fatal(err)
	}
	if err := handler.store.PublishSubscriptionEntry(ctx, sub.ID, "guid-retained", func() (string, error) { return path, nil }); err != nil {
		t.Fatal(err)
	}
	if err := handler.store.SetPrimaryMediaFile(ctx, "media-alpha", path); err != nil {
		t.Fatal(err)
	}
	if _, err := handler.store.RemoveSubscription(ctx, sub.ID); err != nil {
		t.Fatal(err)
	}

	rec := directCatalogFile(t, handler, token)
	if rec.Code != http.StatusOK || rec.Body.String() != "downloaded bytes" {
		t.Fatalf("status = %d body = %q, want 200 with the retained download", rec.Code, rec.Body.String())
	}
}

// A file outside every trusted root (a legacy external row with no recorded
// download root) is refused rather than opened by its own path.
func TestDirectRefusesFileOutsideEveryTrustedRoot(t *testing.T) {
	handler, token := newTestHandler(t, "session-default", "media-alpha")
	path := filepath.Join(t.TempDir(), "legacy.bin")
	writeCatalogFile(t, path, "legacy bytes")
	if err := handler.store.SetPrimaryMediaFile(context.Background(), "media-alpha", path); err != nil {
		t.Fatal(err)
	}

	rec := directCatalogFile(t, handler, token)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "legacy bytes") {
		t.Fatalf("status = %d body = %q, want 404", rec.Code, rec.Body.String())
	}
}
