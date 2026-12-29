package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

type deviceUploadGrantFixture struct {
	srv    *Server
	st     *store.Store
	root   string
	photos store.LibraryID
	clock  *grantTestClock
}

type grantTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *grantTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *grantTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newDeviceUploadGrantFixture serves two upload Libraries the manager's
// Profile can see, with the grant registry on a test clock.
func newDeviceUploadGrantFixture(t *testing.T) deviceUploadGrantFixture {
	t.Helper()
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	root := t.TempDir()
	if err := st.SetLibraryRoots(ctx, "library-local", []string{root}); err != nil {
		t.Fatal(err)
	}
	photos, err := st.CreateLibrary(ctx, "Photos", false, "", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(ctx, photos.ID, []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	// A real Admin Session always sits under a set admin password, and a grant
	// is bound to it. Setting it closes open windows, so reopen the manager's.
	if err := st.SetAdminPassword(ctx, "the owner admin passphrase", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionAdminUntil(ctx, "session-manager", time.Unix(0, 0).UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	canonical, _ := filepath.EvalSymlinks(root)
	srv.mediaUploadPlanner = &fakeMediaUploadPlanner{root: canonical}
	clock := &grantTestClock{now: time.Now()}
	srv.deviceGrants = newDeviceUploadGrants(clock.Now)
	return deviceUploadGrantFixture{srv: srv, st: st, root: canonical, photos: photos.ID, clock: clock}
}

type mintedDeviceUploadGrant struct {
	Grant deviceUploadGrantView `json:"grant"`
	Token string                `json:"token"`
}

func (f deviceUploadGrantFixture) mint(t *testing.T, libraryID store.LibraryID) mintedDeviceUploadGrant {
	t.Helper()
	req := mediaUploadRequest(t, http.MethodPost, deviceUploadGrantsPattern, []byte(`{"libraryID":"`+string(libraryID)+`"}`), 0)
	authorizeManager(req)
	var minted mintedDeviceUploadGrant
	serveMediaUpload(t, f.srv, req, http.StatusCreated, &minted)
	if minted.Token == "" || minted.Grant.ID == "" || minted.Grant.LibraryID != string(libraryID) || minted.Grant.DeviceID != "device-mac" {
		t.Fatalf("minted grant = %+v", minted)
	}
	return minted
}

// closeAdminWindow ends the manager's Admin Session, as the 15-minute window does.
func (f deviceUploadGrantFixture) closeAdminWindow(t *testing.T) {
	t.Helper()
	if err := f.st.SetSessionAdminUntil(context.Background(), "session-manager", time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func grantRequest(t *testing.T, method, path, body, token string, authorize func(*http.Request)) *http.Request {
	t.Helper()
	req := mediaUploadRequest(t, method, path, []byte(body), 0)
	if token != "" {
		req.Header.Set(deviceUploadGrantHeader, token)
	}
	authorize(req)
	return req
}

func stageWithGrant(t *testing.T, f deviceUploadGrantFixture, token string, libraryID store.LibraryID, name string) mediaUploadStatus {
	t.Helper()
	var staged mediaUploadStatus
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads",
		`{"libraryID":"`+string(libraryID)+`","fileName":"`+name+`","size":4}`, token, authorizeManager), http.StatusOK, &staged)
	chunk := mediaUploadRequest(t, http.MethodPut, "/api/media/uploads/"+staged.UploadID, []byte("data"), 0)
	chunk.Header.Set(deviceUploadGrantHeader, token)
	authorizeManager(chunk)
	serveMediaUpload(t, f.srv, chunk, http.StatusOK, &staged)
	return staged
}

func commitWithGrant(t *testing.T, f deviceUploadGrantFixture, token, uploadID, destination, conflict string) mediaUploadCommitResult {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"items": []map[string]string{{"uploadID": uploadID, "destination": destination, "conflict": conflict}}})
	var committed struct {
		Results []mediaUploadCommitResult `json:"results"`
	}
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads/commit", string(body), token, authorizeManager), http.StatusOK, &committed)
	if len(committed.Results) != 1 {
		t.Fatalf("commit results = %+v", committed.Results)
	}
	return committed.Results[0]
}

// TestDeviceUploadGrantOutlivesAdminWindow is the ticket's point: once the
// admin window closes, the Device's own session keeps staging, resuming and
// committing photos with its grant, while the same session without the grant
// is refused.
func TestDeviceUploadGrantOutlivesAdminWindow(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, "library-local")
	f.closeAdminWindow(t)
	f.clock.Advance(2 * time.Hour)

	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads",
		`{"libraryID":"library-local","fileName":"a.jpg","size":4}`, "", authorizeManager), http.StatusForbidden, nil)

	staged := stageWithGrant(t, f, minted.Token, "library-local", "a.jpg")
	var status mediaUploadStatus
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, "/api/media/uploads/"+staged.UploadID, "", minted.Token, authorizeManager), http.StatusOK, &status)
	if status.Offset != 4 {
		t.Fatalf("status = %+v", status)
	}
	var proposals struct {
		Proposals []MediaUploadProposal `json:"proposals"`
	}
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads/proposals",
		`{"libraryID":"library-local","uploadIDs":["`+staged.UploadID+`"]}`, minted.Token, authorizeManager), http.StatusOK, &proposals)
	result := commitWithGrant(t, f, minted.Token, staged.UploadID, filepath.Join(f.root, "Camera"), "")
	if result.Error != "" || result.Path == "" {
		t.Fatalf("commit = %+v", result)
	}
	if got, err := os.ReadFile(filepath.Clean(result.Path)); err != nil || string(got) != "data" {
		t.Fatalf("committed file = %q, %v", got, err)
	}
}

// TestDeviceUploadGrantRefusedForOtherSessionAndDevice: the grant names one
// enrolled Device's session; any other session presenting it is refused.
func TestDeviceUploadGrantRefusedForOtherSessionAndDevice(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, "library-local")
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads",
		`{"libraryID":"library-local","fileName":"a.jpg","size":4}`, minted.Token, authorizeViewer), http.StatusForbidden, nil)
}

// TestDeviceUploadGrantEndsWithAdminAuthority: a grant outlives the admin
// window lapsing, not a revocation of the authority that minted it. A password
// reset, an ownership transfer away from the Profile and demoting the Device
// to viewer each end every open Admin Session, so each ends the grant too, and
// restoring the ownership or role afterwards does not revive it.
func TestDeviceUploadGrantEndsWithAdminAuthority(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cases := map[string]struct {
		revoke, restore func(*testing.T, *store.Store)
	}{
		"password reset": {revoke: func(t *testing.T, st *store.Store) {
			if err := st.SetAdminPassword(ctx, "a fresh admin passphrase", time.Now()); err != nil {
				t.Fatal(err)
			}
		}},
		"ownership transfer": {
			revoke: func(t *testing.T, st *store.Store) {
				other, err := st.CreateProfile(ctx, "Other adult", store.ProfileAdult, store.LibraryFilter{AllLibraries: true})
				if err != nil {
					t.Fatal(err)
				}
				if err := st.SetProfileOwner(ctx, other.ID); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T, st *store.Store) {
				if err := st.SetProfileOwner(ctx, "profile-default"); err != nil {
					t.Fatal(err)
				}
			},
		},
		"device demoted": {
			revoke: func(t *testing.T, st *store.Store) {
				if _, err := st.SetDeviceRole(ctx, "device-mac", store.DeviceRoleViewer); err != nil {
					t.Fatal(err)
				}
			},
			restore: func(t *testing.T, st *store.Store) {
				if _, err := st.SetDeviceRole(ctx, "device-mac", store.DeviceRoleManager); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newDeviceUploadGrantFixture(t)
			minted := f.mint(t, "library-local")
			f.closeAdminWindow(t)
			staged := stageWithGrant(t, f, minted.Token, "library-local", "a.jpg")
			tc.revoke(t, f.st)
			status := func() {
				t.Helper()
				serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, "/api/media/uploads/"+staged.UploadID, "", minted.Token, authorizeManager), http.StatusForbidden, nil)
			}
			status()
			serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads",
				`{"libraryID":"library-local","fileName":"b.jpg","size":4}`, minted.Token, authorizeManager), http.StatusForbidden, nil)
			if tc.restore != nil {
				tc.restore(t, f.st)
				status()
			}
		})
	}
}

// TestDeviceUploadGrantConfinedToOneLibrary: a grant cannot stage into
// another Library, nor see or commit an upload it did not create.
func TestDeviceUploadGrantConfinedToOneLibrary(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, f.photos)
	f.closeAdminWindow(t)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads",
		`{"libraryID":"library-local","fileName":"a.jpg","size":4}`, minted.Token, authorizeManager), http.StatusForbidden, nil)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads/targets",
		`{"libraryID":"library-local","query":"x"}`, minted.Token, authorizeManager), http.StatusForbidden, nil)
}

// TestDeviceUploadGrantSeesOnlyItsOwnUploads: an upload the Admin Session
// staged without the grant stays out of the grant's reach.
func TestDeviceUploadGrantSeesOnlyItsOwnUploads(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	var foreign mediaUploadStatus
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, "/api/media/uploads",
		`{"libraryID":"library-local","fileName":"admin.jpg","size":4}`, "", authorizeManager), http.StatusOK, &foreign)
	minted := f.mint(t, "library-local")
	f.closeAdminWindow(t)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, "/api/media/uploads/"+foreign.UploadID, "", minted.Token, authorizeManager), http.StatusNotFound, nil)
	if result := commitWithGrant(t, f, minted.Token, foreign.UploadID, f.root, ""); result.Error != "upload not found" {
		t.Fatalf("commit of a foreign upload = %+v", result)
	}
}

// TestDeviceUploadGrantExpires: a grant is short-lived.
func TestDeviceUploadGrantExpires(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, "library-local")
	f.closeAdminWindow(t)
	staged := stageWithGrant(t, f, minted.Token, "library-local", "a.jpg")
	f.clock.Advance(deviceUploadGrantLifetime)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, "/api/media/uploads/"+staged.UploadID, "", minted.Token, authorizeManager), http.StatusForbidden, nil)
}

// TestDeviceUploadGrantRevokeIsImmediateAndAudited: an Admin Session lists and
// revokes grants; the revoked grant is refused at once, and mint and revoke
// are both in the Activity log.
func TestDeviceUploadGrantRevokeIsImmediateAndAudited(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, "library-local")
	staged := stageWithGrant(t, f, minted.Token, "library-local", "a.jpg")

	var listed struct {
		Grants []deviceUploadGrantView `json:"grants"`
	}
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, deviceUploadGrantsPattern, "", "", authorizeManager), http.StatusOK, &listed)
	if len(listed.Grants) != 1 || listed.Grants[0].ID != minted.Grant.ID || strings.Contains(mustJSON(t, listed), minted.Token) {
		t.Fatalf("listed grants = %+v", listed)
	}
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodDelete, "/api/media/upload-grants/"+minted.Grant.ID, "", "", authorizeManager), http.StatusOK, nil)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, "/api/media/uploads/"+staged.UploadID, "", minted.Token, authorizeManager), http.StatusForbidden, nil)

	entries, err := f.st.ActivityEntries(context.Background(), store.ActivityQuery{Filter: store.LibraryFilter{AllLibraries: true}, Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.TargetID == minted.Grant.ID && entry.DeviceID == "device-mac" && entry.LibraryID == "library-local" {
			seen[entry.Action] = true
		}
	}
	if !seen[store.ActivityMediaUploadGrantCreate] || !seen[store.ActivityMediaUploadGrantRevoke] {
		t.Fatalf("grant audit = %v in %+v", seen, entries)
	}
}

// TestDeviceUploadGrantCannotEscalate: a grant is never an Admin Session. It
// cannot mint, list or revoke grants, and its commit cannot replace a file.
func TestDeviceUploadGrantCannotEscalate(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, "library-local")
	f.closeAdminWindow(t)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodPost, deviceUploadGrantsPattern, `{"libraryID":"library-local"}`, minted.Token, authorizeManager), http.StatusForbidden, nil)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodGet, deviceUploadGrantsPattern, "", minted.Token, authorizeManager), http.StatusForbidden, nil)
	serveMediaUpload(t, f.srv, grantRequest(t, http.MethodDelete, "/api/media/upload-grants/"+minted.Grant.ID, "", minted.Token, authorizeManager), http.StatusForbidden, nil)
}

// TestDeviceUploadGrantCommitCannotReplace: replacing trashes a Library file,
// which is beyond upload; the grant may only add.
func TestDeviceUploadGrantCommitCannotReplace(t *testing.T) {
	t.Parallel()
	f := newDeviceUploadGrantFixture(t)
	minted := f.mint(t, "library-local")
	f.closeAdminWindow(t)
	existing := filepath.Join(f.root, "a.jpg")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	staged := stageWithGrant(t, f, minted.Token, "library-local", "a.jpg")
	if result := commitWithGrant(t, f, minted.Token, staged.UploadID, f.root, "replace"); result.Error == "" || result.TrashID != "" {
		t.Fatalf("replace under a grant = %+v", result)
	}
	if got, err := os.ReadFile(filepath.Clean(existing)); err != nil || string(got) != "keep" {
		t.Fatalf("existing file = %q, %v", got, err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
