package artwork

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// rotatingScaler copies the source and records the override each derivative
// was rendered with, prefixed onto its bytes.
type rotatingScaler struct {
	copyScaler
	degrees []int
}

func (r *rotatingScaler) ScaleArtwork(ctx context.Context, src string, width int, png bool) ([]byte, error) {
	return r.ScaleArtworkRotated(ctx, src, width, png, 0)
}

func (r *rotatingScaler) ScaleArtworkRotated(ctx context.Context, src string, width int, png bool, degrees int) ([]byte, error) {
	data, err := r.copyScaler.ScaleArtwork(ctx, src, width, png)
	if err != nil {
		return nil, err
	}
	r.degrees = append(r.degrees, degrees)
	return fmt.Appendf(nil, "r%d:%s", degrees, data), nil
}

// TestDeriveImageAppliesRotationOverride is CORE-2991's derivation contract:
// the poster and both buckets carry the override, a repeat derive is a no-op,
// changing or clearing the override regenerates once, and the source's bytes
// never change.
func TestDeriveImageAppliesRotationOverride(t *testing.T) {
	st := storetest.Open(t)
	ctx := context.Background()
	id, path := importImageFile(t, st, "photo", "jpg")
	fp := store.HashMediaFilePath(path)
	source, err := os.ReadFile(path) // #nosec G304 -- fixture source.
	if err != nil {
		t.Fatal(err)
	}
	scaler := &rotatingScaler{}
	svc := NewService(st, scaler, t.TempDir())
	preview := filepath.Join(filepath.Dir(svc.PosterPath(id)), SlotPoster+".w1920.jpg")
	derive := func(wantCalls int, wantDegrees int) {
		t.Helper()
		scaler.degrees = nil
		if err := svc.DeriveImage(ctx, id, path, fp); err != nil {
			t.Fatal(err)
		}
		if len(scaler.degrees) != wantCalls {
			t.Fatalf("scale calls = %v, want %d", scaler.degrees, wantCalls)
		}
		for _, got := range scaler.degrees {
			if got != wantDegrees {
				t.Fatalf("scale rotations = %v, want all %d", scaler.degrees, wantDegrees)
			}
		}
		for _, output := range []string{svc.PosterPath(id), preview} {
			data, err := os.ReadFile(output) // #nosec G304 -- under the test-owned artwork root.
			if err != nil {
				t.Fatal(err)
			}
			if want := fmt.Sprintf("r%d:%s", wantDegrees, source); string(data) != want {
				t.Fatalf("%s = %q, want %q", filepath.Base(output), data, want)
			}
		}
	}
	derive(3, 0)
	if err := st.SetMediaRotation(ctx, id, 90, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	derive(3, 90)
	derive(0, 90)
	if err := st.SetMediaRotation(ctx, id, 0, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	derive(3, 0)
	after, err := os.ReadFile(path) // #nosec G304 -- fixture source.
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(after) != sha256.Sum256(source) {
		t.Fatal("deriving a rotated photo changed the source bytes")
	}
}

func TestDeriveImageRefusesRotationWithoutRotatingScaler(t *testing.T) {
	st := storetest.Open(t)
	id, path := importImageFile(t, st, "photo", "jpg")
	if err := st.SetMediaRotation(context.Background(), id, 180, store.LibraryFilter{AllLibraries: true}); err != nil {
		t.Fatal(err)
	}
	svc := NewService(st, &copyScaler{}, t.TempDir())
	if err := svc.DeriveImage(context.Background(), id, path, store.HashMediaFilePath(path)); err == nil {
		t.Fatal("DeriveImage with a rotation and no rotating scaler succeeded")
	}
}
