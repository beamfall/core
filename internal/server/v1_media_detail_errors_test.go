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
