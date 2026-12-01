package artwork

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// rotatingScaler records the rotation of every scale call and tags its output
// with it, so a test can tell a rotated derivative from an unrotated one.
type rotatingScaler struct {
	fakeGrabber
	rotations []int
}

func (r *rotatingScaler) ScaleArtwork(ctx context.Context, src string, width int, png bool) ([]byte, error) {
	return r.ScaleArtworkRotated(ctx, src, width, png, 0)
}

func (r *rotatingScaler) ScaleArtworkRotated(_ context.Context, src string, width int, _ bool, rotation int) ([]byte, error) {
	if _, err := os.Stat(src); err != nil {
		return nil, err
	}
	r.rotations = append(r.rotations, rotation)
	return []byte(fmt.Sprintf("w%d r%d", width, rotation)), nil
}

func (r *rotatingScaler) NormalizeArtwork(_ context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	return data, nil
}

func fileSHA256(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- test-owned fixture.
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

func readDerivative(t *testing.T, svc *Service, id store.MediaID, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(svc.PosterPath(id)), name)) // #nosec G304 -- test-owned artwork root.
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func rescanImage(t *testing.T, st *store.Store, path, title string) {
	t.Helper()
	if _, _, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: title, Container: "jpg",
		Class: store.MediaClassImage, ContentFingerprint: store.HashMediaFilePath(path),
		SizeBytes: 1, ModTime: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRotateImageRegeneratesDerivativesAndSurvivesRescan(t *testing.T) {
	st := storetest.Open(t)
	id, path := importImageFile(t, st, "sideways", "jpg")
	original := fileSHA256(t, path)
	scaler := &rotatingScaler{}
	svc := NewService(st, scaler, t.TempDir())
	ctx := context.Background()
	if err := svc.DeriveImage(ctx, id, path, store.HashMediaFilePath(path)); err != nil {
		t.Fatal(err)
	}
	all := store.LibraryFilter{Revealed: true, AllLibraries: true}
	if err := svc.RotateImage(ctx, id, all, 90); err != nil {
		t.Fatal(err)
	}
	if got := scaler.rotations[3:]; len(got) != 3 || got[0] != 90 || got[1] != 90 || got[2] != 90 {
		t.Fatalf("rotate scale calls = %v, want poster and both buckets at 90", got)
	}
	for _, name := range []string{"poster.jpg", "poster.w400.jpg", "poster.w1920.jpg"} {
		if got := readDerivative(t, svc, id, name); got[len(got)-3:] != "r90" {
			t.Fatalf("%s = %q, want a 90 degree derivative", name, got)
		}
	}
	if fileSHA256(t, path) != original {
		t.Fatal("rotating rewrote the original file")
	}
	rescanImage(t, st, path, "sideways")
	if got, err := st.MediaOrientationOverride(ctx, id); err != nil || got != 90 {
		t.Fatalf("override after rescan = %d, %v; want 90", got, err)
	}
	calls := len(scaler.rotations)
	if err := svc.DeriveImage(ctx, id, path, store.HashMediaFilePath(path)); err != nil {
		t.Fatal(err)
	}
	if len(scaler.rotations) != calls {
		t.Fatalf("rescan derivation rescaled %d times, want the rotated set kept", len(scaler.rotations)-calls)
	}
	if err := svc.RotateImage(ctx, id, all, 0); err != nil {
		t.Fatal(err)
	}
	if got := readDerivative(t, svc, id, "poster.w1920.jpg"); got != "w1920 r0" {
		t.Fatalf("preview after undoing rotation = %q, want unrotated", got)
	}
	if fileSHA256(t, path) != original {
		t.Fatal("undoing the rotation rewrote the original file")
	}
}

func TestRotateImageRefusesAMediaTheCallerCannotSee(t *testing.T) {
	st := storetest.Open(t)
	id, path := importImageFile(t, st, "private", "jpg")
	original := fileSHA256(t, path)
	scaler := &rotatingScaler{}
	svc := NewService(st, scaler, t.TempDir())
	ctx := context.Background()
	other := store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-other"}}
	if err := svc.RotateImage(ctx, id, other, 90); err == nil {
		t.Fatal("rotating another account's image succeeded")
	}
	if got, err := st.MediaOrientationOverride(ctx, id); err != nil || got != 0 {
		t.Fatalf("override after refused rotate = %d, %v; want 0", got, err)
	}
	if len(scaler.rotations) != 0 {
		t.Fatalf("refused rotate scaled %d derivatives", len(scaler.rotations))
	}
	if fileSHA256(t, path) != original {
		t.Fatal("refused rotate touched the original file")
	}
}

func TestRotateImageRejectsAnInvalidAngleAndNonImageMedia(t *testing.T) {
	st := storetest.Open(t)
	id, _ := importImageFile(t, st, "tilted", "jpg")
	svc := NewService(st, &rotatingScaler{}, t.TempDir())
	all := store.LibraryFilter{Revealed: true, AllLibraries: true}
	if err := svc.RotateImage(context.Background(), id, all, 45); err == nil {
		t.Fatal("45 degree rotation accepted")
	}
	setPrimaryFile(t, st, "media-alpha")
	err := svc.RotateImage(context.Background(), "media-alpha", all, 90)
	if !errors.Is(err, store.ErrMediaNotRotatable) {
		t.Fatalf("rotating a video = %v, want ErrMediaNotRotatable", err)
	}
}
