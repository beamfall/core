package artwork

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const sealTestLibrary = "library-enc"

func sealTestObject(objectID string) libencrypt.ObjectContext {
	return libencrypt.ObjectContext{LibraryID: sealTestLibrary, ObjectClass: libencrypt.ObjectClassGeneratedAsset, ImmutableObjectID: objectID}
}

// sealTestFile seals path in place the way libencrypt does: a same-directory
// temp file renamed over the plaintext.
func sealTestFile(t *testing.T, dek []byte, path, objectID string) error {
	t.Helper()
	plain, err := os.ReadFile(path) // #nosec G304 -- test-owned path.
	if err != nil {
		return err
	}
	var sealed bytes.Buffer
	if err := libencrypt.EncryptStreamV2(&sealed, bytes.NewReader(plain), dek, sealTestObject(objectID)); err != nil {
		return err
	}
	tmp := path + ".libenc-test.tmp"
	if err := os.WriteFile(tmp, sealed.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func openSealed(t *testing.T, dek []byte, path, objectID string) []byte {
	t.Helper()
	sealed, err := os.ReadFile(path) // #nosec G304 -- test-owned path.
	if err != nil {
		t.Fatal(err)
	}
	var plain bytes.Buffer
	if err := libencrypt.DecryptStreamV2(&plain, bytes.NewReader(sealed), dek, sealTestObject(objectID)); err != nil {
		t.Fatalf("decrypt %s as %s: %v", path, objectID, err)
	}
	return plain.Bytes()
}

func listTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, path)
			out = append(out, rel)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// TestSealMediaArtworkSealsOriginalsAndPurgesPlaintext is the at-rest
// contract of the encrypt transition (CORE-3761): slot originals and kept
// upload originals end up sealed in place under their object identities,
// a member sealed before a crash is not sealed twice, and every other member
// (buckets, shadowed legacy files, journals, markers, staging temps) is gone.
func TestSealMediaArtworkSealsOriginalsAndPurgesPlaintext(t *testing.T) {
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	const id = store.MediaID("media-alpha")
	dir := svc.mediaArtworkDir(id)
	upload := []byte("manager upload original")
	sum := sha256.Sum256(upload)
	digest := hex.EncodeToString(sum[:])
	plain := map[string][]byte{
		"poster.jpg":                            []byte("poster original"),
		"logo.png":                              []byte("logo original"),
		filepath.Join("uploads", digest+".bin"): upload,
	}
	junk := []string{
		"poster.w320.jpg",
		"logo.jpg", // legacy overlay JPEG shadowed by logo.png
		"poster.jpg.selection",
		".libenc-crash.tmp",
		filepath.Join(".artwork-selections", "poster-abc"),
		filepath.Join("uploads", "not-a-digest.bin"),
	}
	for name, body := range plain {
		mustWrite(t, filepath.Join(dir, name), body)
	}
	for _, name := range junk {
		mustWrite(t, filepath.Join(dir, name), []byte("plaintext"))
	}
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		t.Fatal(err)
	}
	objectIDs := map[string]string{
		"poster.jpg":                            EncryptedSlotObjectID(id, SlotPoster),
		"logo.png":                              EncryptedSlotObjectID(id, SlotLogo),
		filepath.Join("uploads", digest+".bin"): EncryptedUploadObjectID(id, digest),
	}
	// A crash after the poster was sealed: the retry must not seal it again.
	if err := sealTestFile(t, dek, filepath.Join(dir, "poster.jpg"), objectIDs["poster.jpg"]); err != nil {
		t.Fatal(err)
	}
	var sealedNow []string
	seal := func(path, objectID string) error {
		rel, _ := filepath.Rel(dir, path)
		if objectIDs[rel] != objectID {
			t.Fatalf("seal %s with object %q, want %q", rel, objectID, objectIDs[rel])
		}
		sealedNow = append(sealedNow, rel)
		return sealTestFile(t, dek, path, objectID)
	}
	if err := svc.SealMediaArtwork(id, libencrypt.HasObjectHeader, seal); err != nil {
		t.Fatal(err)
	}
	sort.Strings(sealedNow)
	if want := []string{"logo.png", filepath.Join("uploads", digest+".bin")}; !equalStrings(sealedNow, want) {
		t.Fatalf("sealed on retry = %v, want %v", sealedNow, want)
	}
	if err := svc.SealMediaArtwork(id, libencrypt.HasObjectHeader, seal); err != nil || len(sealedNow) != 2 {
		t.Fatalf("second seal pass = %v, sealed %v; want an idempotent no-op", err, sealedNow)
	}
	if err := svc.PurgePlaintextMediaArtwork(id, libencrypt.HasObjectHeader); err != nil {
		t.Fatal(err)
	}
	want := []string{"logo.png", "poster.jpg", filepath.Join("uploads", digest+".bin")}
	if got := listTree(t, dir); !equalStrings(got, want) {
		t.Fatalf("artwork at rest = %v, want only the sealed originals %v", got, want)
	}
	for name, body := range plain {
		if got := openSealed(t, dek, filepath.Join(dir, name), objectIDs[name]); !bytes.Equal(got, body) {
			t.Fatalf("%s decrypts to %q, want %q", name, got, body)
		}
	}

	var rewrapped []string
	if err := svc.RewrapEncryptedLibraryArtwork(context.Background(), []store.MediaFile{{MediaID: id}, {MediaID: id}}, func(path, objectID string) error {
		rel, _ := filepath.Rel(dir, path)
		if objectIDs[rel] != objectID {
			t.Fatalf("rewrap %s with object %q, want %q", rel, objectID, objectIDs[rel])
		}
		rewrapped = append(rewrapped, rel)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(rewrapped)
	if !equalStrings(rewrapped, want) {
		t.Fatalf("rewrapped = %v, want %v", rewrapped, want)
	}
}

// TestPurgePlaintextMediaArtworkWithoutSealRemovesEverything: when the unseal
// cipher cannot seal, no plaintext artwork survives the reconcile.
func TestPurgePlaintextMediaArtworkWithoutSealRemovesEverything(t *testing.T) {
	svc := NewService(storetest.Open(t), &fakeGrabber{}, t.TempDir())
	const id = store.MediaID("media-alpha")
	dir := svc.mediaArtworkDir(id)
	mustWrite(t, filepath.Join(dir, "poster.jpg"), []byte("poster"))
	mustWrite(t, filepath.Join(dir, "uploads", hex.EncodeToString(make([]byte, 32))+".bin"), []byte("upload"))
	if err := svc.PurgePlaintextMediaArtwork(id, libencrypt.HasObjectHeader); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("artwork dir after purge: %v (%v)", err, listTree(t, dir))
	}
	if err := svc.SealMediaArtwork(id, libencrypt.HasObjectHeader, func(string, string) error {
		t.Fatal("sealed a member of a missing directory")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSealAndPurgePlaintextRejectInvalidMediaID(t *testing.T) {
	svc := NewService(nil, nil, t.TempDir())
	noopCheck := func(io.Reader) (bool, error) { return false, nil }
	noopSeal := func(string, string) error { return nil }
	for _, badID := range []store.MediaID{"", ".", "..", "a/b", `a\b`, "a\x00b"} {
		if err := svc.SealMediaArtwork(badID, noopCheck, noopSeal); err == nil {
			t.Fatalf("SealMediaArtwork(%q) succeeded, want error", badID)
		}
		if err := svc.PurgePlaintextMediaArtwork(badID, noopCheck); err == nil {
			t.Fatalf("PurgePlaintextMediaArtwork(%q) succeeded, want error", badID)
		}
	}
}

func TestClearImportStagingAndDiscardUseOpenRoot(t *testing.T) {
	outside := t.TempDir()
	outsideSentinel := filepath.Join(outside, "keep.txt")
	mustWrite(t, outsideSentinel, []byte("keep"))

	svc := NewService(nil, nil, t.TempDir())
	if err := os.MkdirAll(svc.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(svc.dir, ".imports")); err != nil {
		t.Fatal(err)
	}
	if err := svc.ClearImportStaging(); err != nil {
		t.Fatalf("ClearImportStaging with symlink: %v", err)
	}
	if _, err := os.Stat(outsideSentinel); err != nil {
		t.Fatalf("ClearImportStaging followed symlink and deleted outside sentinel: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(svc.dir, ".imports")); !os.IsNotExist(err) {
		t.Fatalf(".imports symlink still present after ClearImportStaging: %v", err)
	}

	// Missing artwork root is a no-op for valid IDs, still rejects invalid IDs.
	missingSvc := NewService(nil, nil, filepath.Join(t.TempDir(), "missing"))
	if err := missingSvc.ClearImportStaging(); err != nil {
		t.Fatalf("ClearImportStaging missing root: %v", err)
	}
	if err := missingSvc.DiscardArtworkPublications([]store.MediaID{"m1"}); err != nil {
		t.Fatalf("DiscardArtworkPublications missing root: %v", err)
	}
	if err := missingSvc.DiscardArtworkPublications([]store.MediaID{"../escape"}); err == nil {
		t.Fatal("DiscardArtworkPublications accepted invalid media id on missing root, want error")
	}

	// DiscardArtworkPublications removes selection dir symlink without following it.
	const id store.MediaID = "m-discard"
	mediaDir := filepath.Join(svc.dir, string(id))
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(mediaDir, selectionDir)); err != nil {
		t.Fatal(err)
	}
	if err := svc.DiscardArtworkPublications([]store.MediaID{id}); err != nil {
		t.Fatalf("DiscardArtworkPublications with symlink: %v", err)
	}
	if _, err := os.Stat(outsideSentinel); err != nil {
		t.Fatalf("DiscardArtworkPublications followed symlink and deleted outside sentinel: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(mediaDir, selectionDir)); !os.IsNotExist(err) {
		t.Fatalf("%s symlink still present after DiscardArtworkPublications: %v", selectionDir, err)
	}
	if err := svc.DiscardArtworkPublications([]store.MediaID{"../escape"}); err == nil {
		t.Fatal("DiscardArtworkPublications accepted invalid media id, want error")
	}

	// regularFileHasHeader rejects a symlink inside mediaRoot.
	if err := os.Symlink(outsideSentinel, filepath.Join(mediaDir, "poster.jpg")); err != nil {
		t.Fatal(err)
	}
	root, mediaRoot, err := svc.openMediaRoot(id)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	defer mediaRoot.Close()
	if _, err := regularFileHasHeader(mediaRoot, "poster.jpg", func(io.Reader) (bool, error) { return true, nil }); err == nil {
		t.Fatal("regularFileHasHeader accepted a symlink, want error")
	}
}
