#!/usr/bin/env python3

from __future__ import annotations

import fcntl
import importlib.util
import json
import os
from pathlib import Path
import re
import signal
import shutil
import subprocess
import sys
import tempfile
import time
from typing import Optional
import unittest


ROOT = Path(__file__).resolve().parents[2]
RUNNER = ROOT / "tools/gate/gate_latest.py"
CAPACITY = ROOT / "script/gate-capacity.py"
PROCESS_SUPERVISOR = ROOT / "script/test-process-supervisor.py"
PROCESS_SUPERVISOR_SPEC = importlib.util.spec_from_file_location(
    "gate_latest_process_supervisor", PROCESS_SUPERVISOR
)
assert PROCESS_SUPERVISOR_SPEC is not None
assert PROCESS_SUPERVISOR_SPEC.loader is not None
PROCESS_SUPERVISOR_MODULE = importlib.util.module_from_spec(PROCESS_SUPERVISOR_SPEC)
PROCESS_SUPERVISOR_SPEC.loader.exec_module(PROCESS_SUPERVISOR_MODULE)

FIXTURE = r'''#!/usr/bin/env python3
import fcntl
import os
from pathlib import Path
import signal
import subprocess
import sys
import time

mode, label, events, active, auxiliary, delay, result = sys.argv[1:]

def append(path, value):
    with open(path, "a", encoding="utf-8") as stream:
        stream.write(value + "\n")
        stream.flush()

if mode == "descendant":
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
    append(auxiliary, str(os.getpid()))
    if label == "child":
        subprocess.Popen([
            sys.executable, __file__, "descendant", "grandchild", events,
            active, auxiliary, delay, result,
        ])
    while True:
        time.sleep(1)

Path(events).with_name(f"{label}.cache").write_text(
    os.environ.get("GOCACHE", "<unset>"), encoding="utf-8"
)
Path(events).with_name(f"{label}.run-id").write_text(
    os.environ.get("GATE_RUN_ID", "<unset>"), encoding="utf-8"
)
active_stream = open(active, "a+b")
try:
    fcntl.flock(active_stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
except BlockingIOError:
    append(events, f"overlap {label}")
    raise SystemExit(91)

append(events, f"start {label}")
if mode == "release":
    release = Path(auxiliary)
    (release.parent / f"{release.name}.ready").touch()
    while not release.exists():
        time.sleep(0.02)
elif mode == "stubborn":
    append(auxiliary, str(os.getpid()))
    subprocess.Popen([
        sys.executable, __file__, "descendant", "child", events,
        active, auxiliary, delay, result,
    ])
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    signal.signal(signal.SIGINT, signal.SIG_IGN)
    signal.signal(signal.SIGHUP, signal.SIG_IGN)
elif mode == "barrier":
    barrier = Path(auxiliary)
    barrier.mkdir(parents=True, exist_ok=True)
    (barrier / f"{label}.ready").touch()
    deadline = time.monotonic() + 5
    while len(list(barrier.glob("*.ready"))) < 2 and time.monotonic() < deadline:
        time.sleep(0.02)
    if len(list(barrier.glob("*.ready"))) < 2:
        raise SystemExit(92)
elif mode == "cache":
    cache = Path(os.environ["GOCACHE"])
    (cache / f"{label}.sentinel").write_text(label, encoding="utf-8")
    barrier = Path(auxiliary)
    barrier.mkdir(parents=True, exist_ok=True)
    (barrier / f"{label}.ready").touch()
    deadline = time.monotonic() + 5
    while len(list(barrier.glob("*.ready"))) < 2 and time.monotonic() < deadline:
        time.sleep(0.02)
    if len(list(barrier.glob("*.ready"))) < 2:
        raise SystemExit(93)
    cache_paths = [
        path.read_text(encoding="utf-8")
        for path in Path(events).parent.glob("*.cache")
    ]
    # GATE-GOCACHE-PERSIST-1: concurrent runs now share one persistent
    # default GOCACHE (both processes must see the identical path, and both
    # sentinels must coexist in it), not isolated per-run caches.
    if len(set(cache_paths)) != 1 or len(list(cache.glob("*.sentinel"))) != 2:
        raise SystemExit(94)
elif mode == "outer-checks":
    for check in ("web-pre", "pins", "vuln", "contracts", "web-post"):
        append(events, f"check {os.environ['GATE_RUN_ID']} {check}")
        time.sleep(float(delay))

time.sleep(float(delay))
append(events, f"end {label}")
raise SystemExit(int(result))
'''

CAPACITY_TRANSITION_PROBE = r'''#!/usr/bin/env python3
import importlib.util
import os
from pathlib import Path
import signal
import sys

capacity_path = Path(sys.argv[1])
interrupt_signal = int(sys.argv[2])
signal_state = sys.argv[3]
delivery_point = sys.argv[4]
command = sys.argv[6:]
spec = importlib.util.spec_from_file_location("gate_capacity_transition", capacity_path)
assert spec is not None
assert spec.loader is not None
capacity = importlib.util.module_from_spec(spec)
spec.loader.exec_module(capacity)

original_signal = signal.signal
original_sigpending = signal.sigpending
signal_calls = 0

if signal_state == "ignored":
    original_signal(interrupt_signal, signal.SIG_IGN)
elif signal_state == "blocked":
    signal.pthread_sigmask(signal.SIG_BLOCK, {interrupt_signal})

def interrupt_during_first_restoration(signum, handler):
    global signal_calls
    signal_calls += 1
    if signal_calls == 4:
        os.kill(os.getpid(), interrupt_signal)
    return original_signal(signum, handler)

def interrupt_after_pending_snapshot():
    pending = original_sigpending()
    os.kill(os.getpid(), interrupt_signal)
    return pending

if delivery_point == "restoration":
    capacity.signal.signal = interrupt_during_first_restoration
else:
    capacity.signal.sigpending = interrupt_after_pending_snapshot
raise SystemExit(capacity.run(command))
'''

SUPERVISOR_TIMEOUT_PROBE = r'''#!/usr/bin/env python3
import os
import sys

timeout_name = "BEAMFALL_PROCESS_SUPERVISOR_SIGNAL_GRACE_SECONDS"
if timeout_name in os.environ:
    print(
        f"TimeoutExpired: interruption timeout raised to {os.environ[timeout_name]}",
        file=sys.stderr,
    )
supervisor = os.environ["GATE_TEST_REAL_PROCESS_SUPERVISOR"]
os.execvpe(
    sys.executable,
    [sys.executable, supervisor, *sys.argv[1:]],
    os.environ,
)
'''


class GateLatestTest(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        self.directory = Path(self.temporary.name)
        self.fixture = self.directory / "fixture.py"
        self.fixture.write_text(FIXTURE, encoding="utf-8")
        self.capacity_transition_probe = self.directory / "capacity-transition.py"
        self.capacity_transition_probe.write_text(
            CAPACITY_TRANSITION_PROBE, encoding="utf-8"
        )
        self.supervisor_timeout_probe = self.directory / "supervisor-timeout.py"
        self.supervisor_timeout_probe.write_text(
            SUPERVISOR_TIMEOUT_PROBE, encoding="utf-8"
        )
        self.repository = self.init_fixture_repository(self.directory / "repository")
        self.runner = self.repository / "tools/gate/gate_latest.py"
        self.events = self.directory / "events"
        self.active = self.directory / "active.lock"
        self.pids = self.directory / "pids"
        # Per-test default persistent cache dir (GATE-GOCACHE-PERSIST-1):
        # every invocation() call in a test shares this path unless it sets
        # GOCACHE explicitly, mirroring the real default-GOCACHE reuse.
        self.gocache_dir = self.directory / "gocache"

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def git(self, repository: Path, *args: str) -> str:
        return subprocess.run(
            ["git", "-C", str(repository), *args],
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()

    def init_fixture_repository(self, repository: Path) -> Path:
        repository.mkdir()
        self.git(repository, "init", "-q", "-b", "main")
        self.git(repository, "config", "user.email", "gate-test@example.invalid")
        self.git(repository, "config", "user.name", "Gate Test")
        runner = repository / "tools/gate/gate_latest.py"
        runner.parent.mkdir(parents=True)
        shutil.copy2(RUNNER, runner)
        self.git(repository, "add", "tools/gate/gate_latest.py")
        self.git(repository, "commit", "-q", "-m", "fixture")
        return repository

    def linked_worktree(self, name: str) -> Path:
        worktree = self.directory / name
        self.git(
            self.repository,
            "worktree",
            "add",
            "-q",
            "-b",
            f"fixture-{name}",
            str(worktree),
            "main",
        )
        return worktree

    def assert_capacity_available(self, repository: Path) -> None:
        common_dir = Path(
            self.git(
                repository,
                "rev-parse",
                "--path-format=absolute",
                "--git-common-dir",
            )
        ).resolve()
        with (common_dir / "beamfall-gate.capacity.lock").open("a+b") as stream:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def invocation(
        self,
        state: Path,
        mode: str,
        label: str,
        delay: float,
        result: int,
        *,
        active: Optional[Path] = None,
        auxiliary: Optional[Path] = None,
        supervised: bool = False,
        runner: Optional[Path] = None,
        coordinator_supervised: bool = False,
        capacity_wrapped: bool = False,
    ) -> tuple[list[str], dict[str, str]]:
        environment = os.environ.copy()
        environment["GATE_LATEST_STATE_DIR"] = str(state)
        environment["GATE_CANCEL_GRACE_SECONDS"] = "0.15"
        environment["GATE_PROCESS_SUPERVISOR"] = str(PROCESS_SUPERVISOR)
        environment.pop("GOCACHE", None)
        environment["GATE_LATEST_GOCACHE_DIR"] = str(self.gocache_dir)
        worker = [
            sys.executable,
            str(self.fixture),
            mode,
            label,
            str(self.events),
            str(active or self.active),
            str(auxiliary or self.pids),
            str(delay),
            str(result),
        ]
        if supervised:
            worker = [
                sys.executable,
                str(PROCESS_SUPERVISOR),
                "GATE_PROCESS_SUPERVISED",
                *worker,
            ]
        if capacity_wrapped:
            worker = [sys.executable, str(CAPACITY), "--", *worker]
        command = [sys.executable, str(runner or self.runner), *worker]
        if coordinator_supervised:
            command = [
                sys.executable,
                str(PROCESS_SUPERVISOR),
                "GATE_LATEST_COORDINATOR_TEST_SUPERVISED",
                *command,
            ]
        return command, environment

    def wait_for(self, predicate, message: str) -> None:
        # A readiness bound, not a speed assertion: under a loaded gate host
        # (load average 50+) supervised Python startups measured p50 3.0s and
        # max 5.9s (CORE-0954), so 5s produced false reds.
        deadline = time.monotonic() + 30
        while time.monotonic() < deadline:
            if predicate():
                return
            time.sleep(0.02)
        self.fail(message)

    def event_seen(self, event: str) -> bool:
        try:
            return event in self.events.read_text(encoding="utf-8").splitlines()
        except FileNotFoundError:
            return False

    def cache_path(self, label: str) -> Path:
        return Path((self.directory / f"{label}.cache").read_text(encoding="utf-8"))

    def run_id(self, label: str) -> str:
        return (self.directory / f"{label}.run-id").read_text(encoding="utf-8")

    def assert_default_cache_persists(self, label: str) -> None:
        cache = self.cache_path(label)
        self.assertTrue(cache.is_absolute())
        self.assertEqual(cache, self.gocache_dir.resolve())
        self.assertTrue(cache.exists(), f"persistent GOCACHE missing: {cache}")

    def assert_process_gone(self, pid: int) -> None:
        def gone() -> bool:
            try:
                os.kill(pid, 0)
                return False
            except ProcessLookupError:
                return True

        self.wait_for(gone, f"cancelled gate descendant still alive: {pid}")

    def descendant_identities(self, root: int) -> set[tuple[int, int]]:
        descendants = {root}
        while True:
            before = len(descendants)
            for pid in PROCESS_SUPERVISOR_MODULE.all_process_ids():
                if PROCESS_SUPERVISOR_MODULE.process_parent_id(pid) in descendants:
                    descendants.add(pid)
            if len(descendants) == before:
                break
        identities = {
            identity
            for pid in descendants
            if (identity := PROCESS_SUPERVISOR_MODULE.process_identity(pid)) is not None
        }
        self.assertEqual(
            descendants,
            {pid for pid, _ in identities},
            "stable identity snapshot was incomplete",
        )
        return identities

    def cleanup_invocation(self, process: subprocess.Popen) -> None:
        if process.poll() is not None:
            return
        process.terminate()
        try:
            process.wait(timeout=3)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=3)

    def test_returns_worker_exit_code(self) -> None:
        for result in (0, 23):
            with self.subTest(result=result):
                label = f"result-{result}"
                command, environment = self.invocation(
                    self.directory / f"state-{result}", "exit", label, 0, result
                )
                completed = subprocess.run(command, env=environment, check=False, timeout=5)
                self.assertEqual(completed.returncode, result)
                self.assert_default_cache_persists(label)

    def test_capacity_wrapper_reuses_coordinator_lock(self) -> None:
        command, environment = self.invocation(
            self.directory / "nested-capacity-state",
            "exit",
            "nested-capacity",
            0,
            0,
            capacity_wrapped=True,
        )
        process = subprocess.Popen(command, env=environment)
        self.addCleanup(self.cleanup_invocation, process)
        try:
            returncode = process.wait(timeout=2)
        except subprocess.TimeoutExpired:
            process.terminate()
            process.wait(timeout=3)
            self.fail("capacity wrapper deadlocked on the coordinator-owned lock")
        self.assertEqual(returncode, 0)
        self.assertTrue(self.event_seen("start nested-capacity"))
        self.assertTrue(self.event_seen("end nested-capacity"))
        self.assert_capacity_available(self.repository)

    def capacity_lock_path(self, repository: Path) -> Path:
        common_dir = Path(
            self.git(
                repository, "rev-parse", "--path-format=absolute", "--git-common-dir"
            )
        ).resolve()
        return common_dir / "beamfall-gate.capacity.lock"

    def test_coordinator_adopts_ancestor_capacity_instead_of_waiting(self) -> None:
        # CORE-0392: an outer capacity holder exports its FD; the coordinator
        # beneath it must adopt that ownership, not wait on its own ancestor.
        command, environment = self.invocation(
            self.directory / "outer-capacity-state", "exit", "outer-capacity", 0, 0
        )
        # The outer holder has no ancestor: a capacity FD named by a gate
        # running this suite is not open here and gate-capacity.py refuses it.
        environment.pop("BEAMFALL_GATE_CAPACITY_FD", None)
        command = [sys.executable, str(CAPACITY), "--", *command]
        process = subprocess.Popen(command, cwd=self.repository, env=environment)
        self.addCleanup(self.cleanup_invocation, process)
        try:
            returncode = process.wait(timeout=30)
        except subprocess.TimeoutExpired:
            self.fail("coordinator deadlocked on ancestor-owned capacity")
        self.assertEqual(returncode, 0)
        self.assertTrue(self.event_seen("end outer-capacity"))
        self.assert_capacity_available(self.repository)

    def test_coordinator_refuses_capacity_fd_that_does_not_own_the_lock(self) -> None:
        lock_path = self.capacity_lock_path(self.repository)
        holder = open(lock_path, "a+b")
        self.addCleanup(holder.close)
        fcntl.flock(holder, fcntl.LOCK_EX | fcntl.LOCK_NB)
        unowned = os.open(lock_path, os.O_RDWR)
        self.addCleanup(os.close, unowned)
        command, environment = self.invocation(
            self.directory / "unowned-state", "exit", "unowned", 0, 0
        )
        environment["BEAMFALL_GATE_CAPACITY_FD"] = str(unowned)
        completed = subprocess.run(
            command,
            env=environment,
            pass_fds=(unowned,),
            capture_output=True,
            text=True,
            timeout=30,
        )
        self.assertEqual(completed.returncode, 70, completed.stderr)
        self.assertIn("does not own", completed.stderr)
        self.assertFalse(self.event_seen("start unowned"))

    def test_coordinator_ignores_foreign_and_stale_capacity_fds(self) -> None:
        other = self.init_fixture_repository(self.directory / "other-repository")
        foreign_path = self.capacity_lock_path(other)
        foreign = open(foreign_path, "a+b")
        self.addCleanup(foreign.close)
        fcntl.flock(foreign, fcntl.LOCK_EX | fcntl.LOCK_NB)
        for name, raw_fd, pass_fds in (
            ("foreign", str(foreign.fileno()), (foreign.fileno(),)),
            ("stale", "987", ()),
        ):
            with self.subTest(fd=name):
                command, environment = self.invocation(
                    self.directory / f"{name}-state", "exit", name, 0, 0
                )
                environment["BEAMFALL_GATE_CAPACITY_FD"] = raw_fd
                completed = subprocess.run(
                    command,
                    env=environment,
                    pass_fds=pass_fds,
                    capture_output=True,
                    text=True,
                    timeout=30,
                )
                self.assertEqual(completed.returncode, 0, completed.stderr)
                self.assertTrue(self.event_seen(f"end {name}"))
                self.assert_capacity_available(self.repository)

    def test_cancellation_during_common_dir_lookup_reports_signal(self) -> None:
        # CORE-0954: a group-delivered cancellation reaches the coordinator
        # and its git child together; the dead git child must not turn the
        # cancellation into a coordinator failure (70).
        fake_bin = self.directory / "signalling-git-bin"
        fake_bin.mkdir()
        fake_git = fake_bin / "git"
        fake_git.write_text(
            "#!/bin/sh\nkill -INT \"$PPID\"\nkill -INT $$\nsleep 5\n",
            encoding="utf-8",
        )
        fake_git.chmod(0o755)
        command, environment = self.invocation(
            self.directory / "lookup-signal-state", "exit", "lookup-signal", 0, 0
        )
        environment["PATH"] = f"{fake_bin}{os.pathsep}{environment['PATH']}"
        completed = subprocess.run(
            command, env=environment, check=False, capture_output=True, text=True, timeout=5
        )
        self.assertEqual(completed.returncode, 128 + signal.SIGINT, completed.stderr)
        self.assertNotIn("gate coordinator:", completed.stderr)
        self.assertFalse(self.event_seen("start lookup-signal"))

    def test_spawn_failure_leaves_persistent_cache_dir(self) -> None:
        environment = os.environ.copy()
        environment["GATE_LATEST_STATE_DIR"] = str(self.directory / "spawn-state")
        environment["GATE_LATEST_GOCACHE_DIR"] = str(self.gocache_dir)
        environment.pop("GOCACHE", None)
        completed = subprocess.run(
            [sys.executable, str(self.runner), "/does/not/exist/beamfall-gate-worker"],
            env=environment,
            check=False,
            capture_output=True,
            text=True,
            timeout=5,
        )
        self.assertEqual(completed.returncode, 70)
        # GATE-GOCACHE-PERSIST-1: the persistent default cache dir is
        # created (and left in place) before spawning the worker, so even a
        # spawn failure must not leave it missing or clean it up.
        self.assertTrue(self.gocache_dir.is_dir())

    def test_explicit_cache_is_forwarded_and_untouched(self) -> None:
        explicit = self.directory / "caller cache"
        explicit.mkdir()
        sentinel = explicit / "caller.sentinel"
        sentinel.write_text("keep", encoding="utf-8")
        for result in (0, 19):
            with self.subTest(result=result):
                label = f"explicit-{result}"
                command, environment = self.invocation(
                    self.directory / f"explicit-state-{result}", "exit", label, 0, result
                )
                environment["GOCACHE"] = str(explicit)
                completed = subprocess.run(command, env=environment, check=False, timeout=5)
                self.assertEqual(completed.returncode, result)
                self.assertEqual(self.cache_path(label), explicit)
                self.assertEqual(sentinel.read_text(encoding="utf-8"), "keep")

    def test_explicit_empty_cache_is_forwarded_unchanged(self) -> None:
        command, environment = self.invocation(
            self.directory / "empty-state", "exit", "empty", 0, 0
        )
        environment["GOCACHE"] = ""
        completed = subprocess.run(command, env=environment, check=False, timeout=5)
        self.assertEqual(completed.returncode, 0)
        self.assertEqual((self.directory / "empty.cache").read_text(encoding="utf-8"), "")

    def test_latest_cancels_stubborn_process_tree_before_start(self) -> None:
        state = self.directory / "state"
        old_command, old_environment = self.invocation(state, "stubborn", "old", 60, 0)
        old = subprocess.Popen(old_command, env=old_environment)
        self.addCleanup(self.cleanup_invocation, old)
        self.wait_for(
            lambda: self.event_seen("start old")
            and self.pids.exists()
            and len(self.pids.read_text(encoding="utf-8").splitlines()) >= 3,
            "stubborn process tree did not start",
        )

        new_command, new_environment = self.invocation(state, "exit", "new", 0, 37)
        newest = subprocess.run(new_command, env=new_environment, check=False, timeout=8)
        self.assertEqual(newest.returncode, 37)
        self.assertEqual(old.wait(timeout=5), 75)
        self.assertNotIn("overlap new", self.events.read_text(encoding="utf-8"))
        for raw_pid in self.pids.read_text(encoding="utf-8").splitlines():
            self.assert_process_gone(int(raw_pid))
        self.assert_default_cache_persists("old")
        self.assert_default_cache_persists("new")

    def test_each_newer_run_supersedes_the_current_owner(self) -> None:
        state = self.directory / "state"
        first_command, first_environment = self.invocation(state, "exit", "first", 60, 0)
        first = subprocess.Popen(first_command, env=first_environment)
        self.addCleanup(self.cleanup_invocation, first)
        self.wait_for(lambda: self.event_seen("start first"), "first gate did not start")

        second_command, second_environment = self.invocation(state, "exit", "second", 60, 0)
        second = subprocess.Popen(second_command, env=second_environment)
        self.addCleanup(self.cleanup_invocation, second)
        self.wait_for(lambda: self.event_seen("start second"), "second gate did not start")

        third_command, third_environment = self.invocation(state, "exit", "third", 0, 0)
        third = subprocess.run(third_command, env=third_environment, check=False, timeout=8)
        self.assertEqual(third.returncode, 0)
        self.assertEqual(first.wait(timeout=5), 75)
        self.assertEqual(second.wait(timeout=5), 75)
        self.assertFalse(any(line.startswith("overlap ") for line in self.events.read_text().splitlines()))
        self.assertEqual(
            {self.run_id(label) for label in ("first", "second", "third")},
            {"1", "2", "3"},
        )
        for label in ("first", "second", "third"):
            self.assert_default_cache_persists(label)

    def test_routed_gate_skips_capacity_but_keeps_latest_wins(self) -> None:
        """CORE-4852: a gate routed to a Linux host does not wait for the Mac's
        repository capacity, and a newer gate of the worktree still cancels it."""
        common_dir = Path(
            self.git(self.repository, "rev-parse", "--path-format=absolute", "--git-common-dir")
        ).resolve()
        capacity = (common_dir / "beamfall-gate.capacity.lock").open("a+b")
        self.addCleanup(capacity.close)
        fcntl.flock(capacity, fcntl.LOCK_EX | fcntl.LOCK_NB)

        state = self.directory / "routed-state"
        routed_command, routed_environment = self.invocation(state, "exit", "routed", 60, 0)
        routed_environment["GATE_LATEST_ROUTED"] = "1"
        routed = subprocess.Popen(routed_command, env=routed_environment)
        self.addCleanup(self.cleanup_invocation, routed)
        self.wait_for(lambda: self.event_seen("start routed"), "routed gate waited for capacity")

        local_command, local_environment = self.invocation(state, "exit", "local", 0, 0)
        local = subprocess.Popen(local_command, env=local_environment)
        self.addCleanup(self.cleanup_invocation, local)
        self.assertEqual(routed.wait(timeout=10), 75)
        self.assertFalse(self.event_seen("start local"), "local gate ran without capacity")
        fcntl.flock(capacity, fcntl.LOCK_UN)
        self.assertEqual(local.wait(timeout=30), 0)
        self.assertTrue(self.event_seen("start local"))

    def test_routed_gate_skips_machine_slot(self) -> None:
        """CORE-4852: a routed gate holds its host's slot, not the Mac's: it
        starts while another gate holds the machine slot."""
        slot_script = self.repository / "script/gate-slot.py"
        slot_script.parent.mkdir()
        shutil.copy2(Path(__file__).resolve().parents[2] / "script/gate-slot.py", slot_script)
        slot_environment = os.environ.copy()
        for name in ("BEAMFALL_GATE_SLOT_HELD", "BEAMFALL_GATE_SLOT_NOWAIT"):
            slot_environment.pop(name, None)
        slot_environment["BEAMFALL_GATE_SLOT_DIR"] = str(self.directory / "slot")
        held = self.directory / "slot-held"
        holder = subprocess.Popen(
            [sys.executable, str(slot_script), "enqueue", "--",
             sys.executable, "-c",
             f"import pathlib, time; pathlib.Path({str(held)!r}).touch(); time.sleep(60)"],
            env=slot_environment,
        )
        self.addCleanup(lambda: (holder.terminate(), holder.wait(timeout=10)))
        self.wait_for(held.exists, "the slot holder did not start")

        command, environment = self.invocation(self.directory / "slot-state", "exit", "routed", 0, 0)
        environment.update(
            {k: v for k, v in slot_environment.items() if k == "BEAMFALL_GATE_SLOT_DIR"},
            GATE_LATEST_ROUTED="1",
        )
        for name in ("BEAMFALL_GATE_SLOT_HELD", "BEAMFALL_GATE_SLOT_NOWAIT"):
            environment.pop(name, None)
        self.assertEqual(subprocess.run(command, env=environment, timeout=30).returncode, 0)
        self.assertTrue(self.event_seen("start routed"))
        self.assertIsNone(holder.poll(), "the slot holder ended early")

    def test_outer_checks_execute_once_for_winning_generation(self) -> None:
        state = self.directory / "outer-state"
        old_command, old_environment = self.invocation(
            state, "outer-checks", "outer-old", 0.15, 0
        )
        old = subprocess.Popen(old_command, env=old_environment)
        self.addCleanup(self.cleanup_invocation, old)
        self.wait_for(
            lambda: self.event_seen("check 1 web-pre"),
            "old outer checks did not start",
        )

        new_command, new_environment = self.invocation(
            state, "outer-checks", "outer-winner", 0, 0
        )
        winner = subprocess.run(new_command, env=new_environment, check=False, timeout=8)
        self.assertEqual(winner.returncode, 0)
        self.assertEqual(old.wait(timeout=5), 75)
        winning_checks = [
            line
            for line in self.events.read_text(encoding="utf-8").splitlines()
            if line.startswith("check 2 ")
        ]
        self.assertEqual(
            winning_checks,
            [
                "check 2 web-pre",
                "check 2 pins",
                "check 2 vuln",
                "check 2 contracts",
                "check 2 web-post",
            ],
        )

    def test_outer_check_failure_propagates(self) -> None:
        command, environment = self.invocation(
            self.directory / "outer-failure-state",
            "outer-checks",
            "outer-failure",
            0,
            29,
        )
        completed = subprocess.run(command, env=environment, check=False, timeout=5)
        self.assertEqual(completed.returncode, 29)
        checks = [
            line
            for line in self.events.read_text(encoding="utf-8").splitlines()
            if line.startswith("check 1 ")
        ]
        self.assertEqual(len(checks), 5)

    def test_signals_remove_cache_after_stubborn_descendants(self) -> None:
        for signum in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(signal=signal.Signals(signum).name):
                suffix = signal.Signals(signum).name.lower()
                self.events = self.directory / f"events-{suffix}"
                self.active = self.directory / f"active-{suffix}.lock"
                self.pids = self.directory / f"pids-{suffix}"
                command, environment = self.invocation(
                    self.directory / f"state-{suffix}", "stubborn", suffix, 60, 0
                )
                process = subprocess.Popen(command, env=environment)
                self.addCleanup(self.cleanup_invocation, process)
                self.wait_for(
                    lambda: self.event_seen(f"start {suffix}")
                    and self.pids.exists()
                    and len(self.pids.read_text(encoding="utf-8").splitlines()) >= 3,
                    f"{suffix} process tree did not start",
                )
                process.send_signal(signum)
                self.assertEqual(process.wait(timeout=5), 128 + signum)
                for raw_pid in self.pids.read_text(encoding="utf-8").splitlines():
                    self.assert_process_gone(int(raw_pid))
                self.assert_default_cache_persists(suffix)

    def test_canonical_wrapper_reaps_nested_session_before_signal_cleanup(self) -> None:
        for signum in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(signal=signal.Signals(signum).name):
                suffix = f"canonical-{signal.Signals(signum).name.lower()}"
                self.events = self.directory / f"events-{suffix}"
                self.active = self.directory / f"active-{suffix}.lock"
                self.pids = self.directory / f"pids-{suffix}"
                command, environment = self.invocation(
                    self.directory / f"state-{suffix}",
                    "stubborn",
                    suffix,
                    60,
                    0,
                    supervised=True,
                )
                environment["GATE_WORKER_REAPS_DESCENDANTS"] = "1"
                environment[
                    "BEAMFALL_PROCESS_SUPERVISOR_SIGNAL_GRACE_SECONDS"
                ] = "0"
                process = subprocess.Popen(command, env=environment)
                self.addCleanup(self.cleanup_invocation, process)
                self.wait_for(
                    lambda: self.event_seen(f"start {suffix}")
                    and self.pids.exists()
                    and len(self.pids.read_text(encoding="utf-8").splitlines()) >= 3,
                    f"{suffix} nested session did not start",
                )
                process.send_signal(signum)
                self.assertEqual(process.wait(timeout=5), 128 + signum)
                for raw_pid in self.pids.read_text(encoding="utf-8").splitlines():
                    self.assert_process_gone(int(raw_pid))
                self.assert_capacity_available(self.repository)
                self.assert_default_cache_persists(suffix)

    def test_canonical_wrapper_reaps_nested_session_before_supersede(self) -> None:
        suffix = "canonical-supersede"
        state = self.directory / "canonical-supersede-state"
        old_command, old_environment = self.invocation(
            state, "stubborn", suffix, 60, 0, supervised=True
        )
        old_environment["GATE_WORKER_REAPS_DESCENDANTS"] = "1"
        old = subprocess.Popen(old_command, env=old_environment)
        self.addCleanup(self.cleanup_invocation, old)
        self.wait_for(
            lambda: self.event_seen(f"start {suffix}")
            and self.pids.exists()
            and len(self.pids.read_text(encoding="utf-8").splitlines()) >= 3,
            "canonical nested session did not start",
        )

        new_command, new_environment = self.invocation(state, "exit", "replacement", 0, 0)
        newest = subprocess.run(new_command, env=new_environment, check=False, timeout=8)
        self.assertEqual(newest.returncode, 0)
        self.assertEqual(old.wait(timeout=5), 75)
        for raw_pid in self.pids.read_text(encoding="utf-8").splitlines():
            self.assert_process_gone(int(raw_pid))
        self.assert_default_cache_persists(suffix)
        self.assert_default_cache_persists("replacement")

    def test_canonical_marker_is_not_forwarded_to_nested_generic_suite(self) -> None:
        environment = os.environ.copy()
        environment["GATE_WORKER_REAPS_DESCENDANTS"] = "1"
        environment["GATE_LATEST_STATE_DIR"] = str(self.directory / "nested-suite-state")
        environment["GATE_PROCESS_SUPERVISOR"] = str(PROCESS_SUPERVISOR)
        command = [
            sys.executable,
            str(self.runner),
            sys.executable,
            str(PROCESS_SUPERVISOR),
            "GATE_NESTED_SUITE_SUPERVISED",
            sys.executable,
            str(ROOT / "tools/gate/gate_latest_test.py"),
            (
                "GateLatestTest.test_latest_cancels_stubborn_process_tree_before_start"
            ),
        ]
        completed = subprocess.run(
            command,
            cwd=ROOT,
            env=environment,
            check=False,
            capture_output=True,
            text=True,
            timeout=20,
        )
        self.assertEqual(completed.returncode, 0, completed.stdout + completed.stderr)

    def test_linked_worktrees_serialize_without_cancelling_holder(self) -> None:
        linked = self.linked_worktree("linked-serialization")
        release = self.directory / "serialization.release"
        linked_state = self.directory / "state-linked"
        first_command, first_environment = self.invocation(
            self.directory / "state-primary",
            "release",
            "primary",
            0,
            0,
            auxiliary=release,
            runner=self.runner,
        )
        second_command, second_environment = self.invocation(
            linked_state,
            "exit",
            "linked",
            0,
            0,
            runner=linked / "tools/gate/gate_latest.py",
        )
        first = subprocess.Popen(first_command, env=first_environment)
        self.addCleanup(self.cleanup_invocation, first)
        self.wait_for(lambda: self.event_seen("start primary"), "primary gate did not start")
        second_stderr = self.directory / "linked.stderr"
        with second_stderr.open("wb") as stream:
            second = subprocess.Popen(second_command, env=second_environment, stderr=stream)
        self.addCleanup(self.cleanup_invocation, second)
        self.wait_for(
            lambda: (linked_state / "generation").exists(),
            "linked coordinator did not reach capacity queue",
        )
        time.sleep(0.15)
        self.assertIsNone(second.poll(), "linked gate did not queue")
        self.assertFalse(self.event_seen("start linked"))
        # CORE-1321: a queued gate says what it waits for and who holds it.
        self.wait_for(
            lambda: "waiting for gate capacity" in second_stderr.read_text(encoding="utf-8"),
            "queued gate never announced its capacity wait",
        )
        self.assertRegex(
            second_stderr.read_text(encoding="utf-8"),
            rf"held by pid {first.pid} gate run 1 in {re.escape(str(self.repository.resolve()))}",
        )
        release.touch()
        self.assertEqual(first.wait(timeout=5), 0)
        self.assertEqual(second.wait(timeout=5), 0)
        self.assertEqual(
            self.events.read_text(encoding="utf-8").splitlines(),
            ["start primary", "end primary", "start linked", "end linked"],
        )
        self.assert_capacity_available(self.repository)

    def test_distinct_repositories_run_concurrently(self) -> None:
        second_repository = self.init_fixture_repository(
            self.directory / "second-repository"
        )
        barrier = self.directory / "barrier"
        first_command, first_environment = self.invocation(
            self.directory / "state-a",
            "barrier",
            "a",
            0,
            0,
            active=self.directory / "active-a",
            auxiliary=barrier,
            runner=self.runner,
        )
        second_command, second_environment = self.invocation(
            self.directory / "state-b",
            "barrier",
            "b",
            0,
            0,
            active=self.directory / "active-b",
            auxiliary=barrier,
            runner=second_repository / "tools/gate/gate_latest.py",
        )
        first = subprocess.Popen(first_command, env=first_environment)
        second = subprocess.Popen(second_command, env=second_environment)
        self.addCleanup(self.cleanup_invocation, first)
        self.addCleanup(self.cleanup_invocation, second)
        self.assertEqual(first.wait(timeout=8), 0)
        self.assertEqual(second.wait(timeout=8), 0)
        self.assert_default_cache_persists("a")
        self.assert_default_cache_persists("b")

    def test_queued_waiter_signals_leave_no_worker_or_capacity_owner(self) -> None:
        linked = self.linked_worktree("linked-queued-signals")
        for signum in (signal.SIGINT, signal.SIGTERM):
            with self.subTest(signal=signal.Signals(signum).name):
                suffix = signal.Signals(signum).name.lower()
                self.events = self.directory / f"queued-events-{suffix}"
                waiter_pids = self.directory / f"queued-pids-{suffix}"
                holder_release = self.directory / f"queued-holder-release-{suffix}"
                waiter_state = self.directory / f"waiter-state-{suffix}"
                holder_command, holder_environment = self.invocation(
                    self.directory / f"holder-state-{suffix}",
                    "release",
                    f"holder-{suffix}",
                    0,
                    0,
                    auxiliary=holder_release,
                    runner=self.runner,
                )
                holder = subprocess.Popen(holder_command, env=holder_environment)
                self.addCleanup(self.cleanup_invocation, holder)
                self.wait_for(
                    lambda: self.event_seen(f"start holder-{suffix}"),
                    f"{suffix} holder did not start",
                )
                waiter_command, waiter_environment = self.invocation(
                    waiter_state,
                    "stubborn",
                    f"waiter-{suffix}",
                    60,
                    0,
                    auxiliary=waiter_pids,
                    runner=linked / "tools/gate/gate_latest.py",
                    coordinator_supervised=True,
                )
                waiter = subprocess.Popen(waiter_command, env=waiter_environment)
                self.addCleanup(self.cleanup_invocation, waiter)
                try:
                    self.wait_for(
                        lambda: (waiter_state / "generation").exists(),
                        f"{suffix} waiter did not reach capacity queue",
                    )
                    self.assertIsNone(waiter.poll(), "capacity waiter did not queue")
                    self.assertFalse(self.event_seen(f"start waiter-{suffix}"))
                    waiter.send_signal(signum)
                    self.assertEqual(waiter.wait(timeout=30), 128 + signum)
                    self.assertFalse(waiter_pids.exists(), "queued waiter spawned descendants")
                finally:
                    # Release capacity even on failure so the next subtest's
                    # holder is not stranded behind this one.
                    holder_release.touch()
                self.assertEqual(holder.wait(timeout=30), 0)
                self.assertTrue(self.event_seen(f"end holder-{suffix}"))
                self.assert_capacity_available(self.repository)

    def test_capacity_handoff_signals_do_not_exec_or_raise_timeouts(self) -> None:
        timeout_name = "BEAMFALL_PROCESS_SUPERVISOR_SIGNAL_GRACE_SECONDS"
        scenarios = (
            ("default", "restoration"),
            ("ignored", "post-check"),
            ("blocked", "post-check"),
        )
        for signum, (signal_state, delivery_point) in (
            (signum, scenario)
            for signum in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM)
            for scenario in scenarios
        ):
            with self.subTest(
                signal=signal.Signals(signum).name,
                state=signal_state,
                point=delivery_point,
            ):
                suffix = signal.Signals(signum).name.lower()
                case = f"{suffix}-{signal_state}-{delivery_point}"
                self.events = self.directory / f"handoff-events-{case}"
                release = self.directory / f"handoff-release-{case}"
                stderr_path = self.directory / f"handoff-stderr-{case}"
                worker_command, environment = self.invocation(
                    self.directory / f"handoff-state-{case}",
                    "release",
                    f"handoff-{case}",
                    0,
                    0,
                    auxiliary=release,
                )
                command = [
                    *worker_command[:2],
                    sys.executable,
                    str(self.capacity_transition_probe),
                    str(CAPACITY),
                    str(int(signum)),
                    signal_state,
                    delivery_point,
                    "--",
                    *worker_command[2:],
                ]
                environment["GATE_WORKER_REAPS_DESCENDANTS"] = "1"
                environment["GATE_PROCESS_SUPERVISOR"] = str(
                    self.supervisor_timeout_probe
                )
                environment["GATE_TEST_REAL_PROCESS_SUPERVISOR"] = str(
                    PROCESS_SUPERVISOR
                )
                environment.pop(timeout_name, None)
                with stderr_path.open("w", encoding="utf-8") as stderr:
                    process = subprocess.Popen(
                        command,
                        cwd=self.repository,
                        env=environment,
                        stderr=stderr,
                    )
                self.addCleanup(self.cleanup_invocation, process)
                try:
                    self.wait_for(
                        lambda: process.poll() is not None
                        or self.event_seen(f"start handoff-{case}"),
                        f"{case} handoff interruption produced no outcome",
                    )
                    with self.subTest(enforcement="interruption-status"):
                        self.assertEqual(process.poll(), 128 + signum)
                    with self.subTest(enforcement="capacity-release"):
                        self.assert_capacity_available(self.repository)
                    with self.subTest(enforcement="no-command"):
                        self.assertFalse(
                            self.event_seen(f"start handoff-{case}"),
                            "interrupted capacity handoff started its command",
                        )
                    with self.subTest(enforcement="no-raised-timeout"):
                        self.assertNotIn(
                            "timeout",
                            stderr_path.read_text(encoding="utf-8").lower(),
                        )
                finally:
                    self.cleanup_invocation(process)

    def test_running_holder_signals_release_capacity_after_descendants(self) -> None:
        linked = self.linked_worktree("linked-holder-signals")
        for signum in (signal.SIGINT, signal.SIGTERM):
            with self.subTest(signal=signal.Signals(signum).name):
                suffix = signal.Signals(signum).name.lower()
                self.events = self.directory / f"holder-events-{suffix}"
                self.pids = self.directory / f"holder-pids-{suffix}"
                waiter_state = self.directory / f"released-state-{suffix}"
                holder_command, holder_environment = self.invocation(
                    self.directory / f"running-state-{suffix}",
                    "stubborn",
                    f"running-{suffix}",
                    60,
                    0,
                    supervised=True,
                    runner=self.runner,
                )
                holder_environment["GATE_WORKER_REAPS_DESCENDANTS"] = "1"
                holder = subprocess.Popen(holder_command, env=holder_environment)
                self.addCleanup(self.cleanup_invocation, holder)
                self.wait_for(
                    lambda: self.event_seen(f"start running-{suffix}")
                    and self.pids.exists()
                    and len(self.pids.read_text(encoding="utf-8").splitlines()) >= 3,
                    f"{suffix} holder descendants did not start",
                )
                waiter_command, waiter_environment = self.invocation(
                    waiter_state,
                    "exit",
                    f"released-{suffix}",
                    0,
                    0,
                    runner=linked / "tools/gate/gate_latest.py",
                )
                waiter = subprocess.Popen(waiter_command, env=waiter_environment)
                self.addCleanup(self.cleanup_invocation, waiter)
                self.wait_for(
                    lambda: (waiter_state / "generation").exists(),
                    f"{suffix} waiter did not reach capacity queue",
                )
                self.assertFalse(self.event_seen(f"start released-{suffix}"))
                holder.send_signal(signum)
                self.assertEqual(holder.wait(timeout=30), 128 + signum)
                for raw_pid in self.pids.read_text(encoding="utf-8").splitlines():
                    self.assert_process_gone(int(raw_pid))
                self.assertEqual(waiter.wait(timeout=30), 0)
                self.assertTrue(self.event_seen(f"start released-{suffix}"))
                self.assert_capacity_available(self.repository)

    def test_sigkill_direct_holder_retires_stable_descendants_before_capacity(self) -> None:
        linked = self.linked_worktree("linked-holder-sigkill")
        suffix = "holder-sigkill"
        self.events = self.directory / f"events-{suffix}"
        self.pids = self.directory / f"pids-{suffix}"
        holder_command, holder_environment = self.invocation(
            self.directory / "holder-sigkill-state",
            "stubborn",
            suffix,
            60,
            0,
            supervised=True,
            runner=self.runner,
        )
        holder_environment["GATE_WORKER_REAPS_DESCENDANTS"] = "1"
        holder_wrapper = subprocess.Popen(holder_command, env=holder_environment)
        self.addCleanup(self.cleanup_invocation, holder_wrapper)
        self.wait_for(
            lambda: self.event_seen(f"start {suffix}")
            and self.pids.exists()
            and len(self.pids.read_text(encoding="utf-8").splitlines()) >= 3,
            "SIGKILL holder descendants did not start",
        )

        fixture_root = int(self.pids.read_text(encoding="utf-8").splitlines()[0])
        chain = [fixture_root]
        while chain[-1] != holder_wrapper.pid:
            parent = PROCESS_SUPERVISOR_MODULE.process_parent_id(chain[-1])
            self.assertIsNotNone(parent, f"incomplete holder ancestry: {chain}")
            self.assertNotIn(parent, chain, f"cyclic holder ancestry: {chain}")
            chain.append(parent)
        self.assertGreaterEqual(
            len(chain),
            4,
            "canonical coordinator was not independently parent-loss supervised",
        )
        direct_holder = chain[-2]
        holder_identities = self.descendant_identities(direct_holder)
        recorded = {
            int(raw_pid)
            for raw_pid in self.pids.read_text(encoding="utf-8").splitlines()
        }
        self.assertTrue(
            recorded <= {pid for pid, _ in holder_identities},
            "stable holder snapshot missed recorded descendants",
        )

        waiter_command, waiter_environment = self.invocation(
            self.directory / "holder-sigkill-waiter-state",
            "exit",
            "holder-sigkill-released",
            0,
            0,
            runner=linked / "tools/gate/gate_latest.py",
        )
        waiter = subprocess.Popen(waiter_command, env=waiter_environment)
        self.addCleanup(self.cleanup_invocation, waiter)
        self.wait_for(
            lambda: (
                self.directory / "holder-sigkill-waiter-state" / "generation"
            ).exists(),
            "SIGKILL waiter did not reach capacity queue",
        )
        self.assertFalse(self.event_seen("start holder-sigkill-released"))

        os.kill(direct_holder, signal.SIGKILL)
        # Load-tolerant exit wait (CORE-1410): returns as soon as the wrapper exits; 30s only bounds a hang.
        self.assertEqual(holder_wrapper.wait(timeout=30), 137)
        self.wait_for(
            lambda: self.event_seen("start holder-sigkill-released"),
            "capacity remained unavailable after direct holder SIGKILL",
        )
        residual = {
            identity
            for identity in holder_identities
            if PROCESS_SUPERVISOR_MODULE.process_identity(identity[0]) == identity
        }
        self.assertFalse(
            residual,
            f"capacity became available before stable holder descendants retired: {residual}",
        )
        self.assertEqual(waiter.wait(timeout=30), 0)
        self.assert_capacity_available(self.repository)

    def test_distinct_runs_share_persistent_cache(self) -> None:
        # GATE-GOCACHE-PERSIST-1: concurrent runs without an explicit
        # GOCACHE now share the one persistent default cache dir (Go's
        # build/test cache is designed for concurrent access), instead of
        # each run getting an isolated, discarded tempdir.
        barrier = self.directory / "cache-barrier"
        second_repository = self.init_fixture_repository(
            self.directory / "cache-second-repository"
        )
        processes = []
        for label, runner in (
            ("cache-a", self.runner),
            ("cache-b", second_repository / "tools/gate/gate_latest.py"),
        ):
            command, environment = self.invocation(
                self.directory / f"state-{label}",
                "cache",
                label,
                0.1,
                0,
                active=self.directory / f"active-{label}",
                auxiliary=barrier,
                runner=runner,
            )
            process = subprocess.Popen(command, env=environment)
            self.addCleanup(self.cleanup_invocation, process)
            processes.append(process)
        for process in processes:
            self.assertEqual(process.wait(timeout=8), 0)
        caches = [self.cache_path(label) for label in ("cache-a", "cache-b")]
        self.assertEqual(caches[0], caches[1])
        for cache in caches:
            self.assertTrue(cache.is_absolute())
            self.assertTrue(cache.exists())

    def test_lint_inherits_caller_cache(self) -> None:
        binary_dir = self.directory / "bin"
        binary_dir.mkdir()
        capture = self.directory / "lint-environment"
        fake_lint = binary_dir / "golangci-lint"
        fake_lint.write_text(
            '#!/bin/sh\nprintf "%s\\n%s\\n" "$GOCACHE" "$*" > "$LINT_CAPTURE"\n',
            encoding="utf-8",
        )
        fake_lint.chmod(0o755)
        environment = os.environ.copy()
        environment["PATH"] = f"{binary_dir}{os.pathsep}{environment['PATH']}"
        environment["GOCACHE"] = str(self.directory / "lint cache")
        environment["LINT_CAPTURE"] = str(capture)
        completed = subprocess.run(
            ["make", "-s", "lint"],
            cwd=ROOT,
            env=environment,
            check=False,
            capture_output=True,
            text=True,
            timeout=5,
        )
        self.assertEqual(completed.returncode, 0, completed.stderr)
        self.assertEqual(
            capture.read_text(encoding="utf-8").splitlines(),
            [environment["GOCACHE"], "run --allow-serial-runners ./..."],
        )

    def preflight_lock_path(self, repository: Path) -> Path:
        common_dir = Path(
            self.git(
                repository, "rev-parse", "--path-format=absolute", "--git-common-dir"
            )
        ).resolve()
        return common_dir / "beamfall-gate.preflight.lock"

    def preflight_queue_dir(self, repository: Path) -> Path:
        common_dir = Path(
            self.git(
                repository, "rev-parse", "--path-format=absolute", "--git-common-dir"
            )
        ).resolve()
        return common_dir / "beamfall-gate.preflight.queue"

    def preflight_waiter_files(self, repository: Path) -> list[Path]:
        queue_dir = self.preflight_queue_dir(repository)
        if not queue_dir.is_dir():
            return []
        return sorted(queue_dir.glob("*.waiter"))

    def assert_preflight_available(self, repository: Path) -> None:
        with self.preflight_lock_path(repository).open("a+b") as stream:
            fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_preflight_fifo_forward_progress_under_repeated_arrivals(self) -> None:
        """CORE-4959: an older eligible preflight waiter makes forward progress
        in FIFO arrival order across linked worktrees under repeated arrivals."""
        worktrees = {
            name: self.linked_worktree(f"preflight-fifo-{name}")
            for name in ("a", "b", "c", "d")
        }
        release = self.directory / "preflight-fifo.release"
        holder_cmd, holder_env = self.invocation(
            self.directory / "state-fifo-holder",
            "release",
            "holder",
            0,
            0,
            auxiliary=release,
            runner=self.runner,
        )
        holder_env["GATE_PREFLIGHT"] = "1"
        holder = subprocess.Popen(holder_cmd, env=holder_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, holder)
        self.wait_for(
            lambda: (self.directory / "preflight-fifo.release.ready").exists(),
            "preflight holder did not start",
        )

        # Queue wt-a first, then wt-b, wt-c, wt-d in order, confirming each
        # arrival has entered the FIFO queue before the next arrives.
        waiters: dict[str, subprocess.Popen] = {}
        for index, name in enumerate(("a", "b", "c", "d"), start=1):
            cmd, env = self.invocation(
                self.directory / f"state-fifo-{name}",
                "exit",
                f"wt-{name}",
                0.05,
                0,
                runner=worktrees[name] / "tools/gate/gate_latest.py",
            )
            env["GATE_PREFLIGHT"] = "1"
            proc = subprocess.Popen(cmd, env=env, stderr=subprocess.DEVNULL)
            self.addCleanup(self.cleanup_invocation, proc)
            waiters[name] = proc
            self.wait_for(
                lambda count=index: len(self.preflight_waiter_files(self.repository)) >= count,
                f"wt-{name} did not enter preflight queue",
            )

        # Repeatedly arrive in wt-d while wt-a is still waiting; each newer
        # generation in wt-d supersedes the previous one and goes to the back.
        superseded_d: list[subprocess.Popen] = []
        for wave in range(2):
            superseded_d.append(waiters["d"])
            cmd, env = self.invocation(
                self.directory / "state-fifo-d",
                "exit",
                f"wt-d-wave-{wave + 1}",
                0.02,
                0,
                runner=worktrees["d"] / "tools/gate/gate_latest.py",
            )
            env["GATE_PREFLIGHT"] = "1"
            proc = subprocess.Popen(cmd, env=env, stderr=subprocess.DEVNULL)
            self.addCleanup(self.cleanup_invocation, proc)
            waiters["d"] = proc
            self.assertEqual(superseded_d[-1].wait(timeout=15), 75)

        release.touch()
        self.assertEqual(holder.wait(timeout=15), 0)
        for name in ("a", "b", "c", "d"):
            self.assertEqual(waiters[name].wait(timeout=30), 0)

        starts = [
            line.removeprefix("start ")
            for line in self.events.read_text(encoding="utf-8").splitlines()
            if line.startswith("start ")
        ]
        self.assertEqual(starts, ["holder", "wt-a", "wt-b", "wt-c", "wt-d-wave-2"])
        self.assertNotIn("overlap ", self.events.read_text(encoding="utf-8"))
        self.assertEqual(self.preflight_waiter_files(self.repository), [])
        self.assert_preflight_available(self.repository)

    def test_preflight_measures_queue_time_separately_from_execution(self) -> None:
        """CORE-4959: queue wait time is measured and recorded separately from
        worker execution time."""
        linked = self.linked_worktree("preflight-timing")
        release = self.directory / "preflight-timing.release"
        holder_state = self.directory / "state-timing-holder"
        waiter_state = self.directory / "state-timing-waiter"

        holder_cmd, holder_env = self.invocation(
            holder_state,
            "release",
            "timing-holder",
            0,
            0,
            auxiliary=release,
            runner=self.runner,
        )
        holder_env["GATE_PREFLIGHT"] = "1"
        holder = subprocess.Popen(holder_cmd, env=holder_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, holder)
        self.wait_for(
            lambda: (self.directory / "preflight-timing.release.ready").exists(),
            "timing holder did not start",
        )

        waiter_stderr = self.directory / "timing-waiter.stderr"
        waiter_cmd, waiter_env = self.invocation(
            waiter_state,
            "exit",
            "timing-waiter",
            0.05,
            0,
            runner=linked / "tools/gate/gate_latest.py",
        )
        waiter_env["GATE_PREFLIGHT"] = "1"
        with waiter_stderr.open("wb") as stream:
            waiter = subprocess.Popen(waiter_cmd, env=waiter_env, stderr=stream)
        self.addCleanup(self.cleanup_invocation, waiter)
        self.wait_for(
            lambda: "waiting for the gate-preflight lock"
            in waiter_stderr.read_text(encoding="utf-8", errors="replace"),
            "waiter did not announce preflight wait",
        )
        time.sleep(0.30)
        release.touch()
        self.assertEqual(holder.wait(timeout=15), 0)
        self.assertEqual(waiter.wait(timeout=15), 0)

        holder_timing = json.loads(
            (holder_state / "preflight" / "timing.json").read_text(encoding="utf-8")
        )
        waiter_timing = json.loads(
            (waiter_state / "preflight" / "timing.json").read_text(encoding="utf-8")
        )
        self.assertEqual(holder_timing["lane"], "preflight")
        self.assertEqual(holder_timing["outcome"], "completed")
        self.assertEqual(holder_timing["exit_code"], 0)
        self.assertGreaterEqual(holder_timing["execution_seconds"], 0.25)
        self.assertLess(holder_timing["queue_seconds"], holder_timing["execution_seconds"])

        self.assertEqual(waiter_timing["lane"], "preflight")
        self.assertEqual(waiter_timing["outcome"], "completed")
        self.assertEqual(waiter_timing["exit_code"], 0)
        self.assertGreaterEqual(waiter_timing["queue_seconds"], 0.25)
        self.assertGreaterEqual(waiter_timing["capacity_queue_seconds"], 0.25)
        self.assertLess(waiter_timing["execution_seconds"], waiter_timing["queue_seconds"])
        self.assertAlmostEqual(
            waiter_timing["total_seconds"],
            waiter_timing["queue_seconds"] + waiter_timing["execution_seconds"],
            places=3,
        )
        self.assertEqual(waiter_timing["initial_queue_position"], 1)
        self.assertGreaterEqual(waiter_timing["max_queue_depth"], 1)
        self.assertTrue(
            any(f"pid {holder.pid}" in h for h in waiter_timing["holders_seen"]),
            waiter_timing["holders_seen"],
        )
        stderr_text = waiter_stderr.read_text(encoding="utf-8")
        self.assertIn("queue position 1 of 1", stderr_text)
        self.assertIn("acquired the gate-preflight lock", stderr_text)
        self.assertIn("preflight timing: queue=", stderr_text)

    def test_preflight_queue_latest_generation_supersedes_without_cutting_in_line(
        self,
    ) -> None:
        """CORE-4959: superseding a queued preflight in worktree A cancels A's
        older generation and puts A's newer generation behind worktree B."""
        wt_a = self.linked_worktree("preflight-sup-a")
        wt_b = self.linked_worktree("preflight-sup-b")
        release = self.directory / "preflight-sup.release"

        holder_cmd, holder_env = self.invocation(
            self.directory / "state-sup-holder",
            "release",
            "sup-holder",
            0,
            0,
            auxiliary=release,
            runner=self.runner,
        )
        holder_env["GATE_PREFLIGHT"] = "1"
        holder = subprocess.Popen(holder_cmd, env=holder_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, holder)
        self.wait_for(
            lambda: (self.directory / "preflight-sup.release.ready").exists(),
            "sup holder did not start",
        )

        a1_cmd, a1_env = self.invocation(
            self.directory / "state-sup-a",
            "exit",
            "a1",
            0,
            0,
            runner=wt_a / "tools/gate/gate_latest.py",
        )
        a1_env["GATE_PREFLIGHT"] = "1"
        a1 = subprocess.Popen(a1_cmd, env=a1_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, a1)
        self.wait_for(
            lambda: len(self.preflight_waiter_files(self.repository)) >= 1,
            "a1 did not enqueue",
        )

        b1_cmd, b1_env = self.invocation(
            self.directory / "state-sup-b",
            "exit",
            "b1",
            0,
            0,
            runner=wt_b / "tools/gate/gate_latest.py",
        )
        b1_env["GATE_PREFLIGHT"] = "1"
        b1 = subprocess.Popen(b1_cmd, env=b1_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, b1)
        self.wait_for(
            lambda: len(self.preflight_waiter_files(self.repository)) >= 2,
            "b1 did not enqueue",
        )

        a2_cmd, a2_env = self.invocation(
            self.directory / "state-sup-a",
            "exit",
            "a2",
            0,
            0,
            runner=wt_a / "tools/gate/gate_latest.py",
        )
        a2_env["GATE_PREFLIGHT"] = "1"
        a2 = subprocess.Popen(a2_cmd, env=a2_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, a2)
        self.assertEqual(a1.wait(timeout=15), 75)

        release.touch()
        self.assertEqual(holder.wait(timeout=15), 0)
        self.assertEqual(b1.wait(timeout=15), 0)
        self.assertEqual(a2.wait(timeout=15), 0)
        starts = [
            line.removeprefix("start ")
            for line in self.events.read_text(encoding="utf-8").splitlines()
            if line.startswith("start ")
        ]
        self.assertEqual(starts, ["sup-holder", "b1", "a2"])
        self.assertEqual(self.preflight_waiter_files(self.repository), [])
        self.assert_preflight_available(self.repository)

    def test_preflight_queue_cancellation_and_sigkill_crash_recovery(self) -> None:
        """CORE-4959: a cancelled or SIGKILLed waiter in the preflight queue
        never blocks subsequent waiters from acquiring the preflight lock."""
        wt_cancel = self.linked_worktree("preflight-cancel")
        wt_crash = self.linked_worktree("preflight-crash")
        wt_tail = self.linked_worktree("preflight-tail")
        release = self.directory / "preflight-crash.release"

        holder_cmd, holder_env = self.invocation(
            self.directory / "state-crash-holder",
            "release",
            "crash-holder",
            0,
            0,
            auxiliary=release,
            runner=self.runner,
        )
        holder_env["GATE_PREFLIGHT"] = "1"
        holder = subprocess.Popen(holder_cmd, env=holder_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, holder)
        self.wait_for(
            lambda: (self.directory / "preflight-crash.release.ready").exists(),
            "crash holder did not start",
        )

        cancel_cmd, cancel_env = self.invocation(
            self.directory / "state-crash-cancel",
            "exit",
            "cancelled",
            0,
            0,
            runner=wt_cancel / "tools/gate/gate_latest.py",
        )
        cancel_env["GATE_PREFLIGHT"] = "1"
        cancelled = subprocess.Popen(cancel_cmd, env=cancel_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, cancelled)
        self.wait_for(
            lambda: len(self.preflight_waiter_files(self.repository)) >= 1,
            "cancelled waiter did not enqueue",
        )

        crash_cmd, crash_env = self.invocation(
            self.directory / "state-crash-kill",
            "exit",
            "crashed",
            0,
            0,
            runner=wt_crash / "tools/gate/gate_latest.py",
        )
        crash_env["GATE_PREFLIGHT"] = "1"
        crashed = subprocess.Popen(crash_cmd, env=crash_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, crashed)
        self.wait_for(
            lambda: len(self.preflight_waiter_files(self.repository)) >= 2,
            "crashed waiter did not enqueue",
        )

        tail_cmd, tail_env = self.invocation(
            self.directory / "state-crash-tail",
            "exit",
            "tail",
            0,
            0,
            runner=wt_tail / "tools/gate/gate_latest.py",
        )
        tail_env["GATE_PREFLIGHT"] = "1"
        tail = subprocess.Popen(tail_cmd, env=tail_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, tail)
        self.wait_for(
            lambda: len(self.preflight_waiter_files(self.repository)) >= 3,
            "tail waiter did not enqueue",
        )

        cancelled.send_signal(signal.SIGTERM)
        self.assertEqual(cancelled.wait(timeout=15), 128 + signal.SIGTERM)

        os.kill(crashed.pid, signal.SIGKILL)
        self.assertEqual(crashed.wait(timeout=15), -signal.SIGKILL)

        release.touch()
        self.assertEqual(holder.wait(timeout=15), 0)
        self.assertEqual(tail.wait(timeout=15), 0)
        starts = [
            line.removeprefix("start ")
            for line in self.events.read_text(encoding="utf-8").splitlines()
            if line.startswith("start ")
        ]
        self.assertEqual(starts, ["crash-holder", "tail"])
        self.assertEqual(self.preflight_waiter_files(self.repository), [])
        self.assert_preflight_available(self.repository)

    def test_preflight_queue_does_not_acquire_machine_slot(self) -> None:
        """CORE-4959: queued preflights across worktrees serialize on the single
        preflight lock and never acquire or wait for the full machine slot."""
        slot_script = self.repository / "script/gate-slot.py"
        slot_script.parent.mkdir(exist_ok=True)
        shutil.copy2(
            Path(__file__).resolve().parents[2] / "script/gate-slot.py", slot_script
        )
        slot_dir = self.directory / "preflight-machine-slot"
        slot_env = os.environ.copy()
        for name in ("BEAMFALL_GATE_SLOT_HELD", "BEAMFALL_GATE_SLOT_NOWAIT"):
            slot_env.pop(name, None)
        slot_env["BEAMFALL_GATE_SLOT_DIR"] = str(slot_dir)
        held = self.directory / "preflight-slot-held"
        slot_holder = subprocess.Popen(
            [
                sys.executable,
                str(slot_script),
                "enqueue",
                "--",
                sys.executable,
                "-c",
                f"import pathlib, time; pathlib.Path({str(held)!r}).touch(); time.sleep(60)",
            ],
            env=slot_env,
        )
        self.addCleanup(lambda: (slot_holder.terminate(), slot_holder.wait(timeout=10)))
        self.wait_for(held.exists, "machine slot holder did not start")

        linked = self.linked_worktree("preflight-no-slot")
        release = self.directory / "preflight-no-slot.release"
        first_cmd, first_env = self.invocation(
            self.directory / "state-noslot-1",
            "release",
            "noslot-1",
            0,
            0,
            auxiliary=release,
            runner=self.runner,
        )
        second_cmd, second_env = self.invocation(
            self.directory / "state-noslot-2",
            "exit",
            "noslot-2",
            0,
            0,
            runner=linked / "tools/gate/gate_latest.py",
        )
        for env in (first_env, second_env):
            env["GATE_PREFLIGHT"] = "1"
            env["BEAMFALL_GATE_SLOT_DIR"] = str(slot_dir)
            for name in ("BEAMFALL_GATE_SLOT_HELD", "BEAMFALL_GATE_SLOT_NOWAIT"):
                env.pop(name, None)

        first = subprocess.Popen(first_cmd, env=first_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, first)
        self.wait_for(
            lambda: (self.directory / "preflight-no-slot.release.ready").exists(),
            "first preflight waited on the machine slot",
        )
        second = subprocess.Popen(second_cmd, env=second_env, stderr=subprocess.DEVNULL)
        self.addCleanup(self.cleanup_invocation, second)
        self.wait_for(
            lambda: len(self.preflight_waiter_files(self.repository)) >= 1,
            "second preflight did not enqueue",
        )
        release.touch()
        self.assertEqual(first.wait(timeout=15), 0)
        self.assertEqual(second.wait(timeout=15), 0)
        self.assertIsNone(slot_holder.poll(), "machine slot holder was disturbed")
        starts = [
            line.removeprefix("start ")
            for line in self.events.read_text(encoding="utf-8").splitlines()
            if line.startswith("start ")
        ]
        self.assertEqual(starts, ["noslot-1", "noslot-2"])
        self.assertEqual(self.preflight_waiter_files(self.repository), [])
        self.assert_preflight_available(self.repository)


FAKE_GATE_BODY = r'''#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
printf '%s\n' "$$" >>"$FAKE_GATE_PIDS"
printf 'start\n' >>"$FAKE_GATE_EVENTS"
if python3 script/gate-capacity.py --held "$PWD"; then
  printf 'capacity held\n' >>"$FAKE_GATE_EVENTS"
else
  printf 'capacity free\n' >>"$FAKE_GATE_EVENTS"
fi
if [ -n "${FAKE_GATE_RELEASE:-}" ]; then
  : >"$FAKE_GATE_RELEASE.ready"
  while [ ! -e "$FAKE_GATE_RELEASE" ]; do
    sleep 0.02
  done
fi
printf 'end\n' >>"$FAKE_GATE_EVENTS"
'''

# Inherited gate/coordinator state that would change the routing under test
# when this suite itself runs inside a canonical gate.
CANONICAL_ROUTING_ENV = (
    "BEAMFALL_GATE_CAPACITY_FD",
    "BEAMFALL_GATE_CAPACITY_HELD",
    "BEAMFALL_GATE_FIXTURE_GUARDED",
    "GATE_LATEST_COORDINATOR_SUPERVISED",
    "GATE_LATEST_STATE_DIR",
    "GATE_PREFLIGHT",
    "GATE_PROCESS_SUPERVISED",
    "GATE_PROCESS_SUPERVISOR",
    "GATE_RUN_ID",
    "GATE_WORKER_REAPS_DESCENDANTS",
    "MAKEFLAGS",
    "MAKELEVEL",
    "MFLAGS",
)


class EvidenceWrappedCanonicalGateTest(unittest.TestCase):
    """GATECAP-NESTED-REENTRY-1 (CORE-0392): the real evidence-wrapper ->
    make gate -> gate-entry -> fixture guard -> coordinator routing, with only
    the gate body faked."""

    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        self.directory = Path(self.temporary.name)
        self.repository = self.directory / "repository"
        self.events = self.directory / "events"
        self.pids = self.directory / "pids"
        self.release = self.directory / "release"
        # Registered first so it runs after every per-process cleanup.
        self.addCleanup(self.temporary.cleanup)
        self.init_fixture_repository()

    def canonical_recipe(self, target: str) -> str:
        lines = (ROOT / "Makefile").read_text(encoding="utf-8").splitlines()
        for index, line in enumerate(lines):
            if line.startswith(f"{target}:"):
                recipe = lines[index + 1]
                self.assertTrue(recipe.startswith("\t"), recipe)
                self.assertIn("tools/gate/gate-entry.sh", recipe)
                return recipe
        self.fail(f"Makefile has no {target} target")

    def init_fixture_repository(self) -> None:
        repository = self.repository
        (repository / "tools/gate").mkdir(parents=True)
        (repository / "script").mkdir()
        for relative in (
            "tools/gate/gate-entry.sh",
            "tools/gate/gate_latest.py",
            "script/gate-capacity.py",
            "script/gate-fixture-guard.py",
            "script/gate-host.sh",
            "script/run-with-evidence.sh",
            "script/test-process-supervisor.py",
        ):
            shutil.copy2(ROOT / relative, repository / relative)
        body = repository / "tools/gate/gate.sh"
        body.write_text(FAKE_GATE_BODY, encoding="utf-8")
        body.chmod(0o755)
        # gate-entry's repository-wide prerequisites, stubbed green so the
        # full-gate routing runs as it does for real (CORE-1321: preflight no
        # longer shares that routing, so it cannot stand in for it).
        for relative in (
            "script/consumer_pin_freshness_test.py",
            "script/consumer-pin-freshness.py",
        ):
            (repository / relative).write_text("", encoding="utf-8")
        prerequisites = (
            "seeded-red-canary-controls relay-vector-freshness-prove "
            "relay-vector-freshness sibling-freshness"
        )
        # The canonical recipes byte-for-byte, minus prerequisites that need
        # the full repository.
        (repository / "Makefile").write_text(
            f"gate:\n{self.canonical_recipe('gate')}\n"
            f"gate-preflight:\n{self.canonical_recipe('gate-preflight')}\n"
            f"{prerequisites}:\n\t@:\n",
            encoding="utf-8",
        )
        (repository / ".gitignore").write_text(".agent-evidence/\n", encoding="utf-8")
        for args in (
            ("init", "-q", "-b", "main"),
            ("config", "user.email", "gate-test@example.invalid"),
            ("config", "user.name", "Gate Test"),
            ("add", "."),
            ("-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture"),
        ):
            subprocess.run(
                ["git", "-C", str(repository), *args],
                check=True,
                capture_output=True,
            )

    def environment(self, *, release: bool = False) -> dict[str, str]:
        environment = os.environ.copy()
        for name in CANONICAL_ROUTING_ENV:
            environment.pop(name, None)
        environment["GATE_CANCEL_GRACE_SECONDS"] = "0.15"
        environment["GATE_LATEST_GOCACHE_DIR"] = str(self.directory / "gocache")
        environment["AGENT_EVIDENCE_DIR"] = str(self.directory / "evidence")
        environment["FAKE_GATE_EVENTS"] = str(self.events)
        environment["FAKE_GATE_PIDS"] = str(self.pids)
        if release:
            environment["FAKE_GATE_RELEASE"] = str(self.release)
        return environment

    def evidence_wrapped(self) -> list[str]:
        return ["script/run-with-evidence.sh", "--label", "gate", "--", "make", "gate"]

    def start(self, command: list[str], environment: dict[str, str]) -> subprocess.Popen:
        process = subprocess.Popen(
            command,
            cwd=self.repository,
            env=environment,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )
        self.addCleanup(self.cleanup_process, process)
        return process

    def cleanup_process(self, process: subprocess.Popen) -> None:
        self.release.touch()
        if process.poll() is None:
            process.terminate()
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=10)
        if process.stderr is not None:
            process.stderr.close()

    # Every wait below is a handshake on an observable event (a process exit,
    # a ready file, a process disappearing), bounded only as a hang guard. The
    # bound is not a speed assertion: at load 13+ with ~1500 host processes a
    # 30 s bound produced false reds (CORE-2136).
    HANG_GUARD_SECONDS = 120

    def wait_exit(self, process: subprocess.Popen, message: str) -> int:
        try:
            return process.wait(timeout=self.HANG_GUARD_SECONDS)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=10)
            self.fail(message)

    def wait_for(
        self, predicate, message: str, *, watch: subprocess.Popen | None = None
    ) -> None:
        """Wait until predicate() holds. With watch, fail at once if that
        process exits first, since the awaited event can then never happen."""
        deadline = time.monotonic() + self.HANG_GUARD_SECONDS
        while time.monotonic() < deadline:
            if predicate():
                return
            if watch is not None and watch.poll() is not None:
                if predicate():
                    return
                stderr = watch.stderr.read().decode(errors="replace") if watch.stderr else ""
                self.fail(f"{message}: exited {watch.returncode} first\n{stderr}")
            time.sleep(0.02)
        self.fail(message)

    def wait_body_ready(self, process: subprocess.Popen, message: str) -> None:
        """Block on the fake body's ready file (written once it holds the
        release wait), not on elapsed time."""
        ready = Path(f"{self.release}.ready")
        self.wait_for(ready.exists, message, watch=process)

    def event_lines(self) -> list[str]:
        try:
            return self.events.read_text(encoding="utf-8").splitlines()
        except FileNotFoundError:
            return []

    def body_pids(self) -> list[int]:
        try:
            return [int(line) for line in self.pids.read_text(encoding="utf-8").split()]
        except FileNotFoundError:
            return []

    @staticmethod
    def body_alive(pid: int) -> bool:
        """True while pid is still a running fake gate body. A zombie runs
        nothing, and a recycled pid (another command, or another user's
        process) is not the body, so neither counts as a survivor."""
        try:
            os.kill(pid, 0)
        except ProcessLookupError:
            return False
        except PermissionError:
            return False
        probe = subprocess.run(
            ["ps", "-o", "stat=,command=", "-p", str(pid)],
            check=False,
            capture_output=True,
            text=True,
        )
        stat, _, command = probe.stdout.strip().partition(" ")
        if not stat or stat.startswith("Z"):
            return False
        return "gate.sh" in command

    def assert_no_body_survives(self) -> None:
        # The body is not this process's child, so waitpid is unavailable:
        # wait for the process itself to leave the table (or turn zombie).
        for pid in self.body_pids():
            self.wait_for(
                lambda: not self.body_alive(pid), f"gate body descendant still alive: {pid}"
            )

    def capacity_held(self) -> bool:
        probe = subprocess.run(
            [sys.executable, str(CAPACITY), "--held", str(self.repository)],
            check=False,
            capture_output=True,
        )
        self.assertIn(probe.returncode, (0, 1), probe.stderr)
        return probe.returncode == 0

    def start_capacity_holder(self) -> tuple[subprocess.Popen, Path]:
        started = self.directory / "holder-started"
        release = self.directory / "holder-release"
        holder = subprocess.Popen(
            [
                sys.executable,
                str(CAPACITY),
                "--",
                "sh",
                "-c",
                'touch "$1"; while [ ! -e "$2" ]; do sleep 0.02; done',
                "sh",
                str(started),
                str(release),
            ],
            cwd=self.repository,
            env=self.environment(),
        )
        self.addCleanup(self.cleanup_process, holder)
        self.addCleanup(release.touch)
        self.wait_for(started.exists, "external capacity holder did not start")
        return holder, release

    def test_evidence_wrapped_gate_starts_once_and_completes(self) -> None:
        process = self.start(self.evidence_wrapped(), self.environment())
        returncode = self.wait_exit(
            process, "evidence-wrapped make gate deadlocked on inherited capacity"
        )
        self.assertEqual(returncode, 0, process.stderr.read().decode(errors="replace"))
        self.assertEqual(self.event_lines(), ["start", "capacity held", "end"])
        self.assertEqual(len(self.body_pids()), 1)
        self.assert_no_body_survives()
        self.assertFalse(self.capacity_held(), "capacity leaked after the gate")

    def test_evidence_wrapped_gate_queues_behind_repository_capacity(self) -> None:
        _holder, holder_release = self.start_capacity_holder()
        process = self.start(self.evidence_wrapped(), self.environment())
        time.sleep(1)
        self.assertIsNone(process.poll(), "evidence-wrapped gate did not queue")
        self.assertEqual(self.event_lines(), [], "gate overlapped the capacity holder")
        holder_release.touch()
        self.assertEqual(self.wait_exit(process, "queued gate never ran"), 0)
        self.assertEqual(self.event_lines(), ["start", "capacity held", "end"])
        self.assert_no_body_survives()

    def test_direct_gate_takes_repository_capacity(self) -> None:
        _holder, holder_release = self.start_capacity_holder()
        process = self.start(["make", "gate"], self.environment(release=True))
        # The coordinator publishes its generation before it waits on
        # capacity, so a published generation means it is queued.
        generation = self.repository / ".agent-evidence/gate-latest/generation"
        self.wait_for(generation.exists, "direct gate coordinator never queued")
        self.assertIsNone(process.poll(), "direct gate did not queue for capacity")
        self.assertEqual(self.event_lines(), [], "direct gate overlapped the capacity holder")
        holder_release.touch()
        self.wait_body_ready(process, "direct gate never started")
        self.assertTrue(self.capacity_held(), "direct gate body ran without capacity")
        self.release.touch()
        self.assertEqual(self.wait_exit(process, "direct gate did not finish"), 0)
        self.assertEqual(self.event_lines(), ["start", "capacity held", "end"])
        self.assert_no_body_survives()
        self.assertFalse(self.capacity_held(), "capacity leaked after the gate")

    def test_running_evidence_wrapped_interruption_is_descendant_clean(self) -> None:
        for signum in (signal.SIGINT, signal.SIGTERM):
            with self.subTest(signal=signal.Signals(signum).name):
                for path in (self.events, self.pids, Path(f"{self.release}.ready")):
                    path.unlink(missing_ok=True)
                process = self.start(self.evidence_wrapped(), self.environment(release=True))
                self.wait_body_ready(process, "evidence-wrapped gate body never started")
                self.assertTrue(self.capacity_held())
                process.send_signal(signum)
                self.assertEqual(
                    self.wait_exit(process, "interrupted gate did not exit"), 128 + signum
                )
                self.assertNotIn("end", self.event_lines())
                self.assert_no_body_survives()
                self.wait_for(
                    lambda: not self.capacity_held(),
                    "interrupted gate left capacity owned",
                )

    def test_interruption_with_stalled_coordinator_is_descendant_clean(self) -> None:
        """CORE-3962: a coordinator descheduled across the interrupt cannot
        forward it, and the outer supervisors' grace windows then expire. The
        gate body must still be reached directly. Holding the coordinator
        stopped until the interrupted gate settles reproduces the worst case of
        that load without depending on how long the host stalls it."""
        for signum in (signal.SIGINT, signal.SIGTERM):
            with self.subTest(signal=signal.Signals(signum).name):
                for path in (self.events, self.pids, Path(f"{self.release}.ready")):
                    path.unlink(missing_ok=True)
                process = self.start(self.evidence_wrapped(), self.environment(release=True))
                self.wait_body_ready(process, "evidence-wrapped gate body never started")
                body = self.body_pids()[0]
                coordinator = self.parent_command(body)
                self.assertIsNotNone(coordinator, "gate body has no parent")
                coordinator_pid, command = coordinator
                self.assertIn("gate_latest.py", command, "gate body parent is not the coordinator")
                identity = PROCESS_SUPERVISOR_MODULE.process_identity(coordinator_pid)
                self.assertIsNotNone(identity, "coordinator identity unreadable")

                def coordinator_alive() -> bool:
                    return PROCESS_SUPERVISOR_MODULE.process_identity(coordinator_pid) == identity

                os.kill(coordinator_pid, signal.SIGSTOP)
                try:
                    process.send_signal(signum)
                    # Released only once the gate exits or kills the stopped
                    # coordinator itself: no elapsed-time window to tune.
                    self.wait_for(
                        lambda: process.poll() is not None or not coordinator_alive(),
                        "stalled coordinator was neither killed nor outlived",
                    )
                finally:
                    if coordinator_alive():
                        os.kill(coordinator_pid, signal.SIGCONT)
                self.assertEqual(
                    self.wait_exit(process, "interrupted gate did not exit"), 128 + signum
                )
                self.assertNotIn("end", self.event_lines())
                self.assert_no_body_survives()
                self.wait_for(
                    lambda: not self.capacity_held(),
                    "interrupted gate left capacity owned",
                )

    @staticmethod
    def parent_command(pid: int) -> tuple[int, str] | None:
        """The live parent of pid and its command, or None once pid is gone."""
        probe = subprocess.run(
            ["ps", "-o", "ppid=", "-p", str(pid)],
            check=False,
            capture_output=True,
            text=True,
        )
        if not probe.stdout.strip():
            return None
        parent = int(probe.stdout.strip())
        command = subprocess.run(
            ["ps", "-o", "command=", "-p", str(parent)],
            check=False,
            capture_output=True,
            text=True,
        ).stdout.strip()
        return (parent, command) if command else None

    def test_queued_evidence_wrapped_interruption_is_descendant_clean(self) -> None:
        holder, holder_release = self.start_capacity_holder()
        process = self.start(self.evidence_wrapped(), self.environment())
        time.sleep(1)
        self.assertIsNone(process.poll(), "evidence-wrapped gate did not queue")
        process.send_signal(signal.SIGTERM)
        self.assertEqual(self.wait_exit(process, "queued gate did not exit"), 143)
        self.assertEqual(self.event_lines(), [], "queued gate body started")
        self.assertTrue(self.capacity_held(), "holder lost capacity")
        holder_release.touch()
        self.assertEqual(self.wait_exit(holder, "capacity holder did not finish"), 0)
        self.assertFalse(self.capacity_held())

    def test_preflight_does_not_queue_behind_gate_capacity(self) -> None:
        """CORE-1321: a full gate holding capacity must not delay preflight."""
        holder, holder_release = self.start_capacity_holder()
        started = time.monotonic()
        process = self.start(["make", "gate-preflight"], self.environment())
        returncode = self.wait_exit(process, "preflight queued behind gate capacity")
        stderr = process.stderr.read().decode(errors="replace")
        self.assertEqual(returncode, 0, stderr)
        # A readiness bound, not a speed assertion: the gate it must not wait
        # behind runs for ~37 minutes and this holder never releases on its own.
        self.assertLess(time.monotonic() - started, 60, stderr)
        # The body ran while the external holder still owned capacity.
        self.assertEqual(self.event_lines(), ["start", "capacity held", "end"])
        self.assertNotIn("gate capacity", stderr)
        self.assertIsNone(holder.poll(), "capacity holder was disturbed")
        self.assertTrue(self.capacity_held(), "preflight took or released capacity")
        holder_release.touch()
        self.assertEqual(self.wait_exit(holder, "capacity holder did not finish"), 0)
        self.assert_no_body_survives()

    def test_preflight_announces_wait_for_another_worktrees_preflight(self) -> None:
        linked = self.directory / "linked"
        subprocess.run(
            ["git", "-C", str(self.repository), "worktree", "add", "-q", "-b",
             "fixture-linked", str(linked), "main"],
            check=True,
            capture_output=True,
        )
        first = self.start(["make", "gate-preflight"], self.environment(release=True))
        self.wait_body_ready(first, "first preflight never started")
        second_stderr = self.directory / "second-preflight.stderr"
        with second_stderr.open("wb") as stream:
            second = subprocess.Popen(
                ["make", "gate-preflight"],
                cwd=linked,
                env=self.environment(),
                stdout=subprocess.DEVNULL,
                stderr=stream,
            )
        self.addCleanup(self.cleanup_process, second)

        def notice() -> str:
            return second_stderr.read_text(encoding="utf-8", errors="replace")

        # The acceptance bound is 5 s after the coordinator starts; allow for
        # make, gate-entry and the fixture guard starting on a loaded host.
        self.wait_for(
            lambda: "waiting for the gate-preflight lock" in notice(),
            "queued preflight never announced its wait",
        )
        text = notice()
        self.assertIn(f"in {self.repository.resolve()}", text)
        self.assertRegex(text, r"held by pid \d+ gate run \d+")
        self.assertEqual(self.event_lines(), ["start", "capacity free"])
        self.release.touch()
        self.assertEqual(self.wait_exit(first, "first preflight did not finish"), 0)
        self.assertEqual(self.wait_exit(second, "queued preflight never ran"), 0)
        self.assertEqual(
            self.event_lines(),
            ["start", "capacity free", "end", "start", "capacity free", "end"],
        )
        self.assert_no_body_survives()


if __name__ == "__main__":
    unittest.main()
