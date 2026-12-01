package store_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

const (
	grantSession = store.SessionID("session-phone")
	grantDevice  = store.DeviceID("device-phone")
	grantProfile = store.ProfileID("profile-default")
)

func mintGrant(t *testing.T, st *store.Store, filter store.LibraryFilter, now time.Time) (store.MediaUploadGrant, string) {
	t.Helper()
	grant, token, err := st.CreateMediaUploadGrant(context.Background(), store.MediaUploadGrantRequest{
		LibraryID: "library-local", PathPrefix: "Device import/", SessionID: grantSession,
		DeviceID: grantDevice, ProfileID: grantProfile,
	}, filter, now)
	if err != nil {
		t.Fatalf("CreateMediaUploadGrant: %v", err)
	}
	return grant, token
}

func stageGrantUpload(t *testing.T, st *store.Store, grant store.MediaUploadGrant, name string, data []byte, filter store.LibraryFilter, now time.Time) store.MediaUpload {
	t.Helper()
	ctx := context.Background()
	upload, err := st.CreateMediaUploadUnderGrant(ctx, grant, name, "", int64(len(data)), filter, now)
	if err != nil {
		t.Fatalf("CreateMediaUploadUnderGrant: %v", err)
	}
	if upload, err = st.AppendMediaUploadChunk(ctx, upload.ID, 0, bytes.NewReader(data), filter, now); err != nil {
		t.Fatalf("AppendMediaUploadChunk: %v", err)
	}
	return upload
}

func TestMediaUploadGrantCommitsUnderItsPrefix(t *testing.T) {
	st, root, filter := mediaUploadFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	grant, token := mintGrant(t, st, filter, now)
	if !strings.HasPrefix(token, "bfug_"+grant.ID+"_") {
		t.Fatalf("token shape = %q", token)
	}
	if grant.PathPrefix != "Device import" || !grant.ExpiresAt.Equal(now.Add(store.DefaultMediaUploadGrantTTL)) {
		t.Fatalf("grant = %+v", grant)
	}
	verified, err := st.VerifyMediaUploadGrant(ctx, token, grantSession, grantDevice, grantProfile, now.Add(time.Hour))
	if err != nil || verified.ID != grant.ID {
		t.Fatalf("VerifyMediaUploadGrant = %+v, %v", verified, err)
	}

	relative := stageGrantUpload(t, st, verified, "a.jpg", []byte("one"), filter, now)
	commit, err := st.CommitMediaUploadUnderGrant(ctx, verified, relative.ID, "2026/11", filter, now)
	if err != nil {
		t.Fatalf("relative commit: %v", err)
	}
	if want := filepath.Join(root, "Device import", "2026", "11", "a.jpg"); commit.Path != want {
		t.Fatalf("relative commit path = %q, want %q", commit.Path, want)
	}

	absolute := stageGrantUpload(t, st, verified, "b.jpg", []byte("two"), filter, now)
	commit, err = st.CommitMediaUploadUnderGrant(ctx, verified, absolute.ID, filepath.Join(root, "Device import"), filter, now)
	if err != nil {
		t.Fatalf("absolute commit: %v", err)
	}
	if want := filepath.Join(root, "Device import", "b.jpg"); commit.Path != want {
		t.Fatalf("absolute commit path = %q, want %q", commit.Path, want)
	}

	grants, err := st.MediaUploadGrants(ctx)
	if err != nil || len(grants) != 1 || grants[0].LastUsedAt.IsZero() {
		t.Fatalf("MediaUploadGrants = %+v, %v", grants, err)
	}
}

func TestMediaUploadGrantNeverOverwrites(t *testing.T) {
	st, root, filter := mediaUploadFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	grant, _ := mintGrant(t, st, filter, now)
	dir := filepath.Join(root, "Device import")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	upload := stageGrantUpload(t, st, grant, "a.jpg", []byte("new"), filter, now)
	commit, err := st.CommitMediaUploadUnderGrant(ctx, grant, upload.ID, "", filter, now)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if commit.Trashed != nil || commit.Path == filepath.Join(dir, "a.jpg") {
		t.Fatalf("grant commit replaced the existing file: %+v", commit)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.jpg")); string(got) != "original" { // #nosec G304 -- test temp dir
		t.Fatalf("existing file = %q", got)
	}
}

func TestMediaUploadGrantRefusesOutsideItsScope(t *testing.T) {
	st, root, filter := mediaUploadFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	other := t.TempDir()
	archiveLib, err := st.CreateLibraryWithRoots(ctx, "Archive", false, "", "profile-default", []string{other}, "")
	if err != nil {
		t.Fatal(err)
	}
	grant, _ := mintGrant(t, st, filter, now)

	for _, dest := range []string{"../Elsewhere", filepath.Join(root, "Elsewhere"), filepath.Join(root, "Device importer"), root, other} {
		upload := stageGrantUpload(t, st, grant, "a.jpg", []byte("x"), filter, now)
		if _, err := st.CommitMediaUploadUnderGrant(ctx, grant, upload.ID, dest, filter, now); err == nil {
			t.Fatalf("commit to %q succeeded outside the grant", dest)
		}
	}

	// A grant cannot commit an upload an admin staged, nor one another grant staged.
	adminUpload := stageUpload(t, st, "admin.jpg", "", []byte("x"), filter, now)
	if _, err := st.CommitMediaUploadUnderGrant(ctx, grant, adminUpload.ID, "", filter, now); !errors.Is(err, store.ErrMediaUploadNotFound) {
		t.Fatalf("commit of admin upload = %v, want not found", err)
	}
	second, _ := mintGrant(t, st, filter, now)
	foreign := stageGrantUpload(t, st, second, "c.jpg", []byte("x"), filter, now)
	if _, err := st.CommitMediaUploadUnderGrant(ctx, grant, foreign.ID, "", filter, now); !errors.Is(err, store.ErrMediaUploadNotFound) {
		t.Fatalf("commit of another grant's upload = %v, want not found", err)
	}

	// A grant for another Library does not reach library-local.
	archive, _, err := st.CreateMediaUploadGrant(ctx, store.MediaUploadGrantRequest{
		LibraryID: archiveLib.ID, PathPrefix: "Device import", SessionID: grantSession,
		DeviceID: grantDevice, ProfileID: grantProfile,
	}, filter, now)
	if err != nil {
		t.Fatal(err)
	}
	local := stageGrantUpload(t, st, grant, "d.jpg", []byte("x"), filter, now)
	if _, err := st.CommitMediaUploadUnderGrant(ctx, archive, local.ID, "", filter, now); err == nil {
		t.Fatal("archive grant committed a library-local upload")
	}
}

func TestMediaUploadGrantVerifyRefusals(t *testing.T) {
	st, _, filter := mediaUploadFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	grant, token := mintGrant(t, st, filter, now)

	cases := []struct {
		name    string
		token   string
		session store.SessionID
		device  store.DeviceID
		profile store.ProfileID
		at      time.Time
	}{
		{"garbage", "bfug_nope", grantSession, grantDevice, grantProfile, now},
		{"wrong secret", flipLastHex(token), grantSession, grantDevice, grantProfile, now},
		{"other session", token, "session-other", grantDevice, grantProfile, now},
		{"other device", token, grantSession, "device-other", grantProfile, now},
		{"other profile", token, grantSession, grantDevice, "profile-other", now},
		{"expired", token, grantSession, grantDevice, grantProfile, grant.ExpiresAt.Add(time.Second)},
	}
	for _, tc := range cases {
		if _, err := st.VerifyMediaUploadGrant(ctx, tc.token, tc.session, tc.device, tc.profile, tc.at); !errors.Is(err, store.ErrMediaUploadGrantInvalid) {
			t.Errorf("%s: err = %v, want ErrMediaUploadGrantInvalid", tc.name, err)
		}
	}

	revoked, err := st.RevokeMediaUploadGrant(ctx, grant.ID, now.Add(time.Minute))
	if err != nil || revoked.RevokedAt.IsZero() || revoked.Active(now.Add(time.Hour)) {
		t.Fatalf("RevokeMediaUploadGrant = %+v, %v", revoked, err)
	}
	if again, err := st.RevokeMediaUploadGrant(ctx, grant.ID, now.Add(time.Hour)); err != nil || !again.RevokedAt.Equal(revoked.RevokedAt) {
		t.Fatalf("second revoke = %+v, %v", again, err)
	}
	if _, err := st.VerifyMediaUploadGrant(ctx, token, grantSession, grantDevice, grantProfile, now.Add(time.Hour)); !errors.Is(err, store.ErrMediaUploadGrantInvalid) {
		t.Fatalf("revoked verify = %v", err)
	}
	if _, err := st.RevokeMediaUploadGrant(ctx, "0000000000000000", now); err == nil {
		t.Fatal("revoking an unknown grant succeeded")
	}
}

func TestMediaUploadGrantMintRefusals(t *testing.T) {
	st, _, filter := mediaUploadFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	base := store.MediaUploadGrantRequest{
		LibraryID: "library-local", PathPrefix: "Device import", SessionID: grantSession,
		DeviceID: grantDevice, ProfileID: grantProfile,
	}
	bad := map[string]func(*store.MediaUploadGrantRequest){
		"no device":     func(r *store.MediaUploadGrantRequest) { r.DeviceID = "" },
		"no prefix":     func(r *store.MediaUploadGrantRequest) { r.PathPrefix = "  " },
		"escape prefix": func(r *store.MediaUploadGrantRequest) { r.PathPrefix = "../x" },
		"long ttl":      func(r *store.MediaUploadGrantRequest) { r.TTL = store.MaxMediaUploadGrantTTL + time.Hour },
		"hidden lib":    func(r *store.MediaUploadGrantRequest) { r.LibraryID = "library-missing" },
	}
	for name, mutate := range bad {
		req := base
		mutate(&req)
		if _, _, err := st.CreateMediaUploadGrant(ctx, req, filter, now); err == nil {
			t.Errorf("%s: mint succeeded", name)
		}
	}
	if _, _, err := st.CreateMediaUploadGrant(ctx, base, store.LibraryFilter{AllowedIDs: []store.LibraryID{"library-archive"}}, now); err == nil {
		t.Error("mint for a Library outside the caller's filter succeeded")
	}

	for _, backing := range []struct{ custodial, encrypted bool }{{true, false}, {false, true}} {
		if err := st.SetLibraryBacking(ctx, "library-local", backing.custodial, backing.encrypted); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.CreateMediaUploadGrant(ctx, base, filter, now); err == nil {
			t.Errorf("mint for backing %+v succeeded", backing)
		}
	}
}

func TestMediaUploadGrantRefusedAfterLibraryTurnsCustodial(t *testing.T) {
	st, _, filter := mediaUploadFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	grant, _ := mintGrant(t, st, filter, now)
	upload := stageGrantUpload(t, st, grant, "a.jpg", []byte("x"), filter, now)
	if err := st.SetLibraryBacking(ctx, "library-local", true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMediaUploadUnderGrant(ctx, grant, "b.jpg", "", 1, filter, now); err == nil {
		t.Error("grant staged into a custodial Library")
	}
	if _, err := st.CommitMediaUploadUnderGrant(ctx, grant, upload.ID, "", filter, now); err == nil {
		t.Error("grant committed into a custodial Library")
	}
}

func flipLastHex(token string) string {
	last := "0"
	if strings.HasSuffix(token, "0") {
		last = "1"
	}
	return token[:len(token)-1] + last
}
