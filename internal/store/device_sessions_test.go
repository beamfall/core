package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestSignedInDeviceIDsDropsSignedOutDevices covers CORE-1607: a device whose
// session was terminated (sign-out) is no longer signed in, though it is not
// revoked; an expired session still counts because the device can renew it.
func TestSignedInDeviceIDsDropsSignedOutDevices(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now().UTC()
	for _, d := range []struct {
		device, session string
		expires         time.Time
	}{
		{"device-in", "session-in", now.Add(time.Hour)},
		{"device-lapsed", "session-lapsed", now.Add(-time.Hour)},
		{"device-out", "session-out", now.Add(time.Hour)},
	} {
		if err := st.EnrollDevice(ctx,
			Device{ID: DeviceID(d.device), Name: "Browser", Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("s")},
			Session{ID: SessionID(d.session), DeviceID: DeviceID(d.device), ProfileID: "profile-default", ExpiresAt: d.expires},
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.TerminateSession(ctx, "session-out"); err != nil {
		t.Fatal(err)
	}
	signedIn, err := st.SignedInDeviceIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !signedIn["device-in"] || !signedIn["device-lapsed"] || signedIn["device-out"] {
		t.Fatalf("signed-in devices = %v, want device-in and device-lapsed only", signedIn)
	}
}

func TestDeviceTranscodeSessionIDs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := openSeeded(t)
	const device DeviceID = "device-transcode-ids"
	const authOnly SessionID = "session-auth-only"
	const both SessionID = "session-both"
	const grantOnly SessionID = "session-grant-only"
	now := time.Now()
	if err := st.EnrollDevice(ctx,
		Device{ID: device, Name: "Browser", Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("s")},
		Session{ID: authOnly, DeviceID: device, ProfileID: "profile-default", ExpiresAt: now.Add(-time.Hour)},
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO auth_session (id, device_id, profile_id) VALUES (?, ?, ?)`, both, device, "profile-default"); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []struct {
		session SessionID
		device  DeviceID
		target  string
	}{
		{both, device, "media-direct"},
		{grantOnly, device, "media-direct"},
		{grantOnly, device, "media-hls"},
		{"session-unrelated", "device-tv", "media-hls"},
	} {
		if err := st.RecordStreamToken(ctx, grant.session, "profile-default", grant.device, grant.target, "unavailable-media", true, now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RevokeDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	ids, err := st.DeviceTranscodeSessionIDs(ctx, device)
	if want := []SessionID{authOnly, both, grantOnly}; err != nil || !slices.Equal(ids, want) {
		t.Fatalf("DeviceTranscodeSessionIDs = %v, %v, want %v", ids, err, want)
	}
}

func TestDeviceTranscodeSessionIDsUseCoveringIndexes(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	for _, lookup := range []struct {
		table, query, index string
		db                  *sql.DB
	}{
		{"stream_token_ledger", deviceGrantSessionIDsSQL, "idx_stream_token_ledger_device_session", st.eventsR},
		{"auth_session", deviceAuthSessionIDsSQL, "idx_auth_session_device_id", st.catalogR},
	} {
		t.Run(lookup.table, func(t *testing.T) {
			rows, err := lookup.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+lookup.query, "device-tv")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var plan []string
			for rows.Next() {
				var id, parent, unused int
				var detail string
				if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
					t.Fatal(err)
				}
				plan = append(plan, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			want := "SEARCH " + lookup.table + " USING COVERING INDEX " + lookup.index + " (device_id=?)"
			if !slices.ContainsFunc(plan, func(detail string) bool { return strings.HasPrefix(detail, want) }) {
				t.Fatalf("query plan = %q, want %q", plan, want)
			}
		})
	}
}
