#!/usr/bin/env python3
from __future__ import annotations

import importlib.util
from pathlib import Path
import sys
import tempfile
import unittest


sys.dont_write_bytecode = True
SCRIPT = Path(__file__).with_name("live-tv-store-policy.py")
SPEC = importlib.util.spec_from_file_location("live_tv_store_policy", SCRIPT)
assert SPEC and SPEC.loader
POLICY = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(POLICY)

# The production live tune composition the policy requires (CORE-4128).
PROVED_PRODUCTION = (
    'func wire() { srv.SetLiveTune(handler); info.SetLiveTuner(tuner); '
    'target := streamtoken.TargetMediaLive; path := "/api/media/live/"; '
    'srv.SetLiveRead(wired); graph.SetLiveLibraryServer(providers) }\n'
)


class LiveTVStorePolicyTest(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        root = Path(self.temp.name)
        self.core = root / "core"
        self.plugin = root / "plugin-livetv"
        self.apple = root / "apple"
        self.android = root / "android"
        self.write_valid_fixture()

    def tearDown(self) -> None:
        self.temp.cleanup()

    def write(self, root: Path, relative: str, text: str) -> None:
        path = root / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text, encoding="utf-8")

    def write_valid_fixture(self) -> None:
        self.write(self.core, "testing/features.yaml", """features:
  - id: live-tv
    summary: Core-normalized Live Sources with server-proxied playback, no provider setup and no plugin-owned layouts.
    adr: ["0244", "0050"]
    distributions:
      web: [web]
      tvos: [app-store]
      androidtv: [google-play, direct]
      iphone: [app-store]
      iphoneduo: [app-store]
      ipad: [app-store]
      androidmobile: [google-play, direct]
      macos: [app-store, direct]
      windows: [direct]
""")
        self.write(self.core, "internal/server/server.go",
                   '// `live-read-v1` is reserved and MUST NOT be advertised before proof.\n'
                   'var serverFeatures = []string{"scan-preview"}\n')
        self.write(self.core, "internal/graph/graph_live.go",
                   'type LiveSourceInfo struct{}\ntype ScheduleSlotInfo struct{}\ntype LiveScheduleInfo struct{}\n')
        self.write(
            self.core,
            "internal/graph/graph_dispatch.go",
            '"livesources": newFieldHandler("liveSources", "liveSources", fieldRead, roleSession, 1),\n'
            '"liveschedule": newFieldHandler("liveSchedule", "liveSchedule", fieldRead, roleSession, 1),\n',
        )
        self.write(self.core, "cmd/beamfall/bundles.go", "package main\n")
        self.write(self.core, "cmd/beamfall/bundles_appstore_test.go", "package main\n")
        self.write(self.core, "cmd/beamfall/hooks_appstore.go", "//go:build beamfall_appstore\n")
        self.write(self.core, "cmd/beamfall/hooks.go", "//go:build !beamfall_appstore\n")
        self.write(self.core, "docs/architecture/store-normalized-live-playback.md",
                   "Amends: ADR-0050 §2.2/§2.3 and ADR-0244 D6\n"
                   "It requires no Premium entitlement. provider/source discovery and setup. "
                   "Clients must not add a `livetv` exception and fail closed. Core MUST advertise it in "
                   "/health.features only after the production binary supports the complete contract.\n")
        self.write(self.plugin, "bundle.go", 'StoreSensitivity: "acquisition-adjacent"\n')
        self.write(self.plugin, "README.md",
                   "App Store or Google Play clients never show a Library bound to this plugin.\n")
        self.write(self.apple, "Sources/BeamfallAppStorePolicy/OfficialPluginRegistry.swift",
                   'let deniedIDs: Set<String> = ["adult", "livetv"]\n'
                   'func isAllowed(pluginID: String?) {}\nfunc filter(_ document: Doc) {}\n')
        self.write(self.android, "kit/src/main/kotlin/com/beamfall/kit/StoreSurfacePolicy.kt",
                   'val blockedSensitivities = setOf("adult", "acquisition-adjacent")\n'
                   'val deniedIDs = setOf("adult", "livetv")\n'
                   'fun isAllowed(x: Any) = false\nfun filter(x: Any) = x\n')

    def audit(self) -> None:
        POLICY.audit(self.core, self.plugin, self.apple, self.android, True)

    def test_valid_fixture_passes(self) -> None:
        self.audit()

    def test_ledger_store_channel_drift_fails(self) -> None:
        path = self.core / "testing/features.yaml"
        path.write_text(path.read_text().replace("tvos: [app-store]", "tvos: [direct]"))
        with self.assertRaisesRegex(POLICY.PolicyError, "tvos must be"):
            self.audit()

    def test_ledger_adr_authority_drift_fails(self) -> None:
        path = self.core / "testing/features.yaml"
        path.write_text(path.read_text().replace(', "0050"', ""))
        with self.assertRaisesRegex(POLICY.PolicyError, "lost the amended ADR"):
            self.audit()

    def test_bundle_sensitivity_drift_fails(self) -> None:
        (self.plugin / "bundle.go").write_text('StoreSensitivity: "safe"\n')
        with self.assertRaisesRegex(POLICY.PolicyError, "not acquisition-adjacent"):
            self.audit()

    def test_core_appstore_dependency_drift_fails(self) -> None:
        (self.core / "cmd/beamfall/bundles.go").write_text('import "plugin-livetv"\n')
        with self.assertRaisesRegex(POLICY.PolicyError, "admits plugin-livetv"):
            self.audit()

    def test_live_read_authentication_drift_fails(self) -> None:
        path = self.core / "internal/graph/graph_dispatch.go"
        path.write_text(path.read_text().replace("roleSession", "roleNone", 1))
        with self.assertRaisesRegex(POLICY.PolicyError, "livesources is not an authenticated"):
            self.audit()

    def test_unproved_live_read_advertisement_fails(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text().replace(
            '{"scan-preview"}', '{"live-read-v1", "scan-preview"}',
        ))
        with self.assertRaisesRegex(POLICY.PolicyError, "without a production live tuner"):
            self.audit()

    def test_dynamic_unproved_live_read_advertisement_fails(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text() + 'serverFeatures = append(serverFeatures, "live-read-v1")\n')
        with self.assertRaisesRegex(POLICY.PolicyError, "without a production live tuner"):
            self.audit()

    def test_live_read_advertisement_without_live_route_fails(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text().replace(
            '{"scan-preview"}', '{"live-read-v1", "scan-preview"}',
        ))
        self.write(
            self.core,
            "internal/playback/live_source.go",
            "func wire() { srv.SetLiveTune(handler); info.SetLiveTuner(tuner) }\n",
        )
        with self.assertRaisesRegex(POLICY.PolicyError, "without binding its Live Source tune"):
            self.audit()

    def test_live_read_advertisement_without_end_to_end_proof_fails(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text().replace(
            '{"scan-preview"}', '{"live-read-v1", "scan-preview"}',
        ))
        self.write(
            self.core,
            "internal/playback/live_source.go",
            PROVED_PRODUCTION,
        )
        self.write_live_projection()
        with self.assertRaisesRegex(POLICY.PolicyError, "without TestLiveReadV1EndToEnd"):
            self.audit()

    def test_live_read_advertisement_without_composition_fails(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text().replace(
            '{"scan-preview"}', '{"live-read-v1", "scan-preview"}',
        ))
        self.write(
            self.core,
            "internal/playback/live_source.go",
            'func wire() { srv.SetLiveTune(handler); info.SetLiveTuner(tuner); '
            'target := streamtoken.TargetMediaLive; path := "/api/media/live/" }\n',
        )
        with self.assertRaisesRegex(POLICY.PolicyError, "without production composition wiring"):
            self.audit()

    def test_live_read_advertisement_without_projection_fails(self) -> None:
        self.advertise_with_production()
        with self.assertRaisesRegex(POLICY.PolicyError, "without the visible live Library projection"):
            self.audit()

    def test_live_library_projection_provider_field_fails(self) -> None:
        self.advertise_with_production()
        self.write_live_projection(field='PluginID string `json:"pluginID"`')
        with self.assertRaisesRegex(POLICY.PolicyError, "visible live Library wire exposes acquisition fields"):
            self.audit()

    def test_live_library_projection_authentication_drift_fails(self) -> None:
        self.advertise_with_production()
        self.write_live_projection(role="roleNone")
        with self.assertRaisesRegex(POLICY.PolicyError, "livelibraries is not an authenticated"):
            self.audit()

    def advertise_with_production(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text().replace(
            '{"scan-preview"}', '{"live-read-v1", "scan-preview"}',
        ))
        self.write(self.core, "internal/app/app.go", PROVED_PRODUCTION)

    def write_live_projection(self, field: str = 'ID string `json:"id"`', role: str = "roleSession") -> None:
        self.write(self.core, "internal/graph/graph_live_libraries.go",
                   f"type LiveLibraryInfo struct {{ {field} }}\n")
        with (self.core / "internal/graph/graph_dispatch.go").open("a") as dispatch:
            dispatch.write(
                f'"livelibraries": newFieldHandler("liveLibraries", "liveLibraries", fieldRead, {role}, 164),\n'
            )

    def test_proved_live_read_advertisement_passes(self) -> None:
        path = self.core / "internal/server/server.go"
        path.write_text(path.read_text().replace(
            '{"scan-preview"}', '{"live-read-v1", "scan-preview"}',
        ))
        self.write(
            self.core,
            "internal/playback/live_source.go",
            PROVED_PRODUCTION,
        )
        self.write_live_projection()
        self.write(
            self.core,
            "internal/playback/live_source_integration_test.go",
            'func TestLiveReadV1EndToEndProxiesOrigin(t *testing.T) {\n'
            '  feature := "live-read-v1"\n'
            '  live := "/api/media/live/"\n'
            '  t.Fatal("origin URL reached client")\n'
            '  t.Fatal("locator reached client")\n'
            '}\n',
        )
        required_tests = (
            "TestLiveReadV1AttachedRoleCannotIssueProxyToken",
            "TestLiveReadV1HiddenLibraryAndLockedChildNeverResolve",
            "TestLiveReadV1UnknownSourceIsProviderNeutral",
            "TestLiveReadV1SessionRevocationStopsOriginOpen",
            "TestLiveReadV1CancellationReachesProvider",
            "TestLiveReadV1CancellationReachesOrigin",
            "TestLiveReadV1TuneRateLimit",
            "TestLiveReadV1SSRFRefusesPrivateOrigin",
            "TestLiveRegistrationLeaseCannotRetireNewGeneration",
            "TestLiveReadV1CanonicalizesOriginResponseHeaders",
            "TestLiveRegistrationExpiryCleansUpAfterActiveTune",
            "TestLiveRegistrationCapacityEvictsIdleOldest",
            "TestLiveReadV1FailedTokenPublicationRetiresRegistration",
            "TestLiveRegistrationTimerEvictsUnusedSecretsGenerationSafely",
            "TestLiveRegistrationCloseClearsSecrets",
            "TestLiveReadV1RejectsPlaylistBodyWithMediaMIME",
            "TestLiveReadV1SniffDoesNotReadAheadAfterDecisiveBinary",
            "TestLiveReadV1SniffPreservesShortBinaryBody",
            "TestLiveTuneResolverAsksTheLibraryPluginAtTuneTime",
            "TestInfoTunesLiveSourceAsLiveHLS",
            "TestInfoAttachedRoleDoesNotTuneLiveSource",
            "TestLiveRouteDispatchesAndDegrades",
            "TestHealthAdvertisesLiveReadOnlyWhenWired",
            "TestLiveReadWithoutProviderIsNotAdvertised",
            "TestLiveLibrariesListsOnlyUsableLibraries",
            "TestLiveLibrariesHonoursCertification",
            "TestLiveLibrariesStoreScopeAdmitsOnlyPolicyProviders",
            "TestLiveLibrariesFailsClosed",
            "TestLiveLibrariesGraphIsSessionOnlyAndProviderNeutral",
        )
        with (self.core / "internal/playback/live_source_integration_test.go").open("a") as proof:
            for test in required_tests:
                proof.write(f"func {test}(t *testing.T) {{}}\n")
        self.audit()

    def test_live_wire_acquisition_field_drift_fails(self) -> None:
        path = self.core / "internal/graph/graph_live.go"
        path.write_text(path.read_text().replace(
            "type LiveSourceInfo struct{}",
            'type LiveSourceInfo struct { ProviderID string `json:"providerID"` }',
        ))
        with self.assertRaisesRegex(POLICY.PolicyError, "wire exposes acquisition fields"):
            self.audit()

    def test_live_wire_origin_field_drift_fails(self) -> None:
        path = self.core / "internal/graph/graph_live.go"
        path.write_text(path.read_text().replace(
            "type LiveSourceInfo struct{}",
            'type LiveSourceInfo struct { OriginURL string `json:"originURL"` }',
        ))
        with self.assertRaisesRegex(POLICY.PolicyError, "wire exposes acquisition fields"):
            self.audit()

    def test_apple_allowlist_drift_fails(self) -> None:
        path = self.apple / "Sources/BeamfallAppStorePolicy/OfficialPluginRegistry.swift"
        path.write_text(path.read_text().replace(', "livetv"', ""))
        with self.assertRaisesRegex(POLICY.PolicyError, "Apple App Store filter"):
            self.audit()

    def test_android_filter_drift_fails(self) -> None:
        path = self.android / "kit/src/main/kotlin/com/beamfall/kit/StoreSurfacePolicy.kt"
        path.write_text(path.read_text().replace(', "livetv"', ""))
        with self.assertRaisesRegex(POLICY.PolicyError, "no longer denies"):
            self.audit()

    def test_missing_repository_fails_in_blocking_mode(self) -> None:
        with self.assertRaisesRegex(POLICY.PolicyError, "required Android UI repository missing"):
            POLICY.audit(self.core, self.plugin, self.apple, self.android / "missing", True)

    def test_free_local_policy_drift_fails(self) -> None:
        path = self.core / "docs/architecture/store-normalized-live-playback.md"
        path.write_text(path.read_text().replace("requires no Premium entitlement", "requires Premium"))
        with self.assertRaisesRegex(POLICY.PolicyError, "requires no Premium entitlement"):
            self.audit()


if __name__ == "__main__":
    unittest.main()
