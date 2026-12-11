#!/usr/bin/env python3
"""Disk admission for the canonical gate wrapper (CORE-0835)."""

from __future__ import annotations

import fcntl
import importlib.util
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import unittest


ROOT = Path(__file__).resolve().parents[1]
CAPACITY = ROOT / "script/gate-capacity.py"
GIB = 1 << 30

# Runs gate-capacity.py's main() with os.statvfs replaced, so low and
# unreadable space are simulated without filling a real disk.
#   argv: MODE CONTROL -- COMMAND...
#   low:        report 1 GiB free
#   unreadable: raise EIO
#   until:      report 1 GiB until CONTROL exists, then plenty
WRAPPER = r'''
import errno, importlib.util, os, sys
from pathlib import Path
capacity, mode, control = sys.argv[1:4]
real = os.statvfs
class Fake:
    def __init__(self, free):
        self.f_bavail, self.f_frsize = free, 1
def fake(path):
    if mode == "unreadable":
        raise OSError(errno.EIO, "simulated statvfs failure", str(path))
    if mode == "until" and Path(control).exists():
        return real(path)
    return Fake(1 << 30)
os.statvfs = fake
spec = importlib.util.spec_from_file_location("gate_capacity", capacity)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
sys.argv = [capacity] + sys.argv[4:]
raise SystemExit(module.main())
'''


def load_capacity():
    spec = importlib.util.spec_from_file_location("gate_capacity", CAPACITY)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(module)
    return module


class GateDiskSpaceTest(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = Path(tempfile.mkdtemp(prefix="gate-disk-")).resolve()
        self.repo = self.tmp / "repo"
        self.repo.mkdir()
        subprocess.run(["git", "init", "-q", str(self.repo)], check=True)
        self.marker = self.tmp / "started"
        self.env = {k: v for k, v in os.environ.items()
                    if k not in ("BEAMFALL_GATE_CAPACITY_FD", "BEAMFALL_GATE_MIN_FREE_GIB")}

    def tearDown(self) -> None:
        subprocess.run(["rm", "-rf", str(self.tmp)], check=False)

    def command(self) -> list[str]:
        return [sys.executable, "-c",
                f"open({str(self.marker)!r}, 'w').close()"]

    def wrapped(self, mode: str, control: Path | None = None) -> list[str]:
        return [sys.executable, "-c", WRAPPER, str(CAPACITY), mode,
                str(control or self.tmp / "none"), "--", *self.command()]

    def lock_free(self) -> bool:
        probe = subprocess.run(
            [sys.executable, str(CAPACITY), "--held", str(self.repo)],
            env=self.env, check=False)
        return probe.returncode == 1

    def run_gate(self, argv: list[str], env: dict[str, str] | None = None):
        return subprocess.run(argv, cwd=self.repo, env=env or self.env,
                              capture_output=True, text=True, check=False)

    def test_adequate_space_starts_command(self) -> None:
        result = self.run_gate([sys.executable, str(CAPACITY), "--", *self.command()])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(self.marker.exists())

    def test_low_space_never_starts_command_and_releases_lock(self) -> None:
        result = self.run_gate(self.wrapped("low"))
        self.assertEqual(result.returncode, 75)
        self.assertIn("refusing to start", result.stderr)
        self.assertIn("available 1.0 GiB, required 40 GiB", result.stderr)
        self.assertIn(str(self.repo), result.stderr)
        self.assertFalse(self.marker.exists())
        self.assertTrue(self.lock_free())

    def test_unreadable_space_fails_closed(self) -> None:
        result = self.run_gate(self.wrapped("unreadable"))
        self.assertEqual(result.returncode, 75)
        self.assertIn("cannot measure", result.stderr)
        self.assertFalse(self.marker.exists())
        self.assertTrue(self.lock_free())

    def test_larger_requirement_refuses_and_lower_is_rejected(self) -> None:
        env = dict(self.env, BEAMFALL_GATE_MIN_FREE_GIB=str(1 << 40))
        result = self.run_gate([sys.executable, str(CAPACITY), "--", *self.command()], env)
        self.assertEqual(result.returncode, 75)
        self.assertIn("refusing to start", result.stderr)
        for lower in ("0", "39", "abc", "-1"):
            env = dict(self.env, BEAMFALL_GATE_MIN_FREE_GIB=lower)
            result = self.run_gate([sys.executable, str(CAPACITY), "--", *self.command()], env)
            self.assertEqual(result.returncode, 75, lower)
            self.assertIn("may only raise", result.stderr)
        self.assertFalse(self.marker.exists())

    def test_waiting_admission_rechecks_after_capacity(self) -> None:
        freed = self.tmp / "freed"
        common = self.repo / ".git" / "beamfall-gate.capacity.lock"
        holder = os.open(common, os.O_CREAT | os.O_RDWR, 0o600)
        fcntl.flock(holder, fcntl.LOCK_EX)
        try:
            waiter = subprocess.Popen(self.wrapped("until", freed), cwd=self.repo,
                                      env=self.env, stderr=subprocess.PIPE, text=True)
            time.sleep(0.5)
            self.assertIsNone(waiter.poll(), "waiter must queue, not judge disk early")
            freed.touch()
        finally:
            fcntl.flock(holder, fcntl.LOCK_UN)
            os.close(holder)
        _, stderr = waiter.communicate(timeout=20)
        self.assertEqual(waiter.returncode, 0, stderr)
        self.assertTrue(self.marker.exists())

    def test_disk_probe_for_preflight(self) -> None:
        ok = self.run_gate([sys.executable, str(CAPACITY), "--disk", str(self.repo)])
        self.assertEqual(ok.returncode, 0, ok.stderr)
        self.assertIn("gate disk admission: ok worktree", ok.stdout)
        missing = self.run_gate([sys.executable, str(CAPACITY), "--disk", str(self.tmp / "gone")])
        self.assertEqual(missing.returncode, 75)
        self.assertIn("cannot measure worktree volume", missing.stderr)


class DiskVolumesTest(unittest.TestCase):
    def test_same_filesystem_is_counted_once(self) -> None:
        module = load_capacity()
        with tempfile.TemporaryDirectory() as tmp:
            volumes = module.disk_volumes(Path(tmp))
        self.assertEqual([label for label, _ in volumes], ["worktree"])

    def test_distinct_filesystems_are_each_checked(self) -> None:
        module = load_capacity()
        real_stat = Path.stat
        tmpdir = Path(tempfile.gettempdir())

        def fake_stat(path, *args, **kwargs):
            result = real_stat(path, *args, **kwargs)
            if path == tmpdir:
                return os.stat_result((result.st_mode, result.st_ino, result.st_dev + 1,
                                       *tuple(result)[3:]))
            return result

        Path.stat = fake_stat
        try:
            volumes = module.disk_volumes(ROOT)
        finally:
            Path.stat = real_stat
        self.assertEqual([label for label, _ in volumes], ["worktree", "tmp"])


if __name__ == "__main__":
    unittest.main()
