#!/usr/bin/env python3
"""Regression tests for tools/gate/gate-precheck.py (CORE-4788)."""

from __future__ import annotations

import importlib.util
import json
import os
from pathlib import Path
import shutil
import stat
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parents[2]
PRECHECK = ROOT / "tools/gate/gate-precheck.py"
GATE_ENTRY = ROOT / "tools/gate/gate-entry.sh"
FIXTURE_GUARD = ROOT / "script/gate-fixture-guard.py"


def load_precheck():
    spec = importlib.util.spec_from_file_location("gate_precheck", PRECHECK)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def git(cwd: Path, *args: str) -> str:
    result = subprocess.run(
        ["git", "-C", str(cwd), *args],
        check=True,
        capture_output=True,
        text=True,
    )
    return result.stdout.strip()


def init_git_repo(path: Path) -> str:
    path.mkdir(parents=True, exist_ok=True)
    git(path, "init", "-q", "-b", "main")
    git(path, "config", "user.email", "gate-test@example.invalid")
    git(path, "config", "user.name", "Gate Test")
    (path / "README.md").write_text("fixture\n", encoding="utf-8")
    git(path, "add", "README.md")
    git(path, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "initial")
    sha = git(path, "rev-parse", "HEAD")
    git(path, "update-ref", "refs/remotes/origin/main", sha)
    return sha


def write_fake_docker(path: Path, *, info_exit: int = 0, buildx_exit: int = 0) -> None:
    path.write_text(
        "#!/usr/bin/env bash\n"
        'case "${1:-}" in\n'
        f"  info) exit {info_exit} ;;\n"
        f"  buildx) exit {buildx_exit} ;;\n"
        "  *) exit 2 ;;\n"
        "esac\n",
        encoding="utf-8",
    )
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def write_matching_web_app(app_dir: Path, *, installed_version: str = "1.50.0", include_pkg: bool = True) -> None:
    app_dir.mkdir(parents=True, exist_ok=True)
    (app_dir / "package.json").write_text(
        json.dumps({"name": "web-fixture", "devDependencies": {"playwright-core": "1.50.0"}}),
        encoding="utf-8",
    )
    lock = {
        "lockfileVersion": 3,
        "packages": {
            "": {"devDependencies": {"playwright-core": "1.50.0"}},
            "node_modules/playwright-core": {"version": "1.50.0"},
        },
    }
    (app_dir / "package-lock.json").write_text(json.dumps(lock), encoding="utf-8")
    if include_pkg:
        pkg_dir = app_dir / "node_modules" / "playwright-core"
        pkg_dir.mkdir(parents=True, exist_ok=True)
        (pkg_dir / "package.json").write_text(
            json.dumps({"name": "playwright-core", "version": installed_version}),
            encoding="utf-8",
        )
        hidden = {
            "lockfileVersion": 3,
            "packages": {
                "node_modules/playwright-core": {"version": installed_version},
            },
        }
        (app_dir / "node_modules" / ".package-lock.json").write_text(
            json.dumps(hidden), encoding="utf-8"
        )


class GatePrecheckTest(unittest.TestCase):
    def setUp(self) -> None:
        self.mod = load_precheck()
        self.tmp = Path(tempfile.mkdtemp(prefix="gate-precheck-test-")).resolve()
        self.addCleanup(shutil.rmtree, self.tmp, True)

        self.workspace = self.tmp / "workspace"
        self.workspace.mkdir()
        self.core = self.workspace / "beamfall"
        init_git_repo(self.core)
        write_matching_web_app(self.core / "internal/web/app")
        for sibling in self.mod.REQUIRED_SIBLINGS:
            init_git_repo(self.workspace / sibling)

        self.fake_docker = self.tmp / "docker"
        write_fake_docker(self.fake_docker)

    def _plenty_statvfs(self, _path):
        fake = mock.MagicMock()
        fake.f_bavail = 200 * (1 << 30)
        fake.f_frsize = 1
        return fake

    def test_healthy_environment_passes(self) -> None:
        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            errors = self.mod.run_precheck(self.core, docker_bin=str(self.fake_docker))
        self.assertEqual(errors, [])

    def test_missing_node_modules_fails_with_fix(self) -> None:
        shutil.rmtree(self.core / "internal/web/app/node_modules")
        started = time.monotonic()
        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            errors = self.mod.run_precheck(self.core, docker_bin=str(self.fake_docker))
        elapsed = time.monotonic() - started
        self.assertLess(elapsed, 30.0)
        self.assertEqual(len(errors), 1)
        self.assertIn("internal/web/app", errors[0])
        self.assertIn("node_modules", errors[0])
        self.assertIn("make web-deps", errors[0])

    def test_stale_node_modules_version_mismatch_fails_with_fix(self) -> None:
        shutil.rmtree(self.core / "internal/web/app/node_modules")
        write_matching_web_app(self.core / "internal/web/app", installed_version="1.49.0")
        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            errors = self.mod.run_precheck(self.core, docker_bin=str(self.fake_docker))
        self.assertEqual(len(errors), 1)
        self.assertIn("playwright-core", errors[0])
        self.assertIn("1.49.0", errors[0])
        self.assertIn("1.50.0", errors[0])
        self.assertIn("make web-deps", errors[0])

    def test_missing_sibling_fails_with_fix(self) -> None:
        shutil.rmtree(self.workspace / "beamfall-web")
        started = time.monotonic()
        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            errors = self.mod.run_precheck(self.core, docker_bin=str(self.fake_docker))
        elapsed = time.monotonic() - started
        self.assertLess(elapsed, 30.0)
        self.assertEqual(len(errors), 1)
        self.assertIn("beamfall-web", errors[0])
        self.assertIn("fresh-siblings.sh", errors[0])
        self.assertIn("BEAMFALL_SIBLINGS_ROOT", errors[0])

    def test_sibling_behind_origin_main_fails_with_fix(self) -> None:
        web = self.workspace / "beamfall-web"
        old_sha = git(web, "rev-parse", "HEAD")
        (web / "extra.txt").write_text("newer\n", encoding="utf-8")
        git(web, "add", "extra.txt")
        git(web, "-c", "commit.gpgsign=false", "commit", "-q", "-m", "advance origin")
        new_sha = git(web, "rev-parse", "HEAD")
        git(web, "update-ref", "refs/remotes/origin/main", new_sha)
        git(web, "reset", "--hard", "-q", old_sha)

        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            errors = self.mod.run_precheck(self.core, docker_bin=str(self.fake_docker))
        self.assertEqual(len(errors), 1)
        self.assertIn("beamfall-web", errors[0])
        self.assertIn("behind origin/main", errors[0])
        self.assertIn("refresh-siblings.sh", errors[0])

    def test_fresh_siblings_root_allows_nested_worktree(self) -> None:
        nested = self.tmp / "nested" / ".claude" / "worktrees" / "core"
        init_git_repo(nested)
        write_matching_web_app(nested / "internal/web/app")
        # Without BEAMFALL_SIBLINGS_ROOT, nested worktree fails on missing siblings.
        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            missing = self.mod.run_precheck(nested, docker_bin=str(self.fake_docker))
        self.assertEqual(len(missing), len(self.mod.REQUIRED_SIBLINGS))

        # With BEAMFALL_SIBLINGS_ROOT pointing at the fresh-siblings layout, it passes.
        with mock.patch.dict(os.environ, {"BEAMFALL_SIBLINGS_ROOT": str(self.workspace)}):
            with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
                ok = self.mod.run_precheck(nested, docker_bin=str(self.fake_docker))
        self.assertEqual(ok, [])

    def test_unreachable_docker_fails_with_fix(self) -> None:
        bad_docker = self.tmp / "docker-down"
        write_fake_docker(bad_docker, info_exit=1)
        with mock.patch("os.statvfs", side_effect=self._plenty_statvfs):
            errors = self.mod.run_precheck(self.core, docker_bin=str(bad_docker))
        self.assertEqual(len(errors), 1)
        self.assertIn("Docker", errors[0])
        self.assertIn("Fix:", errors[0])

    def test_low_disk_space_fails_with_fix(self) -> None:
        low = mock.MagicMock()
        low.f_bavail = 2 * (1 << 30)
        low.f_frsize = 1
        with mock.patch("os.statvfs", return_value=low):
            errors = self.mod.run_precheck(self.core, docker_bin=str(self.fake_docker))
        self.assertTrue(any("Insufficient free disk space" in e and "40 GiB" in e for e in errors), errors)

    def test_gate_entry_exits_before_taking_slot_on_precheck_failure(self) -> None:
        """End-to-end: gate-entry.sh refuses missing node_modules or sibling without touching gate_latest.py."""
        for case in ("missing-node-modules", "missing-sibling"):
            with self.subTest(case=case):
                case_ws = self.tmp / f"e2e-{case}"
                case_ws.mkdir()
                repo = case_ws / "beamfall"
                init_git_repo(repo)
                (repo / "tools/gate").mkdir(parents=True)
                (repo / "script").mkdir(parents=True)
                shutil.copy2(GATE_ENTRY, repo / "tools/gate/gate-entry.sh")
                shutil.copy2(PRECHECK, repo / "tools/gate/gate-precheck.py")
                shutil.copy2(FIXTURE_GUARD, repo / "script/gate-fixture-guard.py")
                (repo / "tools/gate/gate-entry.sh").chmod(0o755)
                (repo / "tools/gate/gate-precheck.py").chmod(0o755)

                slot_marker = case_ws / "slot-taken"
                (repo / "tools/gate/gate_latest.py").write_text(
                    "import pathlib, sys\n"
                    f"pathlib.Path({str(slot_marker)!r}).write_text('taken')\n"
                    "sys.exit(0)\n",
                    encoding="utf-8",
                )
                write_matching_web_app(
                    repo / "internal/web/app",
                    include_pkg=(case != "missing-node-modules"),
                )
                for sibling in self.mod.REQUIRED_SIBLINGS:
                    if case == "missing-sibling" and sibling == "beamfall-web":
                        continue
                    init_git_repo(case_ws / sibling)

                env = os.environ.copy()
                env.pop("BEAMFALL_GATE_FIXTURE_GUARDED", None)
                env.pop("BEAMFALL_SIBLINGS_ROOT", None)
                env["BEAMFALL_GATE_PRECHECK_DOCKER_BIN"] = str(self.fake_docker)

                started = time.monotonic()
                result = subprocess.run(
                    [str(repo / "tools/gate/gate-entry.sh")],
                    cwd=repo,
                    env=env,
                    capture_output=True,
                    text=True,
                    timeout=30,
                    check=False,
                )
                elapsed = time.monotonic() - started
                self.assertLess(elapsed, 30.0)
                self.assertNotEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("gate-precheck: FAILED", result.stderr)
                self.assertFalse(
                    slot_marker.exists(),
                    "gate-entry.sh must not invoke gate_latest.py / take the slot when precheck fails",
                )


if __name__ == "__main__":
    unittest.main()
