package graph

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

const ownerPolicyProfilesQuery = `query Profiles { profiles { id transcodeAllowed preferredSubtitleLanguages } }`

// ownerPolicyRows reads the profiles query and returns each row's raw fields by
// Profile ID, so a test can tell an omitted field from a null or false one.
func ownerPolicyRows(t *testing.T, handler *Handler, authorize func(*http.Request)) map[string]map[string]json.RawMessage {
	t.Helper()
	resp := postGraphJSON(t, handler, authorize, ownerPolicyProfilesQuery, nil)
	if len(resp.Errors) != 0 {
		t.Fatalf("profiles errors = %#v", resp.Errors)
	}
	var rows []map[string]json.RawMessage
	mustUnmarshal(t, resp.Data["profiles"], &rows)
	byID := make(map[string]map[string]json.RawMessage, len(rows))
	for _, row := range rows {
		var id string
		mustUnmarshal(t, row["id"], &id)
		byID[id] = row
	}
	if len(byID) == 0 {
		t.Fatal("profiles returned no rows")
	}
	return byID
}

// seedOwnerPolicyProfile gives profile-managed a converting permission and an
// ordered subtitle preference an owner read can be checked against.
func seedOwnerPolicyProfile(t *testing.T, st *store.Store) {
	t.Helper()
	transcode := false
	languages := []string{"fr", "en"}
	if _, err := st.UpdateProfileSettings(t.Context(), "profile-managed", store.ProfileSettings{
		TranscodeAllowed:  &transcode,
		SubtitleLanguages: &languages,
	}); err != nil {
		t.Fatalf("seed profile-managed settings: %v", err)
	}
}

// TestProfilesOwnerOnlyPolicyFieldsContract pins CORE-2886's read rule: the
// profiles query serves transcodeAllowed and preferredSubtitleLanguages only to
// the server owner. A Manager with an open Admin Session that is not the owner,
// and the Profile itself on a viewer session, get both fields omitted.
func TestProfilesOwnerOnlyPolicyFieldsContract(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	seedOwnerPolicyProfile(t, st)

	assertOmitted := func(who string, rows map[string]map[string]json.RawMessage) {
		t.Helper()
		for id, row := range rows {
			for _, field := range []string{"transcodeAllowed", "preferredSubtitleLanguages"} {
				if raw, ok := row[field]; ok && string(raw) != "null" {
					t.Fatalf("%s read %s.%s = %s, want omitted or null", who, id, field, raw)
				}
			}
		}
	}

	// No owner designated: an Admin Session is not the owner.
	assertOmitted("admin session without an owner", ownerPolicyRows(t, handler, authorizeManager))

	// The owner is another adult: the Manager's Admin Session and the Profile
	// itself still read nothing.
	heir, err := st.CreateProfile(t.Context(), "Heir", store.ProfileAdult, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatalf("create heir: %v", err)
	}
	if err := st.SetProfileOwner(t.Context(), heir.ID); err != nil {
		t.Fatalf("designate heir owner: %v", err)
	}
	assertOmitted("non-owner manager admin session", ownerPolicyRows(t, handler, authorizeManager))
	assertOmitted("the Profile itself", ownerPolicyRows(t, handler, authorizeViewer))

	// The caller's Profile is the owner: both fields are served for every Profile.
	if err := st.SetProfileOwner(t.Context(), "profile-default"); err != nil {
		t.Fatalf("designate profile-default owner: %v", err)
	}
	rows := ownerPolicyRows(t, handler, authorizeManager)
	managed, ok := rows["profile-managed"]
	if !ok {
		t.Fatalf("owner profiles read has no profile-managed row: %v", rows)
	}
	var transcode *bool
	var languages []string
	mustUnmarshal(t, managed["transcodeAllowed"], &transcode)
	mustUnmarshal(t, managed["preferredSubtitleLanguages"], &languages)
	if transcode == nil || *transcode {
		t.Fatalf("owner read transcodeAllowed = %v, want false", transcode)
	}
	if !slices.Equal(languages, []string{"fr", "en"}) {
		t.Fatalf("owner read preferredSubtitleLanguages = %v, want [fr en]", languages)
	}
	if raw := rows[string(heir.ID)]["preferredSubtitleLanguages"]; string(raw) != "[]" {
		t.Fatalf("owner read of a Profile with no preference = %s, want []", raw)
	}
}

// TestNonOwnerCannotWriteOwnerOnlyProfilePolicy pins CORE-2886's write rule:
// updateProfile and createProfile refuse a converting permission, or another
// Profile's subtitle languages, from a caller that is not the owner, and leave
// the stored values unchanged. With no owner designated an adult Manager still
// holds an Admin Session, so the resolver's owner check is what refuses; once
// another Profile owns the server the Admin Session gate refuses first. The
// owner's write goes through.
func TestNonOwnerCannotWriteOwnerOnlyProfilePolicy(t *testing.T) {
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	seedOwnerPolicyProfile(t, st)

	const update = `mutation UpdateProfile($profileID: String!, $transcodeAllowed: Boolean, $subtitleLanguages: [String!]) { updateProfile(profileID: $profileID, transcodeAllowed: $transcodeAllowed, subtitleLanguages: $subtitleLanguages) { id transcodeAllowed subtitleLanguages } }`
	const create = `mutation CreateProfile($name: String!, $kind: String!, $transcodeAllowed: Boolean, $subtitleLanguages: [String!]) { createProfile(name: $name, kind: $kind, transcodeAllowed: $transcodeAllowed, subtitleLanguages: $subtitleLanguages) { id } }`
	refusals := map[string]struct {
		query     string
		variables map[string]any
	}{
		"transcodeAllowed":          {update, map[string]any{"profileID": "profile-managed", "transcodeAllowed": true}},
		"own transcodeAllowed":      {update, map[string]any{"profileID": "profile-default", "transcodeAllowed": false}},
		"another's subtitles":       {update, map[string]any{"profileID": "profile-managed", "subtitleLanguages": []string{"de"}}},
		"createProfile transcoding": {create, map[string]any{"name": "Guest", "kind": "adult", "transcodeAllowed": false}},
		"createProfile subtitles":   {create, map[string]any{"name": "Guest", "kind": "adult", "subtitleLanguages": []string{"de"}}},
	}
	assertRefused := func(phase, wantMessage string) {
		t.Helper()
		for name, tc := range refusals {
			resp := postGraphJSON(t, handler, authorizeManager, tc.query, tc.variables)
			if len(resp.Errors) == 0 || resp.Errors[0].Extensions.Code != ErrorCodeForbidden ||
				(wantMessage != "" && resp.Errors[0].Message != wantMessage) {
				t.Fatalf("%s, %s: errors = %#v, want FORBIDDEN %q", phase, name, resp.Errors, wantMessage)
			}
		}
		managed, err := st.Profile(t.Context(), "profile-managed")
		if err != nil {
			t.Fatal(err)
		}
		if managed.TranscodeAllowed || !slices.Equal(managed.SubtitleLanguages, []string{"fr", "en"}) {
			t.Fatalf("%s: refused writes changed profile-managed: transcode=%v subtitles=%v", phase, managed.TranscodeAllowed, managed.SubtitleLanguages)
		}
		profiles, err := st.Profiles(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(profiles, func(p store.Profile) bool { return p.Name == "Guest" }) {
			t.Fatalf("%s: refused createProfile still created the Profile", phase)
		}
	}

	assertRefused("admin session without an owner", serverOwnerRequiredMessage)

	heir, err := st.CreateProfile(t.Context(), "Heir", store.ProfileAdult, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatalf("create heir: %v", err)
	}
	if err := st.SetProfileOwner(t.Context(), heir.ID); err != nil {
		t.Fatalf("designate heir owner: %v", err)
	}
	assertRefused("another Profile owns the server", "")

	if err := st.SetProfileOwner(t.Context(), "profile-default"); err != nil {
		t.Fatalf("designate profile-default owner: %v", err)
	}
	openManagerAdminSession(t, st) // a transfer closes Admin Sessions
	resp := postGraphJSON(t, handler, authorizeManager, update, map[string]any{
		"profileID": "profile-managed", "transcodeAllowed": true, "subtitleLanguages": []string{"de"},
	})
	if len(resp.Errors) != 0 {
		t.Fatalf("owner updateProfile errors = %#v", resp.Errors)
	}
	var info ProfileInfo
	mustUnmarshal(t, resp.Data["updateProfile"], &info)
	if !info.TranscodeAllowed || !slices.Equal(info.SubtitleLanguages, []string{"de"}) {
		t.Fatalf("owner updateProfile = %#v, want transcode true, subtitles [de]", info)
	}
}
