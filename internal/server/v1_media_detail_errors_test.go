package server

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/beamfall/core/internal/store"
)

// failingMediaV1Store fails the Media detail read with err, the way a locked
// or broken catalog database does.
type failingMediaV1Store struct {
	*store.Store
	err error
}

func (f failingMediaV1Store) Media(context.Context, store.MediaID, store.LibraryFilter) (store.Media, error) {
	return store.Media{}, f.err
}

// TestV1MediaDetailSeparatesNotFoundFromStoreFailure proves the detail read
// answers 404 only for an unknown or hidden Media and 500 for a store failure,
// so a failed read never tells the caller the Media is gone.
func TestV1MediaDetailSeparatesNotFoundFromStoreFailure(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	key := mintKey(t, st, "detail", "profile-managed", store.ScopeReadCatalog)
	if rec := v1Get(t, srv, "/v1/media/media-missing", key); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown Media status = %d, want 404", rec.Code)
	}
	srv.SetV1Store(failingMediaV1Store{Store: st, err: errors.New("database is locked")})
	if rec := v1Get(t, srv, "/v1/media/media-alpha", key); rec.Code != http.StatusInternalServerError {
		t.Fatalf("store failure status = %d, want 500", rec.Code)
	}
}

// failingSessionV1Store fails the Session read with err.
type failingSessionV1Store struct {
	*store.Store
	err error
}

func (f failingSessionV1Store) Session(context.Context, store.SessionID) (store.Session, error) {
	return store.Session{}, f.err
}

// TestV1PlaybackControlSeparatesUnknownSessionFromStoreFailure proves the
// session lookup answers 404 only for an unknown session and 500 for a store
// failure.
func TestV1PlaybackControlSeparatesUnknownSessionFromStoreFailure(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	key := mintKey(t, st, "control", "profile-managed", store.ScopePlaybackControl)
	body := `{"sessionID":"session-missing","command":"pause"}`
	if rec := v1Post(t, srv, "/v1/playback-control", key, body); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown session status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	srv.SetV1Store(failingSessionV1Store{Store: st, err: errors.New("database is locked")})
	if rec := v1Post(t, srv, "/v1/playback-control", key, body); rec.Code != http.StatusInternalServerError {
		t.Fatalf("store failure status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// gateRecordingV1Store records the filter the /v1 reads resolve Media with.
type gateRecordingV1Store struct {
	*store.Store
	gates []bool
}

func (g *gateRecordingV1Store) Media(ctx context.Context, id store.MediaID, filter store.LibraryFilter) (store.Media, error) {
	g.gates = append(g.gates, filter.PlaybackGate)
	return g.Store.Media(ctx, id, filter)
}

// TestV1MediaDetailUsesThePlaybackGate proves /v1 reads, which carry no locked
// flag, resolve Media with the playback gate so a locked ceiling hides an
// over-ceiling item (CORE-4554).
func TestV1MediaDetailUsesThePlaybackGate(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	key := mintKey(t, st, "detail", "profile-managed", store.ScopeReadCatalog)
	rec := &gateRecordingV1Store{Store: st}
	srv.SetV1Store(rec)
	_ = v1Get(t, srv, "/v1/media/media-alpha", key)
	if len(rec.gates) == 0 || !rec.gates[0] {
		t.Fatalf("Media filter PlaybackGate = %v, want true", rec.gates)
	}
}
