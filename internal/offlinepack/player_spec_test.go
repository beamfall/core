package offlinepack

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/store"
)

// TestManifestPlayerSpecRidesOnlyWhenAsked covers ADR-0246 §4.3: the
// manifest carries the item's Player Spec only for a client that declared
// ManifestPlayerSpec, since earlier kits reject an unknown item key.
func TestManifestPlayerSpecRidesOnlyWhenAsked(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	var resolved []store.MediaID
	svc.SetPlayerSpecResolver(func(_ context.Context, _ auth.Scope, media store.Media) playerspec.OfflineSpec {
		resolved = append(resolved, media.ID)
		spec := playerspec.ResolvedPlayerSpec{SchemaVersion: playerspec.SchemaVersion}
		spec.Ref.PresetsVersion = playerspec.PresetsVersion
		spec.Ref.Digest = "digest-alpha"
		return playerspec.OfflineSpec{SchemaVersion: playerspec.SchemaVersion, PresetsVersion: playerspec.PresetsVersion, Spec: spec}
	})

	for _, parts := range []bool{false, true} {
		pack, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{
			TargetKind: TargetKindMedia, TargetRef: "media-alpha", ManifestParts: parts,
		})
		if err != nil {
			t.Fatalf("BuildPack(parts=%v): %v", parts, err)
		}
		if _, ok := rawManifestItems(t, pack.Manifest)[0]["player_spec"]; ok {
			t.Fatalf("manifest (parts=%v) carries player_spec without ManifestPlayerSpec", parts)
		}
	}
	if len(resolved) != 0 {
		t.Fatalf("resolver ran for %v without ManifestPlayerSpec", resolved)
	}

	pack, err := svc.BuildPack(context.Background(), scope, BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha", ManifestPlayerSpec: true,
	})
	if err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	var got playerspec.OfflineSpec
	if err := json.Unmarshal(rawManifestItems(t, pack.Manifest)[0]["player_spec"], &got); err != nil {
		t.Fatalf("player_spec: %v", err)
	}
	if got.SchemaVersion != playerspec.SchemaVersion || got.PresetsVersion != playerspec.PresetsVersion || got.Spec.Ref.Digest != "digest-alpha" {
		t.Fatalf("player_spec = %+v", got)
	}
	if len(resolved) != 1 || resolved[0] != "media-alpha" {
		t.Fatalf("resolved = %v, want media-alpha once", resolved)
	}
}

func TestManifestPartsRejectsPlayerSpecOffPartZero(t *testing.T) {
	spec := &playerspec.OfflineSpec{SchemaVersion: playerspec.SchemaVersion}
	if !validManifestParts(ManifestItem{PartOrdinal: 0, PlayerSpec: spec}) {
		t.Fatal("Part 0 Player Spec rejected")
	}
	if validManifestParts(ManifestItem{PartOrdinal: 1, PlayerSpec: spec}) {
		t.Fatal("Part 1 Player Spec accepted")
	}
}
