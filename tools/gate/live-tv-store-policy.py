#!/usr/bin/env python3
"""Cross-repository CORE-243 store-normalized Live TV policy gate."""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys


class PolicyError(RuntimeError):
    pass


def read(path: Path) -> str:
    try:
        return path.read_text(encoding="utf-8")
    except (OSError, UnicodeError) as error:
        raise PolicyError(f"cannot read {path}: {error}") from error


def require(condition: bool, message: str) -> None:
    if not condition:
        raise PolicyError(message)


def feature_block(registry: str, feature_id: str) -> str:
    match = re.search(
        rf"(?ms)^  - id: {re.escape(feature_id)}\n(.*?)(?=^  - id: |\Z)", registry
    )
    if not match:
        raise PolicyError(f'testing/features.yaml has no feature "{feature_id}"')
    return match.group(1)


def quoted_values(text: str) -> set[str]:
    return set(re.findall(r'"([a-z0-9-]+)"', text))


LIVE_FORBIDDEN_WIRE = (
    r'json:"(?:provider(?:ID|URL)?|plugin(?:ID)?|locator|sourceURL|originURL|credentials?|authRef|playlist)'
)


def live_runtime_evidence(core: Path) -> None:
    """Require the production live tune composition plus an executable proof.

    Production live delivery is the live tuner's shared HLS session (ADR-0244
    D4) under /api/media/live/, composed in the app root together with the
    provider-gated live-read switch and the visible live Library projection
    (CORE-4128).

    Merely having the normalized read seam is insufficient: that was the exact
    false-positive state that motivated this guard. The named Go test is run by
    the normal Core suite; this static check makes its removal or dilution fail
    before `/health.features` can continue advertising the contract.
    """
    production_sources: list[str] = []
    for path in (core / "internal").rglob("*.go"):
        if path.name.endswith("_test.go"):
            continue
        source = read(path)
        production_sources.append(source)
    production = "\n".join(production_sources)
    require(
        re.search(r"\.SetLiveTune\s*\(", production) is not None
        and re.search(r"\.SetLiveTuner\s*\(", production) is not None,
        "Core advertises live-read-v1 without a production live tuner tune path",
    )
    require(
        "TargetMediaLive" in production and "/api/media/live/" in production,
        "Core advertises live-read-v1 without binding its Live Source tune to the live HLS route",
    )
    require(
        re.search(r"\.SetLiveRead\s*\(", production) is not None
        and re.search(r"\.SetLiveLibraryServer\s*\(", production) is not None,
        "Core advertises live-read-v1 without production composition wiring",
    )

    projection_path = core / "internal/graph/graph_live_libraries.go"
    require(projection_path.exists(), "Core advertises live-read-v1 without the visible live Library projection")
    projection = read(projection_path)
    require("type LiveLibraryInfo struct" in projection, "visible live Library wire lost LiveLibraryInfo")
    leaked = re.findall(LIVE_FORBIDDEN_WIRE, projection, flags=re.IGNORECASE)
    require(not leaked, f"visible live Library wire exposes acquisition fields: {leaked}")
    require(
        re.search(
            r'"livelibraries"\s*:\s*newFieldHandler\([^)]*\broleSession\b[^)]*\)',
            read(core / "internal/graph/graph_dispatch.go"),
        ) is not None,
        "Graph livelibraries is not an authenticated session read",
    )

    proofs: list[str] = []
    for path in (core / "internal").rglob("*_test.go"):
        proofs.append(read(path))
    proof = "\n".join(proofs)
    required_tests = (
        "TestLiveReadV1EndToEndProxiesOrigin",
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
    for test in required_tests:
        require(
            f"func {test}(" in proof,
            f"Core advertises live-read-v1 without {test}",
        )
    for witness in (
        "live-read-v1",
        "/api/media/live/",
        "origin URL reached client",
        "locator reached client",
    ):
        require(
            witness in proof,
            f"live-read-v1 end-to-end proof lost witness {witness!r}",
        )


def check_core(core: Path) -> None:
    block = feature_block(read(core / "testing/features.yaml"), "live-tv")
    required_ledger = {
        "web": "[web]",
        "tvos": "[app-store]",
        "androidtv": "[google-play, direct]",
        "iphone": "[app-store]",
        "iphoneduo": "[app-store]",
        "ipad": "[app-store]",
        "androidmobile": "[google-play, direct]",
        "macos": "[app-store, direct]",
        "windows": "[direct]",
    }
    require("    distributions:\n" in block, "live-tv ledger has no distributions block")
    require(
        '"0050"' in block and '"0244"' in block,
        "live-tv ledger lost the amended ADR-0050/ADR-0244 authority",
    )
    for surface, channels in required_ledger.items():
        require(
            f"      {surface}: {channels}\n" in block,
            f"live-tv ledger distribution drift: {surface} must be {channels}",
        )
    for phrase in (
        "Core-normalized Live Sources",
        "server-proxied",
        "no provider setup",
        "plugin-owned layouts",
    ):
        require(phrase in block, f"live-tv ledger summary lost policy phrase {phrase!r}")

    server = read(core / "internal/server/server.go")
    feature_match = re.search(r"var serverFeatures = \[\]string\{([^}]*)\}", server)
    require(feature_match is not None, "Core server feature registry is unrecognizable")
    features = quoted_values(feature_match.group(1))
    require('"livetv"' not in server, "Core live feature must not be keyed to plugin ID livetv")
    advertises_live = "live-read-v1" in features or '"live-read-v1"' in server
    if advertises_live:
        live_runtime_evidence(core)
    else:
        require(
            "`live-read-v1` is reserved" in server and "MUST NOT be advertised" in server,
            "Core neither advertises live-read-v1 nor records its fail-closed reservation",
        )

    graph_live = read(core / "internal/graph/graph_live.go")
    graph_dispatch = read(core / "internal/graph/graph_dispatch.go")
    for field in ("livesources", "liveschedule"):
        require(
            re.search(
                rf'"{field}"\s*:\s*newFieldHandler\([^)]*\broleSession\b[^)]*\)',
                graph_dispatch,
            ) is not None,
            f"Graph {field} is not an authenticated session read",
        )
    forbidden_wire = re.findall(LIVE_FORBIDDEN_WIRE, graph_live, flags=re.IGNORECASE)
    require(not forbidden_wire, f"normalized live wire exposes acquisition fields: {forbidden_wire}")
    for field in ("LiveSourceInfo", "ScheduleSlotInfo", "LiveScheduleInfo"):
        require(f"type {field} struct" in graph_live, f"normalized live wire lost {field}")

    bundles = read(core / "cmd/beamfall/bundles.go")
    require("plugin-livetv" not in bundles and "livetv.Bundle" not in bundles,
            "Core bundle composition admits plugin-livetv")
    appstore_test = read(core / "cmd/beamfall/bundles_appstore_test.go")
    require("plugin-livetv" not in appstore_test,
            "App Store dependency-closure expectation admits plugin-livetv")
    require("//go:build beamfall_appstore" in read(core / "cmd/beamfall/hooks_appstore.go"),
            "Core App Store hook boundary lost its positive build tag")
    require("//go:build !beamfall_appstore" in read(core / "cmd/beamfall/hooks.go"),
            "Core direct hook boundary lost its App Store exclusion")

    policy = read(core / "docs/architecture/store-normalized-live-playback.md")
    for phrase in (
        "Amends: ADR-0050 §2.2/§2.3 and ADR-0244 D6",
        "requires no Premium entitlement",
        "provider/source discovery and setup",
        "must not add a `livetv` exception",
        "fail closed",
        "MUST advertise it in",
        "only after the production binary supports",
    ):
        require(phrase in policy, f"CORE-243 policy lost required text {phrase!r}")


def check_plugin(root: Path) -> None:
    bundle = read(root / "bundle.go")
    require('StoreSensitivity: "acquisition-adjacent"' in bundle,
            "plugin-livetv is not acquisition-adjacent")
    readme = read(root / "README.md")
    require("App Store or Google Play" in readme and "never show a Library" in readme,
            "plugin-livetv README no longer preserves its store surface boundary")


def check_apple(root: Path) -> None:
    registry = read(root / "Sources/BeamfallAppStorePolicy/OfficialPluginRegistry.swift")
    denied_match = re.search(r"deniedIDs:\s*Set<String>\s*=\s*\[(.*?)\]", registry, re.DOTALL)
    require(denied_match is not None, "Apple official-plugin deny list is unrecognizable")
    require("livetv" in quoted_values(denied_match.group(1)),
            "Apple App Store filter no longer denies plugin ID livetv")
    require("isAllowed(pluginID:" in registry and "filter(_ document:" in registry,
            "Apple App Store manifest filtering is missing")


def check_android(root: Path) -> None:
    policy = read(root / "kit/src/main/kotlin/com/beamfall/kit/StoreSurfacePolicy.kt")
    sensitivity = re.search(r"val\s+blockedSensitivities[^=]*=\s*setOf\((.*?)\)", policy, re.DOTALL)
    denied = re.search(r"val\s+deniedIDs[^=]*=\s*setOf\((.*?)\)", policy, re.DOTALL)
    require(sensitivity is not None and "acquisition-adjacent" in quoted_values(sensitivity.group(1)),
            "Android Play filter no longer blocks acquisition-adjacent sensitivity")
    require(denied is not None and "livetv" in quoted_values(denied.group(1)),
            "Android Play filter no longer denies plugin ID livetv")
    require("fun filter(" in policy and "fun isAllowed(" in policy,
            "Android Play manifest filtering is missing")


def workspace_root(core: Path) -> Path:
    override = os.environ.get("BEAMFALL_WORKSPACE_ROOT")
    if override:
        return Path(override).resolve()
    try:
        common = subprocess.check_output(
            ["git", "-C", str(core), "rev-parse", "--path-format=absolute", "--git-common-dir"],
            text=True,
            stderr=subprocess.DEVNULL,
        ).strip()
    except (OSError, subprocess.CalledProcessError):
        return core.parent
    common_path = Path(common).resolve()
    if common_path.name == ".git":
        return common_path.parent.parent
    return core.parent


def audit(
    core: Path,
    plugin: Path,
    apple: Path,
    android: Path,
    require_repos: bool,
) -> list[str]:
    check_core(core)
    skipped: list[str] = []
    checks = (
        ("plugin-livetv", plugin, check_plugin),
        ("Apple", apple, check_apple),
        ("Android UI", android, check_android),
    )
    for label, root, check in checks:
        if not root.is_dir():
            if require_repos:
                raise PolicyError(f"required {label} repository missing at {root}")
            skipped.append(f"{label} ({root})")
            continue
        check(root)
    return skipped


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser()
    parser.add_argument("--core-root", type=Path)
    parser.add_argument("--plugin-root", type=Path)
    parser.add_argument("--apple-root", type=Path)
    parser.add_argument("--android-root", type=Path)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--require-repos", action="store_true")
    mode.add_argument("--allow-missing-repos", action="store_true")
    return parser.parse_args(argv)


def main(argv: list[str]) -> int:
    args = parse_args(argv)
    core = (args.core_root or Path(__file__).resolve().parents[2]).resolve()
    workspace = workspace_root(core)
    plugin = (args.plugin_root or workspace / "plugin-livetv").resolve()
    apple = (args.apple_root or workspace / "beamfall-apple").resolve()
    android = (args.android_root or workspace / "android-ui").resolve()
    try:
        skipped = audit(core, plugin, apple, android, args.require_repos)
    except PolicyError as error:
        print(f"live-tv-store-policy: FAIL {error}", file=sys.stderr)
        return 1
    for item in skipped:
        print(f"live-tv-store-policy: SKIP {item}")
    print("live-tv-store-policy: PASS")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
