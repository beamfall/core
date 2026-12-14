package mediahttp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// countingArtworkScaler counts ScaleImage calls, the scaler spawn a derivative
// costs in production.
type countingArtworkScaler struct {
	scales atomic.Int64
}

func (*countingArtworkScaler) FrameArtwork(context.Context, string, float64, int) ([]byte, error) {
	return nil, nil
}

func (s *countingArtworkScaler) ScaleArtwork(ctx context.Context, _ string, width int, png bool) ([]byte, error) {
	return s.NormalizeArtwork(ctx, nil, width, png)
}

func (s *countingArtworkScaler) NormalizeArtwork(_ context.Context, _ []byte, _ int, _ bool) ([]byte, error) {
	s.scales.Add(1)
	return []byte("scaled jpeg bytes"), nil
}

func newCountingArtworkHandler(t *testing.T) (*Handler, *artwork.Service, *countingArtworkScaler) {
	t.Helper()
	st := storetest.Open(t)
	scaler := &countingArtworkScaler{}
	svc := artwork.NewService(st, scaler, t.TempDir())
	tokens := streamtoken.NewService([]byte("test-token-key"), time.Now)
	return NewHandler(st, auth.NewService(st), tokens, svc, sessiontest.New(t, nil, t.TempDir(), nil)), svc, scaler
}

func TestArtworkRevalidationSkipsDerivativeWork(t *testing.T) {
	handler, svc, scaler := newCountingArtworkHandler(t)
	writeTestPoster(t, svc, "media-alpha")
	version, ok := svc.ArtworkVersion("media-alpha", artwork.SlotPoster)
	if !ok {
		t.Fatal("ArtworkVersion = absent, want poster version")
	}

	cond := artworkRequest("media-alpha", "poster?bucket=w320&v="+version)
	cond.Header.Set("If-None-Match", `"`+version+`"`)
	rec := httptest.NewRecorder()
	handler.Artwork(rec, cond)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304", rec.Code)
	}
	if n := scaler.scales.Load(); n != 0 {
		t.Fatalf("scaler calls = %d, want 0 for a revalidation", n)
	}

	// A full request still produces the derivative.
	rec = httptest.NewRecorder()
	handler.Artwork(rec, artworkRequest("media-alpha", "poster?bucket=w320&v="+version))
	if rec.Code != http.StatusOK || scaler.scales.Load() != 1 {
		t.Fatalf("full request = %d with %d scaler calls, want 200 with 1", rec.Code, scaler.scales.Load())
	}
}

func TestEntityArtworkRevalidationSkipsDerivativeWork(t *testing.T) {
	handler, svc, scaler := newCountingArtworkHandler(t)
	upsertTestEntity(t, handler, "library-local", "entity-maker")
	writeTestEntityPoster(t, svc, "entity-maker")
	version, ok := svc.EntityArtworkVersion("entity-maker", artwork.SlotPoster)
	if !ok {
		t.Fatal("EntityArtworkVersion = absent, want poster version")
	}

	cond := entityArtworkRequest("entity-maker", "poster?bucket=w320&v="+version)
	cond.Header.Set("If-None-Match", `"`+version+`"`)
	rec := httptest.NewRecorder()
	handler.EntityArtwork(rec, cond)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304", rec.Code)
	}
	if n := scaler.scales.Load(); n != 0 {
		t.Fatalf("scaler calls = %d, want 0 for a revalidation", n)
	}
}

// failingResponseWriter accepts limit bytes and then fails every write, as a
// connection to a client that went away does. Its ReadFrom records the source
// net/http would hand to sendfile.
type failingResponseWriter struct {
	header  http.Header
	limit   int
	written int
	source  io.Reader
}

var errClientGone = errors.New("client gone")

func (w *failingResponseWriter) Header() http.Header { return w.header }
func (w *failingResponseWriter) WriteHeader(int)     {}

func (w *failingResponseWriter) Write(p []byte) (int, error) {
	if room := w.limit - w.written; len(p) > room {
		w.written += max(room, 0)
		return max(room, 0), errClientGone
	}
	w.written += len(p)
	return len(p), nil
}

func (w *failingResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	w.source = r
	return io.Copy(struct{ io.Writer }{w}, r)
}

func TestDirectPlainPathHandsTheFileToSendfileAndStopsOnFailedWrite(t *testing.T) {
	const size = 8 << 20
	handler, token := newTestHandlerWithBytes(t, "session-default", "media-alpha", bytes.Repeat([]byte{'x'}, size))
	w := &failingResponseWriter{header: http.Header{}, limit: 64 << 10}

	handler.Direct(w, httptest.NewRequest(http.MethodGet, "/api/media/direct/"+token, nil))

	limited, ok := w.source.(*io.LimitedReader)
	if !ok {
		t.Fatalf("copy source = %T, want *io.LimitedReader over the file", w.source)
	}
	if _, ok := limited.R.(*os.File); !ok {
		t.Fatalf("copy source wraps %T, want *os.File so net/http can use sendfile", limited.R)
	}
	if w.written != w.limit {
		t.Fatalf("written = %d, want %d", w.written, w.limit)
	}
	// ServeContent returned after the first failed write rather than reading
	// the rest of the file.
	if remaining := limited.N; remaining < size-int64(w.limit)-(1<<20) {
		t.Fatalf("copy read %d bytes past a failed write, want it to stop", size-remaining)
	}
}

func TestArtworkConditionalRevalidationSkipsMutationLockOnUnencryptedLibrary(t *testing.T) {
	handler, svc, _ := newCountingArtworkHandler(t)
	writeTestPoster(t, svc, "media-alpha")
	version, ok := svc.ArtworkVersion("media-alpha", artwork.SlotPoster)
	if !ok {
		t.Fatal("ArtworkVersion = absent, want poster version")
	}

	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- svc.WithMediaArtworkMutation(t.Context(), "media-alpha", func(context.Context) error {
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding
	defer func() {
		close(release)
		if err := <-done; err != nil {
			t.Fatalf("WithMediaArtworkMutation: %v", err)
		}
	}()

	result := make(chan int, 1)
	go func() {
		cond := artworkRequest("media-alpha", "poster?bucket=w320&v="+version)
		cond.Header.Set("If-None-Match", `"`+version+`"`)
		rec := httptest.NewRecorder()
		handler.Artwork(rec, cond)
		result <- rec.Code
	}()

	select {
	case code := <-result:
		if code != http.StatusNotModified {
			t.Fatalf("conditional status = %d, want 304", code)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("conditional Artwork revalidation blocked on mutation lock")
	}
}

func TestEntityArtworkVersionedRequestCachesHardAndHonorsETag(t *testing.T) {
	handler, svc, _ := newCountingArtworkHandler(t)
	upsertTestEntity(t, handler, "library-local", "entity-maker")
	writeTestEntityPoster(t, svc, "entity-maker")
	version, ok := svc.EntityArtworkVersion("entity-maker", artwork.SlotPoster)
	if !ok {
		t.Fatal("EntityArtworkVersion = absent, want poster version")
	}

	bare := httptest.NewRecorder()
	handler.EntityArtwork(bare, entityArtworkRequest("entity-maker", "poster"))
	if bare.Code != http.StatusOK {
		t.Fatalf("bare status = %d, want 200: %s", bare.Code, bare.Body.String())
	}
	if got := bare.Header().Get("Cache-Control"); got != "" {
		t.Fatalf("bare Cache-Control = %q, want absent", got)
	}

	rec := httptest.NewRecorder()
	handler.EntityArtwork(rec, entityArtworkRequest("entity-maker", "poster?v="+version))
	if rec.Code != http.StatusOK {
		t.Fatalf("versioned status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q, want private immutable long-cache", got)
	}
	if got, want := rec.Header().Get("ETag"), `"`+version+`"`; got != want {
		t.Fatalf("ETag = %q, want %q", got, want)
	}

	cond := entityArtworkRequest("entity-maker", "poster?v="+version)
	cond.Header.Set("If-None-Match", `"`+version+`"`)
	condRec := httptest.NewRecorder()
	handler.EntityArtwork(condRec, cond)
	if condRec.Code != http.StatusNotModified {
		t.Fatalf("conditional status = %d, want 304", condRec.Code)
	}
	if condRec.Body.Len() != 0 {
		t.Fatalf("304 body = %q, want empty", condRec.Body.String())
	}

	stale := entityArtworkRequest("entity-maker", "poster?v=stale")
	stale.Header.Set("If-None-Match", `"stale"`)
	staleRec := httptest.NewRecorder()
	handler.EntityArtwork(staleRec, stale)
	if staleRec.Code != http.StatusOK {
		t.Fatalf("stale version status = %d, want 200", staleRec.Code)
	}
	if got := staleRec.Header().Get("Cache-Control"); got != "" {
		t.Fatalf("stale Cache-Control = %q, want absent", got)
	}
}
