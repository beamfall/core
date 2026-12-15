package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func TestLeavingSoonDeadlinesEndpoint(t *testing.T) {
	srv, st := newTestServerWithStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	call := func(setup func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/leaving-soon/deadlines", nil)
		req.RemoteAddr = "127.0.0.1:5000"
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Anonymous request -> 401.
	if rec := call(nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon status = %d, want 401", rec.Code)
	}

	// API token / non-profile session -> 403.
	_, adminToken, err := st.CreateAPIToken(ctx, "wrong-tier-ops", now)
	if err != nil {
		t.Fatalf("CreateAPIToken: %v", err)
	}
	if rec := call(func(r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+adminToken)
	}); rec.Code != http.StatusForbidden {
		t.Fatalf("api token status = %d, want 403", rec.Code)
	}

	// Viewer session when no retention rules exist -> enabled=false, deadlines={}.
	rec := call(authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer status = %d: %s", rec.Code, rec.Body.String())
	}
	var resp leavingSoonDeadlinesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Enabled || len(resp.Deadlines) != 0 {
		t.Fatalf("fresh response = %+v, want disabled empty", resp)
	}

	// Create a retention rule on library-local and sweep so media-alpha becomes a candidate.
	rule, err := st.CreateRetentionRule(ctx, store.RetentionRule{
		Name:                "Leaving soon",
		SourceExpr:          `{"kind":"all-items"}`,
		TargetLibraryID:     "library-local",
		GraceDays:           7,
		RevealedAtAuthoring: true,
	}, now)
	if err != nil {
		t.Fatalf("CreateRetentionRule: %v", err)
	}
	if trashed, skipped, err := st.ApplyRetentionRules(ctx, now); err != nil || skipped || trashed != 0 {
		t.Fatalf("ApplyRetentionRules trashed=%d skipped=%v err=%v", trashed, skipped, err)
	}

	// Restricted library rule should stay hidden for unrevealed viewer.
	restrictedLib, err := st.CreateLibrary(ctx, "Restricted Leaving Soon", true, "", "profile-default")
	if err != nil {
		t.Fatalf("CreateLibrary restricted: %v", err)
	}
	restrictedMedia, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:           restrictedLib.ID,
		Path:                "/media/restricted/secret-ls.mp4",
		Title:               "Secret Item",
		Container:           "mp4",
		Codec:               "h264",
		ContentFingerprint:  "sha256:secret-ls",
		Class:               store.MediaClassVideo,
		DurationSecondsHint: 120,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile restricted: %v", err)
	}
	if _, err := st.CreateRetentionRule(ctx, store.RetentionRule{
		Name:                "Restricted rule",
		SourceExpr:          `{"kind":"all-items"}`,
		TargetLibraryID:     restrictedLib.ID,
		GraceDays:           3,
		RevealedAtAuthoring: true,
	}, now); err != nil {
		t.Fatalf("CreateRetentionRule restricted: %v", err)
	}
	if _, _, err := st.ApplyRetentionRules(ctx, now); err != nil {
		t.Fatalf("ApplyRetentionRules 2: %v", err)
	}

	// Unrevealed viewer sees library-local deadline (2026-12-22T12:00:00Z), not restrictedMedia.
	rec = call(authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer active status = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode active response: %v", err)
	}
	if !resp.Enabled {
		t.Fatal("expected enabled=true")
	}
	wantAlpha := now.Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if resp.Deadlines["media-alpha"] != wantAlpha {
		t.Fatalf("deadlines[media-alpha] = %q, want %q (all=%v)", resp.Deadlines["media-alpha"], wantAlpha, resp.Deadlines)
	}
	if _, ok := resp.Deadlines[string(restrictedMedia.ID)]; ok {
		t.Fatalf("unrevealed viewer leaked restricted deadline for %s", restrictedMedia.ID)
	}

	// Revealed viewer sees the restricted library's deadline too.
	rec = call(authorizeRevealed)
	if rec.Code != http.StatusOK {
		t.Fatalf("revealed status = %d: %s", rec.Code, rec.Body.String())
	}
	resp = leavingSoonDeadlinesResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode revealed response: %v", err)
	}
	wantRestricted := now.Add(3 * 24 * time.Hour).UTC().Format(time.RFC3339)
	if resp.Deadlines[string(restrictedMedia.ID)] != wantRestricted {
		t.Fatalf("revealed deadlines[%s] = %q, want %q", restrictedMedia.ID, resp.Deadlines[string(restrictedMedia.ID)], wantRestricted)
	}

	// Held item disappears from deadlines.
	if err := st.SetRetentionCandidateHold(ctx, rule.ID, "media-alpha", true, store.LibraryFilter{AllLibraries: true, Revealed: true}, now); err != nil {
		t.Fatalf("SetRetentionCandidateHold: %v", err)
	}
	rec = call(authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer held status = %d: %s", rec.Code, rec.Body.String())
	}
	resp = leavingSoonDeadlinesResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode held response: %v", err)
	}
	if !resp.Enabled {
		t.Fatal("expected enabled=true even when active candidate is held")
	}
	if _, ok := resp.Deadlines["media-alpha"]; ok {
		t.Fatalf("held media-alpha still present in deadlines: %v", resp.Deadlines)
	}
}
