package mediahttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

type derivativeOwnerScaler struct {
	fakeArtworkScaler
	move func()
}

func (s derivativeOwnerScaler) ScaleArtwork(context.Context, string, int, bool) ([]byte, error) {
	s.move()
	return []byte("scaled"), nil
}

func candidateArtworkRequest(t *testing.T, h *Handler, id store.MediaID, bucket string) (*http.Request, string) {
	t.Helper()
	ctx := t.Context()
	const source = "https://img.example.test/preview.jpg"
	if err := h.store.UpsertArtworkCandidate(ctx, id, artwork.SlotPoster, source, "demo", "lookup"); err != nil {
		t.Fatal(err)
	}
	scope, err := h.auth.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := h.tokens.Issue(ctx, streamtoken.Grant{
		Target: streamtoken.TargetArtworkCandidate, MediaID: id,
		DeviceID: scope.DeviceID, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	candidateID := store.ArtworkCandidateID(id, artwork.SlotPoster, source)
	return httptest.NewRequest(http.MethodGet, "/api/media/artwork-candidate/"+token+"/"+candidateID+"?bucket="+bucket, nil), candidateID
}

func TestArtworkDerivativeUsesTheOwnerThatAuthorizedTheRequest(t *testing.T) {
	for _, preview := range []bool{false, true} {
		name := "ordinary"
		if preview {
			name = "cached preview"
		}
		t.Run(name, func(t *testing.T) {
			dataDir := storetest.MigratedDataDir(t)
			st := storetest.OpenAt(t, dataDir)
			id := store.MediaID("media-alpha")
			called := false
			scaler := derivativeOwnerScaler{move: func() {
				called = true
				storetest.MoveMediaToLibrary(t, dataDir, id, "library-archive")
			}}
			art := artwork.NewService(st, scaler, dataDir)
			h := NewHandler(st, auth.NewService(st), streamtoken.NewService([]byte("test-key"), time.Now),
				art, sessiontest.New(t, nil, t.TempDir(), nil))
			artworkID := id
			rec := httptest.NewRecorder()
			if preview {
				req, candidate := candidateArtworkRequest(t, h, id, "w320")
				artworkID = artwork.CandidateCacheID(candidate)
				writeTestPoster(t, art, artworkID)
				h.ArtworkCandidate(rec, req)
			} else {
				writeTestPoster(t, art, id)
				h.Artwork(rec, artworkRequest(string(id), "poster?bucket=w320"))
			}
			if !called || rec.Code != http.StatusNotFound {
				t.Fatalf("scaled=%t status=%d, want the guarded 404 after scaling", called, rec.Code)
			}
			bucketPath := filepath.Join(filepath.Dir(art.PosterPath(artworkID)), "poster.w320.jpg")
			if _, err := os.Stat(bucketPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("post-move derivative stat = %v, want absent", err)
			}
		})
	}
}

type stalledArtworkResponse struct {
	*httptest.ResponseRecorder
	writing chan struct{}
	resume  chan struct{}
}

func (w stalledArtworkResponse) WriteHeader(status int) {
	close(w.writing)
	<-w.resume
	w.ResponseRecorder.WriteHeader(status)
}

func TestArtworkCandidatePreviewReleasesStoreBeforeResponse(t *testing.T) {
	st := storetest.Open(t)
	art := artwork.NewService(st, nil, t.TempDir())
	h := NewHandler(st, auth.NewService(st), streamtoken.NewService([]byte("test-key"), time.Now),
		art, sessiontest.New(t, nil, t.TempDir(), nil))
	req, candidate := candidateArtworkRequest(t, h, "media-alpha", "")
	writeTestPoster(t, art, artwork.CandidateCacheID(candidate))
	rec := stalledArtworkResponse{httptest.NewRecorder(), make(chan struct{}), make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ArtworkCandidate(rec, req)
	}()
	defer func() {
		close(rec.resume)
		<-done
	}()
	select {
	case <-rec.writing:
	case <-time.After(3 * time.Second):
		t.Fatal("preview did not reach the response writer")
	}
	backing := make(chan error, 1)
	go func() { backing <- st.SetLibraryBacking(t.Context(), "library-local", false, true) }()
	select {
	case err := <-backing:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("response writer held the Store's backing guard")
	}
}
