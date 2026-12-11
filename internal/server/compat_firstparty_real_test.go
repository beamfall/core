package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/capabilities"
	"github.com/beamfall/core/internal/store"
)

// realFirstPartyBuildsEnv names an assembled beamfall.first-party-builds/v1
// manifest produced by the client release pipelines
// (script/first-party-builds-real-check.sh builds one from the apple and
// android client_build_identity.py scripts). Unset, the test skips.
const realFirstPartyBuildsEnv = "BEAMFALL_REAL_FIRST_PARTY_BUILDS"

// TestRealClientBuildRecordsEnrollAndPassTheHandshake covers CORE-1892 and the
// end-to-end criterion of CORE-1938: a Core linked with the manifest the
// client pipelines emit enrolls every build in it with the exact contract that
// build presents, and its handshake is servable.
func TestRealClientBuildRecordsEnrollAndPassTheHandshake(t *testing.T) {
	path := os.Getenv(realFirstPartyBuildsEnv)
	if path == "" {
		t.Skipf("%s not set", realFirstPartyBuildsEnv)
	}
	data, err := os.ReadFile(filepath.Clean(path)) // #nosec G304 G703 -- the path is the operator-supplied test manifest.
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Builds []struct {
			BuildID       string   `json:"buildID"`
			Surface       string   `json:"surface"`
			ArtifactHash  string   `json:"artifactHash"`
			Roles         []string `json:"roles"`
			Distributions []string `json:"distributions"`
		} `json:"builds"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Builds) == 0 {
		t.Fatal("manifest lists no builds")
	}
	encoded, err := capabilities.EncodeFirstPartyBuildManifest(data)
	if err != nil {
		t.Fatalf("EncodeFirstPartyBuildManifest: %v", err)
	}
	restore := capabilities.FirstPartyBuildManifest
	t.Cleanup(func() { capabilities.FirstPartyBuildManifest = restore })
	capabilities.FirstPartyBuildManifest = encoded

	srv, _ := newTestServerWithStore(t)
	for _, build := range manifest.Builds {
		t.Run(build.BuildID, func(t *testing.T) {
			if len(build.Roles) == 0 || len(build.Distributions) == 0 {
				t.Fatal("build lists no role or distribution")
			}
			contract := compatTestContract(build.Surface)
			contract.BuildID = build.BuildID
			contract.ArtifactHash = build.ArtifactHash

			bound := enrollFirstPartyDeviceIn(t, srv, capabilities.EnrollmentRole(build.Roles[0]), build.Distributions[0], &contract)
			response := compatHandshakeRecord(t, srv, contract, bound.authorize)
			if response.Decision != string(capabilities.DecisionCompatible) && response.Decision != string(capabilities.DecisionDegraded) {
				t.Fatalf("handshake = %+v, want servable", response)
			}
			assertDeviceBuilds(t, srv, bound.DeviceID, map[store.DeviceSurface]string{store.DeviceSurface(build.Surface): build.BuildID})

			tampered := contract
			tampered.ArtifactHash = compatTestArtifactHash("tampered")
			sibling := enrollFirstPartyDeviceIn(t, srv, capabilities.EnrollmentRole(build.Roles[0]), build.Distributions[0], nil)
			assertUnknownBuild(t, compatHandshakeRecord(t, srv, tampered, sibling.authorize))
		})
	}
}
