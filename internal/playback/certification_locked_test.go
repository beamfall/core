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

// TestLockedCeilingTitleRefusedPlaybackInfo: a "locked" ceiling keeps an
// over-limit title visible in browse so a client can draw the lock, but core
// must still refuse to negotiate playback or mint stream tokens for it
// (CORE-4554). An at-or-below-ceiling title stays playable.
func TestLockedCeilingTitleRefusedPlaybackInfo(t *testing.T) {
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
	for _, cert := range []string{"low", "high"} {
		path := filepath.Join(t.TempDir(), "item-"+cert+".mp4")
		if err := os.WriteFile(path, []byte("beamfall bytes "+cert), 0o600); err != nil {
			t.Fatal(err)
		}
		media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
			LibraryID: library.ID, Path: path, Title: "item-" + cert,
			Container: "mp4", Codec: "h264", ContentFingerprint: "fp-locked-" + cert,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetMediaFields(ctx, media.ID, []store.MediaField{
			{Name: "certification", Type: store.EntityFieldText, Text: cert},
		}); err != nil {
			t.Fatal(err)
		}
		ids[cert] = media.ID
	}
	if _, err := st.SetProfileCertificationCeiling(ctx, "profile-managed", store.ProfileCertificationCeiling{
		PluginID: "filmtv", Ceiling: "low", FilterVisibility: "locked",
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	service := NewService(st, tokens, func() time.Time { return now })
	direct := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}
	scope, err := authService.Scope(ctx, "session-managed")
	if err != nil {
		t.Fatal(err)
	}

	// Locked mode: the over-limit title is browsable (flagged), not hidden.
	items, err := st.SourceItems(ctx, scope.LibraryFilter(), store.SourceQuery{Kind: "all-items", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	browsed := map[store.MediaID]bool{}
	for _, item := range items {
		browsed[item.ID] = true
	}
	if !browsed[ids["high"]] {
		t.Fatal("locked-mode fixture is not browsable; the test would not exercise the playback gate")
	}

	low, err := service.Info(ctx, scope, InfoRequest{MediaID: string(ids["low"]), CapabilityProfile: direct})
	if err != nil {
		t.Fatal(err)
	}
	if low.Decision == "unavailable" {
		t.Fatal("at-ceiling title refused playback")
	}
	high, err := service.Info(ctx, scope, InfoRequest{MediaID: string(ids["high"]), CapabilityProfile: direct})
	if err != nil {
		t.Fatal(err)
	}
	if high.Decision != "unavailable" {
		t.Fatalf("over-limit locked title negotiated playback: decision %q", high.Decision)
	}
}
