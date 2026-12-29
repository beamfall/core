package server

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// failingControlV1Store fails the session or Profile lookup the control route
// makes with the given error, the way a locked or broken database does.
type failingControlV1Store struct {
	*store.Store
	sessionErr error
	profileErr error
}

func (f failingControlV1Store) Session(ctx context.Context, id store.SessionID) (store.Session, error) {
	if f.sessionErr != nil {
		return store.Session{}, f.sessionErr
	}
	return f.Store.Session(ctx, id)
}

func (f failingControlV1Store) Profile(ctx context.Context, id store.ProfileID) (store.Profile, error) {
	if f.profileErr != nil {
		return store.Profile{}, f.profileErr
	}
	return f.Store.Profile(ctx, id)
}

// TestV1PlaybackControlSeparatesNotFoundFromStoreFailure proves the control
// route answers 404 for an unknown session or Profile and 500 for a store
// failure, so a failed read never tells the caller the session is gone.
func TestV1PlaybackControlSeparatesNotFoundFromStoreFailure(t *testing.T) {
	t.Parallel()
	const body = `{"sessionID":"session-default","command":"pause"}`
	failure := errors.New("database is locked")
	for _, tc := range []struct {
		name string
		fake func(*store.Store) failingControlV1Store
		body string
		want int
	}{
		{name: "unknown session", body: `{"sessionID":"session-missing","command":"pause"}`, want: http.StatusNotFound},
		{name: "session not found", body: body, want: http.StatusNotFound, fake: func(st *store.Store) failingControlV1Store {
			return failingControlV1Store{Store: st, sessionErr: store.ErrSessionNotFound}
		}},
		{name: "session store failure", body: body, want: http.StatusInternalServerError, fake: func(st *store.Store) failingControlV1Store {
			return failingControlV1Store{Store: st, sessionErr: failure}
		}},
		{name: "profile not found", body: body, want: http.StatusNotFound, fake: func(st *store.Store) failingControlV1Store {
			return failingControlV1Store{Store: st, profileErr: store.ValidationError("profile not found")}
		}},
		{name: "profile store failure", body: body, want: http.StatusInternalServerError, fake: func(st *store.Store) failingControlV1Store {
			return failingControlV1Store{Store: st, profileErr: failure}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, st := newTestServerWithStore(t)
			future := time.Now().UTC().Add(time.Hour)
			if err := st.RecordStreamToken(context.Background(), "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, future); err != nil {
				t.Fatalf("RecordStreamToken: %v", err)
			}
			key := mintKey(t, st, "control", "profile-default", store.ScopePlaybackControl)
			if tc.fake != nil {
				srv.SetV1Store(tc.fake(st))
			}
			if rec := v1Post(t, srv, "/v1/playback-control", key, tc.body); rec.Code != tc.want {
				t.Fatalf("POST /v1/playback-control = %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
