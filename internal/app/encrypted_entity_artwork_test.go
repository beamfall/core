package app

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// encryptedEntityArtworkFixture seeds Entities of library-local, the Library
// the tests encrypt, and of the plaintext library-archive. Only the Entities
// no relation ties to a plaintext Library are exclusive to library-local.
type encryptedEntityArtworkFixture struct {
	dataDir string
	st      *store.Store
	art     *artwork.Service
}

const (
	entityExclusive        store.EntityID = "entity-exclusive"
	entityExclusiveTrashed store.EntityID = "entity-exclusive-trashed"
	entitySharedByMedia    store.EntityID = "entity-shared-by-media"
	entitySharedByTrashed  store.EntityID = "entity-shared-by-trashed-media"
	entitySharedByEntity   store.EntityID = "entity-shared-by-entity"
	entityPlaintextOwner   store.EntityID = "entity-plaintext-owner"
)

func newEncryptedEntityArtworkFixture(t *testing.T) *encryptedEntityArtworkFixture {
	t.Helper()
	ctx := t.Context()
	dataDir := storetest.MigratedDataDir(t)
	st := storetest.OpenAt(t, dataDir)
	f := &encryptedEntityArtworkFixture{dataDir: dataDir, st: st, art: artwork.NewService(st, nil, dataDir)}
	entities := []store.Entity{
		{ID: entityExclusive, LibraryID: "library-local", Kind: "set", Title: "Exclusive"},
		{ID: entityExclusiveTrashed, LibraryID: "library-local", Kind: "set", Title: "Exclusive Trashed"},
		{ID: entitySharedByMedia, LibraryID: "library-local", Kind: "set", Title: "Shared By Media"},
		{ID: entitySharedByTrashed, LibraryID: "library-local", Kind: "set", Title: "Shared By Trashed Media"},
		{ID: entitySharedByEntity, LibraryID: "library-local", Kind: "set", Title: "Shared By Entity"},
		{ID: entityPlaintextOwner, LibraryID: "library-archive", Kind: "set", Title: "Plaintext Owner"},
	}
	for _, entity := range entities {
		if err := st.UpsertEntity(ctx, entity); err != nil {
			t.Fatal(err)
		}
	}
	relations := []store.EntityRelation{
		{FromEntityID: entityExclusive, Name: "member", ToMediaID: "media-alpha"},
		{FromEntityID: entitySharedByMedia, Name: "member", ToMediaID: "media-archive"},
		{FromEntityID: entitySharedByTrashed, Name: "member", ToMediaID: "media-archive"},
		{FromEntityID: entityPlaintextOwner, Name: "member", ToEntityID: entitySharedByEntity},
	}
	for _, relation := range relations {
		if err := st.UpsertEntityRelation(ctx, relation); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.TrashEntity(ctx, entityExclusiveTrashed, store.LibraryFilter{AllLibraries: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []store.EntityID{entityExclusive, entityExclusiveTrashed, entitySharedByMedia, entitySharedByTrashed, entitySharedByEntity, entityPlaintextOwner} {
		f.plant(t, id)
	}
	return f
}

// plant writes plaintext artwork into the Entity's directory: a slot and a
// scaled bucket, standing in for provider art fetched before encryption.
func (f *encryptedEntityArtworkFixture) plant(t *testing.T, id store.EntityID) {
	t.Helper()
	poster := f.art.EntityPosterPath(id)
	writeFile(t, poster)
	writeFile(t, filepath.Join(filepath.Dir(poster), "poster.small.jpg"))
}

func (f *encryptedEntityArtworkFixture) entityDir(id store.EntityID) string {
	return filepath.Dir(f.art.EntityPosterPath(id))
}

func (f *encryptedEntityArtworkFixture) assertPurged(t *testing.T) {
	t.Helper()
	mustBeGone(t, "exclusive Entity artwork", f.entityDir(entityExclusive))
	mustBeGone(t, "trashed exclusive Entity artwork", f.entityDir(entityExclusiveTrashed))
	for _, id := range []store.EntityID{entitySharedByMedia, entitySharedByTrashed, entitySharedByEntity, entityPlaintextOwner} {
		if _, err := os.Stat(f.art.EntityPosterPath(id)); err != nil {
			t.Fatalf("shared Entity %s lost its artwork: %v", id, err)
		}
	}
}

func TestEncryptLibraryPurgesExclusiveEntityArtwork(t *testing.T) {
	ctx := t.Context()
	f := newEncryptedEntityArtworkFixture(t)
	storetest.BackdateTrashedMedia(t, f.dataDir, "media-archive", time.Now().UTC())
	f.st.SetEncryptedDerivativeReconciler(newEncryptedDerivativeReconciler(f.art, nil, nil, nil, ""))

	if err := f.st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	f.assertPurged(t)
}

func TestStartupReconcilePurgesExclusiveEntityArtworkLeftovers(t *testing.T) {
	ctx := t.Context()
	f := newEncryptedEntityArtworkFixture(t)

	// Model a crash after the durable backing change and before its purge.
	if err := f.st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.art.EntityPosterPath(entityExclusive)); err != nil {
		t.Fatalf("fixture: no reconciler yet, artwork should remain: %v", err)
	}
	if err := f.st.Close(); err != nil {
		t.Fatal(err)
	}
	f.st = storetest.OpenAt(t, f.dataDir)
	f.art = artwork.NewService(f.st, nil, f.dataDir)
	f.st.SetEncryptedDerivativeReconciler(newEncryptedDerivativeReconciler(f.art, nil, nil, nil, ""))
	if err := f.st.ReconcileArtworkCandidatePreviews(ctx); err != nil {
		t.Fatal(err)
	}
	f.assertPurged(t)
}

func TestEncryptedLibraryRefusesExclusiveEntityArtworkWrites(t *testing.T) {
	ctx := t.Context()
	f := newEncryptedEntityArtworkFixture(t)
	f.st.SetEncryptedDerivativeReconciler(newEncryptedDerivativeReconciler(f.art, nil, nil, nil, ""))
	if err := f.st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	poster := testJPEG(t)
	if err := f.art.ImportEntityPoster(ctx, entityExclusive, poster); err != nil {
		t.Fatalf("ImportEntityPoster(exclusive): %v", err)
	}
	if err := f.art.ImportEntityArtwork(ctx, entityExclusive, artwork.SlotBackdrop, poster); err != nil {
		t.Fatalf("ImportEntityArtwork(exclusive): %v", err)
	}
	mustBeGone(t, "exclusive Entity artwork written after encryption", f.entityDir(entityExclusive))

	if err := f.art.ImportEntityArtwork(ctx, entitySharedByMedia, artwork.SlotBackdrop, poster); err != nil {
		t.Fatalf("ImportEntityArtwork(shared): %v", err)
	}
	if _, err := os.Stat(f.art.EntityArtworkPath(entitySharedByMedia, artwork.SlotBackdrop)); err != nil {
		t.Fatalf("shared Entity artwork write refused: %v", err)
	}
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for x := range 8 {
		for y := range 8 {
			img.Set(x, y, color.RGBA{R: 40, G: 90, B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
