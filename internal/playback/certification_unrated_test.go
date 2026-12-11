package playback

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// TestUnratedTitleDeniedToCeilingBoundProfileInBrowseAndPlayback is the
// ADR-0087 §3 enforcement test (2026-07-05 amendment): for a ceiling-bound
// managed Profile an unrated title counts as over the ceiling, so the server
// drops it from browse and refuses it at playback. Only the audited
// allowUnrated setting re-admits it, and never an above-ceiling title.
func TestUnratedTitleDeniedToCeilingBoundProfileInBrowseAndPlayback(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	authService := auth.NewService(st)
	authService.SetCertificationScales(map[string][]string{"filmtv": {"low", "mid", "high"}})

	library, err := st.CreateLibrary(ctx, "Films", false, "filmtv", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetProfileLibraries(ctx, "profile-managed", []store.LibraryID{"library-local", library.ID}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]store.MediaID{}
	for _, cert := range []string{"low", "high", ""} {
		name := "item-" + cert
		path := filepath.Join(t.TempDir(), name+".mp4")
		if err := os.WriteFile(path, []byte("beamfall bytes "+cert), 0o600); err != nil {
			t.Fatal(err)
		}
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: path, Title: name,
			Container: "mp4", Codec: "h264", ContentFingerprint: "fp-" + name,
		})
		if err != nil {
			t.Fatal(err)
		}
		if cert != "" {
			if err := st.SetMediaFields(ctx, media.ID, []store.MediaField{
				{Name: "certification", Type: store.EntityFieldText, Text: cert},
			}); err != nil {
				t.Fatal(err)
			}
		}
		ids[cert] = media.ID
	}

	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	service := NewService(st, tokens, func() time.Time { return now })
	direct := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}

	check := func(allowUnrated bool, want map[string]bool) {
		t.Helper()
		if _, err := st.SetProfileCertificationCeiling(ctx, "profile-managed", store.ProfileCertificationCeiling{
			PluginID: "filmtv", Ceiling: "low", AllowUnrated: allowUnrated,
		}); err != nil {
			t.Fatal(err)
		}
		scope, err := authService.Scope(ctx, "session-managed")
		if err != nil {
			t.Fatalf("Scope returned error: %v", err)
		}
		items, err := st.SourceItems(ctx, scope.LibraryFilter(), store.SourceQuery{Kind: "all-items", Limit: 50})
		if err != nil {
			t.Fatalf("SourceItems returned error: %v", err)
		}
		browsed := map[store.MediaID]bool{}
		for _, item := range items {
			browsed[item.ID] = true
		}
		for cert, wantAllowed := range want {
			if browsed[ids[cert]] != wantAllowed {
				t.Errorf("allowUnrated=%v: %q title in browse = %v, want %v", allowUnrated, cert, browsed[ids[cert]], wantAllowed)
			}
			resp, err := service.Info(ctx, scope, InfoRequest{MediaID: string(ids[cert]), CapabilityProfile: direct})
			if err != nil {
				t.Fatalf("Info(%q) returned error: %v", cert, err)
			}
			if playable := resp.Decision != "unavailable"; playable != wantAllowed {
				t.Errorf("allowUnrated=%v: %q title playback decision = %q, want playable %v", allowUnrated, cert, resp.Decision, wantAllowed)
			}
		}
	}

	check(false, map[string]bool{"low": true, "high": false, "": false})
	check(true, map[string]bool{"low": true, "high": false, "": true})
}
