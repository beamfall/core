package mediahttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// newManagedSubtitleFixture is the search fixture with a managed store wired.
func newManagedSubtitleFixture(t *testing.T) (*subtitleWriteFixture, *fakeSubtitleSearcher, string, store.MediaFile) {
	t.Helper()
	f, searcher := newSubtitleSearchFixture(t)
	managedRoot := filepath.Join(t.TempDir(), "managed-subtitles")
	f.handler.SetManagedSubtitles(managedRoot)
	file, err := f.store.PrimaryMediaFile(context.Background(), f.episodes[0], store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	return f, searcher, managedRoot, file
}

func downloadManaged(t *testing.T, f *subtitleWriteFixture) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	f.handler.DownloadSubtitle(rec, f.post(t, "/api/media/subtitle-download", map[string]any{
		"mediaId": f.episodes[0], "provider": "opensubtitles", "fileId": "42", "language": "de",
	}))
	var body map[string]any
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
	}
	return rec, body
}

// managedFiles lists every regular file under the managed store root.
func managedFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func activityLogged(t *testing.T, st *store.Store, action string, media store.MediaID) bool {
	t.Helper()
	entries, err := st.ActivityEntries(context.Background(), store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Action == action && e.TargetID == string(media) {
			return true
		}
	}
	return false
}

// CORE-3103 AC1: a download onto a read-only share lands in the managed store,
// the track appears at once and plays through the ingest boundary, and the
// audited removal takes the row and the stored file away.
func TestSubtitleDownloadOnReadOnlyShareFallsBackToManagedStore(t *testing.T) {
	f, _, managedRoot, file := newManagedSubtitleFixture(t)
	ctx := context.Background()
	mediaDir := filepath.Dir(file.Path)
	if err := os.Chmod(mediaDir, 0o500); err != nil { // #nosec G302 -- read-only test fixture directory.
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(mediaDir, 0o700) })                        // #nosec G302 -- restores the fixture directory.
	if probe, err := os.Create(filepath.Join(mediaDir, "probe")); err == nil { // #nosec G304 -- fixture path.
		_ = probe.Close()
		t.Skip("directory permissions are not enforced for this user")
	}

	rec, body := downloadManaged(t, f)
	if rec.Code != http.StatusOK || body["managed"] != true {
		t.Fatalf("status = %d body = %s, want 200 managed", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, "episode-one.de.srt")); !os.IsNotExist(err) {
		t.Fatalf("subtitle written beside read-only media: %v", err)
	}
	rel, _ := body["file"].(string)
	captions, err := f.store.MediaFileSidecarCaptions(ctx, f.episodes[0], file.ContentFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	var caption store.MediaFileSidecarCaption
	for _, c := range captions {
		if c.RelPath == rel {
			caption = c
		}
	}
	if !caption.Managed() || caption.Language != "de" || caption.ManagedLibraryID != "library-local" {
		t.Fatalf("managed caption %q not listed: %+v", rel, captions)
	}
	raw, _, err := f.handler.readFingerprintedCaption(ctx, file, caption, store.LibraryFilter{AllLibraries: true})
	if err != nil || string(raw) != sampleDownloadedSRT {
		t.Fatalf("managed caption read = %q, %v", raw, err)
	}
	stored := managedFiles(t, managedRoot)
	if len(stored) != 1 {
		t.Fatalf("managed store = %v, want one member", stored)
	}
	if info, err := os.Stat(stored[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("managed member mode = %v, %v; want 0600", info, err)
	}
	if !activityLogged(t, f.store, store.ActivitySubtitleDownload, f.episodes[0]) {
		t.Fatal("download not audited")
	}

	remove := httptest.NewRecorder()
	f.handler.RemoveSubtitle(remove, f.post(t, "/api/media/subtitle-remove", map[string]any{"mediaId": f.episodes[0], "file": rel}))
	if remove.Code != http.StatusOK {
		t.Fatalf("remove status = %d (%s)", remove.Code, remove.Body)
	}
	captions, err = f.store.MediaFileSidecarCaptions(ctx, f.episodes[0], file.ContentFingerprint)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range captions {
		if c.RelPath == rel {
			t.Fatalf("removed caption still listed: %+v", captions)
		}
	}
	if left := managedFiles(t, managedRoot); len(left) != 0 {
		t.Fatalf("managed store after removal = %v", left)
	}
	if !activityLogged(t, f.store, store.ActivitySubtitleRemove, f.episodes[0]) {
		t.Fatal("removal not audited")
	}
	again := httptest.NewRecorder()
	f.handler.RemoveSubtitle(again, f.post(t, "/api/media/subtitle-remove", map[string]any{"mediaId": f.episodes[0], "file": rel}))
	if again.Code != http.StatusNotFound {
		t.Fatalf("second remove status = %d, want 404", again.Code)
	}
}

// A Custodial Library's folder is Beamfall's own canonical store, so a
// download never lands there even when it is writable.
func TestSubtitleDownloadForCustodialLibraryUsesManagedStore(t *testing.T) {
	f, _, managedRoot, file := newManagedSubtitleFixture(t)
	if err := f.store.SetLibraryBacking(context.Background(), "library-local", true, false); err != nil {
		t.Fatal(err)
	}
	rec, body := downloadManaged(t, f)
	if rec.Code != http.StatusOK || body["managed"] != true {
		t.Fatalf("status = %d body = %s, want 200 managed", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(file.Path), "episode-one.de.srt")); !os.IsNotExist(err) {
		t.Fatalf("subtitle written into the Custodial Library folder: %v", err)
	}
	if got := managedFiles(t, managedRoot); len(got) != 1 {
		t.Fatalf("managed store = %v", got)
	}
}

// Without a managed store a read-only share still answers 409, as before.
func TestSubtitleDownloadOnReadOnlyShareWithoutManagedStoreConflicts(t *testing.T) {
	f, _ := newSubtitleSearchFixture(t)
	if err := f.store.SetLibraryBacking(context.Background(), "library-local", true, false); err != nil {
		t.Fatal(err)
	}
	rec, _ := downloadManaged(t, f)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

// CORE-3103 AC2: an Encrypted Library's subtitle is sealed from memory. With
// no cipher wired the download refuses; when its row cannot be recorded the
// sealed member is rolled back; nothing ever lands beside the media.
func TestSubtitleDownloadForEncryptedLibraryNeverWritesPlaintext(t *testing.T) {
	f, _, managedRoot, file := newManagedSubtitleFixture(t)
	if err := f.store.SetLibraryBacking(context.Background(), "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	rec, _ := downloadManaged(t, f)
	if rec.Code != http.StatusConflict {
		t.Fatalf("no cipher: status = %d, want 409", rec.Code)
	}
	cipher := &fakeObjectCipher{}
	f.handler.SetEncryptedBytes(cipher)
	f.handler.SetEncryptedSubtitles(nil, cipher)
	// The fixture Library has no registered encrypted plane, so recording the
	// row fails closed and the sealed member must not survive.
	rec, _ = downloadManaged(t, f)
	if rec.Code != http.StatusInternalServerError || cipher.writes.Load() != 1 {
		t.Fatalf("unregistered plane: status = %d writes = %d, want 500 after one seal", rec.Code, cipher.writes.Load())
	}
	if got := managedFiles(t, managedRoot); len(got) != 0 {
		t.Fatalf("rolled-back member left behind: %v", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(file.Path), "episode-one.de.srt")); !os.IsNotExist(err) {
		t.Fatalf("subtitle written beside Encrypted media: %v", err)
	}
}

func TestManagedSubtitleEncryptedMemberHoldsNoPlaintext(t *testing.T) {
	h := &Handler{}
	h.SetManagedSubtitles(filepath.Join(t.TempDir(), "managed"))
	cipher := &fakeObjectCipher{}
	h.SetEncryptedBytes(cipher)
	h.SetEncryptedSubtitles(nil, cipher)
	name, err := h.writeManagedSubtitle("lib-enc", true, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := h.ManagedSubtitleDir("lib-enc")
	onDisk, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- test temp-dir path.
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(onDisk, []byte("Downloaded")) || !bytes.HasPrefix(onDisk, []byte(fakeObjectMagic)) {
		t.Fatalf("encrypted member on disk = %q", onDisk)
	}
	if !strings.Contains(string(onDisk), managedSubtitleObjectID(name)) {
		t.Fatal("member not bound to its managed object identity")
	}
	got, err := h.readManagedSubtitle("lib-enc", true, name, "srt")
	if err != nil || string(got) != sampleDownloadedSRT {
		t.Fatalf("decrypted read = %q, %v", got, err)
	}
	if _, err := h.readManagedSubtitle("lib-other", true, name, "srt"); err == nil {
		t.Fatal("another Library read the member")
	}
	if _, err := h.readManagedSubtitle("lib-enc", true, "../"+name, "srt"); err == nil {
		t.Fatal("an escaping name was read")
	}
}

func TestReconcileAndRewrapManagedSubtitlesDropPlaintext(t *testing.T) {
	h := &Handler{}
	h.SetManagedSubtitles(filepath.Join(t.TempDir(), "managed"))
	cipher := &fakeObjectCipher{}
	h.SetEncryptedBytes(cipher)
	h.SetEncryptedSubtitles(nil, cipher)
	sealed, err := h.writeManagedSubtitle("lib", true, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := h.writeManagedSubtitle("lib", false, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := h.ManagedSubtitleDir("lib")
	writeCacheFile(t, filepath.Join(dir, "stray.tmp"), []byte("x"))

	var rewrapped []string
	if err := h.RewrapManagedSubtitles("lib", fakeIsCiphertext, func(path, id string) error {
		rewrapped = append(rewrapped, filepath.Base(path)+"="+id)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(rewrapped) != 1 || rewrapped[0] != sealed+"="+managedSubtitleObjectID(sealed) {
		t.Fatalf("rewrapped = %v, want only the sealed member", rewrapped)
	}
	if names := dirNames(t, dir); len(names) != 2 || names[0] != sealed && names[1] != sealed {
		t.Fatalf("after rewrap = %v, want the sealed member and the stray", names)
	}
	writeCacheFile(t, filepath.Join(dir, plain), []byte(sampleDownloadedSRT))
	if err := h.ReconcileManagedSubtitles("lib", fakeIsCiphertext); err != nil {
		t.Fatal(err)
	}
	if names := dirNames(t, dir); len(names) != 1 || names[0] != sealed {
		t.Fatalf("after reconcile = %v, want only %s", names, sealed)
	}
	if err := h.ReconcileManagedSubtitles("lib-none", fakeIsCiphertext); err != nil {
		t.Fatalf("reconcile of a Library with no directory: %v", err)
	}
}

func TestValidManagedSubtitleName(t *testing.T) {
	name, err := newManagedSubtitleName()
	if err != nil || !validManagedSubtitleName(name) {
		t.Fatalf("generated name %q invalid (%v)", name, err)
	}
	for _, bad := range []string{"", ".srt", "x.srt", strings.ToUpper(name), name + ".tmp", "../" + name, strings.Repeat("a", 32) + ".vtt"} {
		if validManagedSubtitleName(bad) {
			t.Errorf("validManagedSubtitleName(%q) = true", bad)
		}
	}
	if a, b := managedSubtitleLibraryRel("a"), managedSubtitleLibraryRel("../a"); a == b || strings.ContainsAny(b, "./") {
		t.Fatalf("library rel %q / %q", a, b)
	}
}

// An Encrypted Library's search sends no file hash or size.
func TestSubtitleSearchForEncryptedLibraryOmitsFileHash(t *testing.T) {
	f, searcher := newSubtitleSearchFixture(t)
	if err := f.store.SetLibraryBacking(context.Background(), "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	f.handler.SearchSubtitles(rec, f.post(t, "/api/media/subtitle-search", map[string]any{"mediaId": f.episodes[0]}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body)
	}
	if searcher.query.OSHash != "" || searcher.query.ByteSize != 0 || searcher.query.Title == "" {
		t.Fatalf("query = %+v, want title only", searcher.query)
	}
}

func TestRemoveSubtitleRefusesUnmanagedNames(t *testing.T) {
	f, _, _, _ := newManagedSubtitleFixture(t)
	for _, file := range []string{"episode-one.en.srt", "managed/../episode-one.en.srt", "managed/x.srt", ""} {
		rec := httptest.NewRecorder()
		f.handler.RemoveSubtitle(rec, f.post(t, "/api/media/subtitle-remove", map[string]any{"mediaId": f.episodes[0], "file": file}))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("file %q: status = %d, want 404", file, rec.Code)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(mustPrimaryPath(t, f)), "episode-one.en.srt")); err != nil {
		t.Fatalf("scanned sidecar touched: %v", err)
	}
}

func mustPrimaryPath(t *testing.T, f *subtitleWriteFixture) string {
	t.Helper()
	file, err := f.store.PrimaryMediaFile(context.Background(), f.episodes[0], store.LibraryFilter{AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	return file.Path
}

func TestPurgeManagedSubtitlesRemovesOnlyThatLibrary(t *testing.T) {
	h := &Handler{}
	if err := h.PurgeManagedSubtitles(context.Background(), "lib"); err != nil {
		t.Fatalf("purge with no store: %v", err)
	}
	h.SetManagedSubtitles(filepath.Join(t.TempDir(), "managed"))
	for _, lib := range []store.LibraryID{"lib", "other"} {
		if _, err := h.writeManagedSubtitle(lib, false, []byte(sampleDownloadedSRT)); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.PurgeManagedSubtitles(context.Background(), "lib"); err != nil {
		t.Fatal(err)
	}
	gone, _ := h.ManagedSubtitleDir("lib")
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatalf("purged directory remains: %v", err)
	}
	kept, _ := h.ManagedSubtitleDir("other")
	if names := dirNames(t, kept); len(names) != 1 {
		t.Fatalf("other Library's store = %v", names)
	}
	if err := h.PurgeManagedSubtitles(context.Background(), "lib"); err != nil {
		t.Fatalf("second purge: %v", err)
	}
}

// Deleting Media cascades its sidecar rows away but not the member files; the
// sweep removes exactly the members no row names (CORE-4480).
func TestSweepManagedSubtitlesRemovesMembersOfDeletedMedia(t *testing.T) {
	f, _, managedRoot, _ := newManagedSubtitleFixture(t)
	ctx := context.Background()
	if err := f.store.SetLibraryBacking(ctx, "library-local", true, false); err != nil {
		t.Fatal(err)
	}
	if rec, body := downloadManaged(t, f); rec.Code != http.StatusOK || body["managed"] != true {
		t.Fatalf("status = %d body = %s, want 200 managed", rec.Code, rec.Body)
	}
	kept := managedFiles(t, managedRoot)
	if len(kept) != 1 {
		t.Fatalf("managed store = %v, want the one download", kept)
	}
	if err := f.handler.SweepManagedSubtitles(ctx); err != nil {
		t.Fatal(err)
	}
	if got := managedFiles(t, managedRoot); len(got) != 1 {
		t.Fatalf("sweep removed a named member: %v", got)
	}

	// A member written without a row is an orphan, and so is one whose Media
	// was purged.
	if _, err := f.handler.writeManagedSubtitle("library-local", false, []byte(sampleDownloadedSRT)); err != nil {
		t.Fatal(err)
	}
	if err := f.handler.SweepManagedSubtitles(ctx); err != nil {
		t.Fatal(err)
	}
	if got := managedFiles(t, managedRoot); len(got) != 1 || got[0] != kept[0] {
		t.Fatalf("after orphan sweep = %v, want only %v", got, kept)
	}

	if err := f.store.SetLibraryBacking(ctx, "library-local", false, false); err != nil {
		t.Fatal(err)
	}
	if err := f.store.TrashMedia(ctx, f.episodes[0], store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.PurgeTrashedMediaBefore(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := managedFiles(t, managedRoot); len(got) != 1 {
		t.Fatalf("purge alone removed the member: %v", got)
	}
	if err := f.handler.SweepManagedSubtitles(ctx); err != nil {
		t.Fatal(err)
	}
	if got := managedFiles(t, managedRoot); len(got) != 0 {
		t.Fatalf("member of purged Media remains: %v", got)
	}
}

// sealInPlace is the fake of the app's SealObjectFile: it replaces a plaintext
// member with its libencrypt object, bound to the Library and object identity.
func sealInPlace(cipher *fakeObjectCipher, libraryID store.LibraryID) func(path, objectID string) error {
	return func(path, objectID string) error {
		plain, err := os.ReadFile(path) // #nosec G304 -- test temp-dir path.
		if err != nil {
			return err
		}
		return cipher.EncryptObject(libraryID, bytes.NewReader(plain), path, encryptedClassGeneratedAsset, objectID)
	}
}

// A Library that becomes Encrypted has its plaintext managed subtitles sealed
// under its key, not deleted: the member reads back, no plaintext copy stays,
// a rerun seals nothing twice, and a member whose seal fails stays plaintext
// for the reconcile that follows to remove (CORE-4480).
func TestSealManagedSubtitlesMovesPlaintextUnderLibraryKey(t *testing.T) {
	h := &Handler{}
	h.SetManagedSubtitles(filepath.Join(t.TempDir(), "managed"))
	cipher := &fakeObjectCipher{}
	h.SetEncryptedBytes(cipher)
	h.SetEncryptedSubtitles(nil, cipher)
	const lib = store.LibraryID("lib")
	plain, err := h.writeManagedSubtitle(lib, false, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	already, err := h.writeManagedSubtitle(lib, true, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := h.ManagedSubtitleDir(lib)
	writeCacheFile(t, filepath.Join(dir, "stray.tmp"), []byte("x"))
	writes := cipher.writes.Load()

	if err := h.SealManagedSubtitles(t.Context(), lib, fakeIsCiphertext, sealInPlace(cipher, lib)); err != nil {
		t.Fatal(err)
	}
	if got := cipher.writes.Load() - writes; got != 1 {
		t.Fatalf("seal calls = %d, want only the plaintext member", got)
	}
	onDisk, err := os.ReadFile(filepath.Join(dir, plain)) // #nosec G304 -- test temp-dir path.
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(onDisk, []byte("Downloaded")) || !bytes.HasPrefix(onDisk, []byte(fakeObjectMagic)) {
		t.Fatalf("member on disk after seal = %q", onDisk)
	}
	if got, err := h.readManagedSubtitle(lib, true, plain, "srt"); err != nil || string(got) != sampleDownloadedSRT {
		t.Fatalf("resealed read = %q, %v", got, err)
	}
	if err := h.SealManagedSubtitles(t.Context(), lib, fakeIsCiphertext, func(string, string) error {
		t.Fatal("a rerun sealed an already sealed member")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.ReconcileManagedSubtitles(lib, fakeIsCiphertext); err != nil {
		t.Fatal(err)
	}
	if names := dirNames(t, dir); len(names) != 2 || !slices.Contains(names, plain) || !slices.Contains(names, already) {
		t.Fatalf("after reconcile = %v, want both sealed members and no stray", names)
	}

	// A failed seal leaves the member plaintext and reports it; the reconcile
	// then removes it, so nothing readable survives either way.
	failing, err := h.writeManagedSubtitle(lib, false, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	sealErr := errors.New("key unavailable")
	if err := h.SealManagedSubtitles(t.Context(), lib, fakeIsCiphertext, func(string, string) error { return sealErr }); !errors.Is(err, sealErr) {
		t.Fatalf("err = %v, want the seal failure", err)
	}
	if err := h.ReconcileManagedSubtitles(lib, fakeIsCiphertext); err != nil {
		t.Fatal(err)
	}
	if names := dirNames(t, dir); slices.Contains(names, failing) {
		t.Fatalf("plaintext member survived a failed seal: %v", names)
	}
}

// The sweep never deletes the plaintext member of a Library that became
// Encrypted while its rows cannot be listed: it waits for the unseal to seal
// it, and a sealed member stays too (CORE-4480).
func TestSweepManagedSubtitlesKeepsEncryptedLibraryMembersAwaitingSeal(t *testing.T) {
	ctx := context.Background()
	g, _, _, _ := newManagedSubtitleFixture(t)
	cipher := &fakeObjectCipher{}
	g.handler.SetEncryptedBytes(cipher)
	g.handler.SetEncryptedSubtitles(nil, cipher)
	plain, err := g.handler.writeManagedSubtitle("library-local", false, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := g.handler.writeManagedSubtitle("library-local", true, []byte(sampleDownloadedSRT))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.store.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	if err := g.handler.SweepManagedSubtitles(ctx); err != nil {
		t.Fatal(err)
	}
	dir, _ := g.handler.ManagedSubtitleDir("library-local")
	if names := dirNames(t, dir); len(names) != 2 || !slices.Contains(names, plain) || !slices.Contains(names, sealed) {
		t.Fatalf("after sweep = %v, want both members kept", names)
	}
}
