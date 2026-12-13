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

// TestInfoRefusesAboveCeilingTitleInBothVisibilityModes proves CORE-4554 for
// the playback-info path: a ceiling-bound Profile gets no stream for an
// above-ceiling title whether the ceiling hides it or only locks it.
func TestInfoRefusesAboveCeilingTitleInBothVisibilityModes(t *testing.T) {
	for _, mode := range []string{"hide", "locked"} {
		t.Run(mode, func(t *testing.T) {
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
				path := filepath.Join(t.TempDir(), cert+".mp4")
				if err := os.WriteFile(path, []byte("bytes "+cert), 0o600); err != nil {
					t.Fatal(err)
				}
				media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
					LibraryID: library.ID, Path: path, Title: cert,
					Container: "mp4", Codec: "h264", ContentFingerprint: "fp-" + cert,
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
				PluginID: "filmtv", Ceiling: "low", FilterVisibility: mode,
			}); err != nil {
				t.Fatal(err)
			}
			scope, err := authService.Scope(ctx, "session-managed")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Unix(100, 0).UTC()
			service := NewService(st, streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now }), func() time.Time { return now })
			direct := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}
			for cert, wantPlayable := range map[string]bool{"low": true, "high": false} {
				resp, err := service.Info(ctx, scope, InfoRequest{MediaID: string(ids[cert]), CapabilityProfile: direct})
				if err != nil {
					t.Fatalf("Info(%s): %v", cert, err)
				}
				if playable := resp.Decision != "unavailable"; playable != wantPlayable {
					t.Errorf("%s mode: %s decision = %q, want playable %v", mode, cert, resp.Decision, wantPlayable)
				}
			}
		})
	}
}
