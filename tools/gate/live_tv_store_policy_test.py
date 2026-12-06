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
    distributions:
      web: [web]
      tvos: [app-store]
      androidtv: [google-play, direct]
      iphone: [app-store]
      ipad: [app-store]
      androidmobile: [google-play, direct]
      macos: [app-store, direct]
      windows: [direct]
""")
        self.write(self.core, "internal/server/server.go",
                   'var serverFeatures = []string{"live-read-v1", "scan-preview"}\n')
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
                   "Clients must not add a `livetv` exception and fail closed.\n")
        self.write(self.plugin, "bundle.go", 'StoreSensitivity: "acquisition-adjacent"\n')
        self.write(self.plugin, "README.md",
                   "App Store or Google Play clients never show a Library bound to this plugin.\n")
        self.write(self.apple, "Sources/BeamfallAppStorePolicy/OfficialPluginRegistry.swift",
                   'let allowedIDs: Set<String> = ["filmtv"]\n'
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

    def test_live_wire_acquisition_field_drift_fails(self) -> None:
        path = self.core / "internal/graph/graph_live.go"
        path.write_text(path.read_text().replace(
            "type LiveSourceInfo struct{}",
            'type LiveSourceInfo struct { ProviderID string `json:"providerID"` }',
        ))
        with self.assertRaisesRegex(POLICY.PolicyError, "wire exposes acquisition fields"):
            self.audit()

    def test_apple_allowlist_drift_fails(self) -> None:
        path = self.apple / "Sources/BeamfallAppStorePolicy/OfficialPluginRegistry.swift"
        path.write_text(path.read_text().replace('"filmtv"', '"filmtv", "livetv"'))
        with self.assertRaisesRegex(POLICY.PolicyError, "Apple App Store allowlist"):
            self.audit()

    def test_android_filter_drift_fails(self) -> None:
        path = self.android / "kit/src/main/kotlin/com/beamfall/kit/StoreSurfacePolicy.kt"
        path.write_text(path.read_text().replace(', "livetv"', ""))
        with self.assertRaisesRegex(POLICY.PolicyError, "no longer denies"):
            self.audit()

    def test_missing_repository_fails_in_blocking_mode(self) -> None:
        with self.assertRaisesRegex(POLICY.PolicyError, "required Android UI repository missing"):
            POLICY.audit(self.core, self.plugin, self.apple, self.android / "missing", True)


if __name__ == "__main__":
    unittest.main()
