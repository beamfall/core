#!/usr/bin/env python3
from __future__ import annotations

import ctypes
import errno
import importlib.util
import os
from pathlib import Path
import secrets
import select
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest import mock


ROOT = Path(__file__).resolve().parent.parent
SUPERVISOR = ROOT / "script/test-process-supervisor.py"
SPEC = importlib.util.spec_from_file_location("test_process_supervisor", SUPERVISOR)
assert SPEC and SPEC.loader
PROCESS_SUPERVISOR = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PROCESS_SUPERVISOR)

OWNER = r'''
import os, signal
ready_fd = int(os.environ.pop("TOKEN_TEST_READY_FD"))
os.write(ready_fd, b"R")
os.close(ready_fd)
while True:
    signal.pause()
'''


def token_in_guardian_argv(pid: int, token: str) -> bool:
    if sys.platform == "darwin":
        # KERN_PROCARGS2 backs process_has_token on Darwin and covers both argv
        # and environment; a raw token followed by NUL catches either channel.
        visible = PROCESS_SUPERVISOR.process_has_token(pid, token.encode("ascii"))
        if visible is None or visible is PROCESS_SUPERVISOR.PROCARGS_TRANSIENT:
            raise AssertionError("guardian argv/environment inspection was indeterminate")
        # A withheld environment still leaves argv readable in the image.
        return visible is True
    proc = Path("/proc")
    if proc.is_dir():
        return token.encode("ascii") + b"\0" in (proc / str(pid) / "cmdline").read_bytes()
    raise AssertionError("no direct guardian argv inspection is available")


def start_owner(token: str) -> subprocess.Popen[bytes]:
    read_fd, write_fd = os.pipe()
    env = os.environ.copy()
    env[PROCESS_SUPERVISOR.token_env_name(token)] = token
    env["TOKEN_TEST_READY_FD"] = str(write_fd)
    try:
        child = subprocess.Popen(
            [sys.executable, "-c", OWNER],
            cwd=ROOT,
            env=env,
            pass_fds=(write_fd,),
        )
    finally:
        os.close(write_fd)
    try:
        readable, _, _ = select.select([read_fd], [], [], 3.0)
        if not readable or os.read(read_fd, 1) != b"R":
            raise AssertionError("token-owned child did not become ready")
    except BaseException:
        child.kill()
        child.wait()
        raise
    finally:
        os.close(read_fd)
    return child


def start_scoped_guardian(
    token: str, owner_pid: int, *, owner_has_token: Optional[bool] = None
) -> tuple[object, int]:
    original_file = PROCESS_SUPERVISOR.__file__
    original_owner = os.environ.get("TOKEN_TEST_OWNER_PID")
    original_match = os.environ.get("TOKEN_TEST_OWNER_TOKEN_MATCH")
    try:
        # Exercise the production fork/exec + secret-FD launcher, but exec this
        # test's bounded inventory adapter so unrelated sandbox-denied host
        # processes cannot make the behavioral oracle indeterminate.
        PROCESS_SUPERVISOR.__file__ = __file__
        os.environ["TOKEN_TEST_OWNER_PID"] = str(owner_pid)
        if owner_has_token is not None:
            os.environ["TOKEN_TEST_OWNER_TOKEN_MATCH"] = (
                "1" if owner_has_token else "0"
            )
        else:
            os.environ.pop("TOKEN_TEST_OWNER_TOKEN_MATCH", None)
        return PROCESS_SUPERVISOR.start_guardian(token, frozenset())
    finally:
        PROCESS_SUPERVISOR.__file__ = original_file
        if original_owner is None:
            os.environ.pop("TOKEN_TEST_OWNER_PID", None)
        else:
            os.environ["TOKEN_TEST_OWNER_PID"] = original_owner
        if original_match is None:
            os.environ.pop("TOKEN_TEST_OWNER_TOKEN_MATCH", None)
        else:
            os.environ["TOKEN_TEST_OWNER_TOKEN_MATCH"] = original_match


def stop_process(process: subprocess.Popen[bytes]) -> None:
    if process.poll() is not None:
        process.wait()
        return
    process.terminate()
    try:
        process.wait(timeout=1.0)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait()


class ProcessSupervisorTokenTest(unittest.TestCase):
    @unittest.skipUnless(sys.platform in ("linux", "darwin"), "requires process identities")
    def test_signal_before_spawn_returns_reaches_the_published_child(self) -> None:
        # Hold the real Popen return until the child is ready, like a
        # coordinator publishing its generation while its parent is descheduled.
        driver = r"""
import os, runpy, signal, subprocess, sys, time
from pathlib import Path
_, supervisor, number, directory, child = sys.argv
root = Path(directory)
spawn = subprocess.Popen

def delayed_return(*args, **kwargs):
    process = spawn(*args, **kwargs)
    if "--supervised-child" in args[0]:
        deadline = time.monotonic() + 10
        while not (root / "ready").exists():
            if process.poll() is not None or time.monotonic() >= deadline:
                raise RuntimeError("fixture did not publish readiness")
            time.sleep(0.01)
        (root / "injected").touch()
        os.kill(os.getpid(), int(number))
    return process

subprocess.Popen = delayed_return
sys.argv = [supervisor, "SPAWN_TEST", sys.executable, "-c", child, directory]
runpy.run_path(supervisor, run_name="__main__")
"""
        child = r"""
import os, signal, sys, time
from pathlib import Path
root = Path(sys.argv[1])
def received(signum, frame):
    (root / "received").write_text(str(signum))
    raise SystemExit(128 + signum)
for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, received)
(root / "ready").touch()
time.sleep(15)
raise SystemExit(99)
"""
        for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
            with self.subTest(sig=sig), tempfile.TemporaryDirectory() as tmp:
                result = subprocess.run(
                    [sys.executable, "-c", driver, str(SUPERVISOR), str(int(sig)), tmp, child],
                    capture_output=True, text=True, timeout=30,
                )
                self.assertTrue((Path(tmp) / "injected").exists(), result.stderr)
                self.assertEqual(result.returncode, 128 + sig, result.stderr)
                self.assertEqual((Path(tmp) / "received").read_text(), str(int(sig)))

    def test_supervisor_rejects_nonfinite_timeouts(self) -> None:
        for value in ("nan", "inf", "-inf"):
            with self.subTest(value=value):
                env = os.environ.copy()
                env[PROCESS_SUPERVISOR.TIMEOUT_SECONDS_ENV] = value
                result = subprocess.run(
                    [sys.executable, str(SUPERVISOR), "TIMEOUT_TEST", sys.executable, "-c", "pass"],
                    cwd=ROOT,
                    env=env,
                    capture_output=True,
                    text=True,
                    timeout=5,
                    check=False,
                )
                self.assertEqual(result.returncode, 2, result.stderr)

    @unittest.skipUnless(
        sys.platform in ("linux", "darwin"), "requires process generation identities"
    )
    def test_owner_contains_child_when_signalled_during_identity_publication(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            identity_file = Path(directory) / "identity"
            env = os.environ.copy()
            env["BEAMFALL_PROCESS_SUPERVISOR_OWNER_IDENTITY_DELAY_SECONDS"] = "1"
            sentinel = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"])
            owner = subprocess.Popen(
                [
                    sys.executable,
                    str(SUPERVISOR),
                    "--owned-supervisor",
                    str(identity_file),
                    "0.2",
                    "OWNER_WINDOW_TEST",
                    sys.executable,
                    "-c",
                    "import signal; signal.pause()",
                ],
                stdin=subprocess.PIPE,
                env=env,
            )
            try:
                # Observe the child rather than sleeping: this places the
                # signal inside the deliberate publication delay, after the
                # owner has installed handlers and spawned its owned child.
                deadline = time.monotonic() + 3
                while time.monotonic() < deadline:
                    if any(
                        PROCESS_SUPERVISOR.process_parent_id(pid) == owner.pid
                        for pid in PROCESS_SUPERVISOR.all_process_ids()
                    ):
                        break
                    time.sleep(0.01)
                else:
                    self.fail("owner did not spawn its child during identity delay")
                owner.send_signal(signal.SIGTERM)
                self.assertIn(owner.wait(timeout=5), (137, 143))
                identity = identity_file.read_text(encoding="ascii").strip()
                child_pid = int(identity.split(":", 1)[0])
                self.assertTrue(PROCESS_SUPERVISOR.pid_retired(child_pid))
                self.assertIsNone(sentinel.poll())
            finally:
                if owner.poll() is None:
                    owner.kill()
                    owner.wait()
                if sentinel.poll() is None:
                    sentinel.kill()
                sentinel.wait()

    @unittest.skipUnless(
        sys.platform in ("linux", "darwin"), "requires process generation identities"
    )
    def test_owner_fifo_eof_contains_child_after_parent_death(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            identity_file = Path(directory) / "identity"
            sentinel = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(30)"])
            owner = subprocess.Popen(
                [
                    sys.executable,
                    str(SUPERVISOR),
                    "--owned-supervisor",
                    str(identity_file),
                    "0.2",
                    "OWNER_EOF_TEST",
                    sys.executable,
                    "-c",
                    "import signal, sys; sys.stdin.read(); signal.pause()",
                ],
                stdin=subprocess.PIPE,
            )
            try:
                deadline = time.monotonic() + 3
                while not identity_file.exists() and time.monotonic() < deadline:
                    time.sleep(0.01)
                self.assertTrue(identity_file.exists())
                assert owner.stdin is not None
                owner.stdin.close()
                self.assertIn(owner.wait(timeout=5), (137, 143))
                child_pid = int(
                    identity_file.read_text(encoding="ascii").split(":", 1)[0]
                )
                self.assertTrue(PROCESS_SUPERVISOR.pid_retired(child_pid))
                self.assertIsNone(sentinel.poll())
            finally:
                if owner.poll() is None:
                    owner.kill()
                    owner.wait()
                if sentinel.poll() is None:
                    sentinel.kill()
                sentinel.wait()

    def guardian_reaps_owner(self, guardian_token: str, owner_token: str, *, check_secrecy: bool) -> bool:
        owner = start_owner(owner_token)
        guardian = None
        control_fd = None
        try:
            owner_entry = f"{PROCESS_SUPERVISOR.token_env_name(owner_token)}={owner_token}".encode("ascii")
            self.assertIs(
                PROCESS_SUPERVISOR.process_has_token(owner.pid, owner_entry),
                True,
                "ready child did not expose its exact ownership token",
            )
            guardian, control_fd = start_scoped_guardian(
                guardian_token,
                owner.pid,
                owner_has_token=guardian_token == owner_token,
            )
            if check_secrecy:
                token_entry = f"{PROCESS_SUPERVISOR.token_env_name(guardian_token)}={guardian_token}".encode("ascii")
                self.assertFalse(token_in_guardian_argv(guardian.pid, guardian_token))
                self.assertIs(
                    PROCESS_SUPERVISOR.process_has_token(guardian.pid, token_entry),
                    False,
                    "guardian inherited the ownership token in its environment",
                )
            os.close(control_fd)
            control_fd = None
            # Join the guardian before judging whether it reaped the owner.
            # On loaded hosts its fork/exec can consume most of the former
            # one-second owner deadline before cleanup has even started.
            self.assertEqual(guardian.wait(timeout=6.0), 0)
            try:
                owner.wait(timeout=1.0)
                reaped = True
            except subprocess.TimeoutExpired:
                reaped = False
            return reaped
        finally:
            if control_fd is not None:
                os.close(control_fd)
            if guardian is not None and guardian.returncode is None:
                guardian.kill()
                guardian.wait()
            stop_process(owner)

    def test_guardian_receives_exact_token_by_fd_not_argv_or_environment(self) -> None:
        token = secrets.token_hex(24)
        self.assertTrue(self.guardian_reaps_owner(token, token, check_secrecy=True))
        substituted = secrets.token_hex(24)
        self.assertNotEqual(substituted, token)
        self.assertFalse(self.guardian_reaps_owner(substituted, token, check_secrecy=False))

    def test_guardian_rejects_disarm_with_owned_process(self) -> None:
        token = secrets.token_hex(24)
        owner = start_owner(token)
        guardian = None
        control_fd = None
        try:
            guardian, control_fd = start_scoped_guardian(
                token, owner.pid, owner_has_token=True
            )
            os.write(control_fd, f"{owner.pid}\nD\n".encode("ascii"))
            os.close(control_fd)
            control_fd = None
            owner.wait(timeout=3.0)
            self.assertEqual(guardian.wait(timeout=6.0), 1)
        finally:
            if control_fd is not None:
                os.close(control_fd)
            if guardian is not None and guardian.returncode is None:
                guardian.kill()
                guardian.wait()
            stop_process(owner)

    def test_orphaned_guardian_self_terminates_when_inventory_stays_indeterminate(self) -> None:
        with mock.patch.dict(os.environ, {"TOKEN_TEST_FORCE_INDETERMINATE": "1"}):
            guardian, control_fd = start_scoped_guardian(secrets.token_hex(24), os.getpid())
        # An EOF without disarm is how the guardian observes an orphan. Keep
        # it as our child so the test can observe its exit and reap it even on
        # hosts whose PID 1 leaves exited descendants as zombies.
        os.close(control_fd)
        try:
            self.assertEqual(guardian.wait(timeout=6.0), 1)
        finally:
            if guardian.returncode is None:
                guardian.kill()
                guardian.wait()

    @unittest.skipUnless(sys.platform == "linux", "requires Linux zombie process groups")
    def test_zombie_only_group_and_session_are_retired(self) -> None:
        token = secrets.token_hex(24)
        with subprocess.Popen(
            [sys.executable, "-c", "import sys; sys.stdin.read()"],
            stdin=subprocess.PIPE,
            start_new_session=True,
        ) as worker:
            assert worker.stdin is not None
            with mock.patch.object(
                PROCESS_SUPERVISOR, "all_process_ids", return_value=[worker.pid]
            ):
                worker_identity = PROCESS_SUPERVISOR.process_identity(worker.pid)
                self.assertIsNotNone(worker_identity)
                self.assertTrue(PROCESS_SUPERVISOR.group_alive(worker.pid))
                self.assertEqual(
                    PROCESS_SUPERVISOR.owned_process_ids(worker.pid, token),
                    ([worker_identity], False),
                )
                worker.stdin.close()
                os.waitid(os.P_PID, worker.pid, os.WEXITED | os.WNOWAIT)
                # The kernel probe still succeeds until the parent reaps the worker.
                os.killpg(worker.pid, 0)
                self.assertFalse(PROCESS_SUPERVISOR.group_alive(worker.pid))
                self.assertEqual(
                    PROCESS_SUPERVISOR.owned_process_ids(worker.pid, token),
                    ([], False),
                )
                with mock.patch.object(Path, "read_bytes", side_effect=PermissionError):
                    self.assertTrue(PROCESS_SUPERVISOR.group_alive(worker.pid))
                    self.assertEqual(
                        PROCESS_SUPERVISOR.owned_process_ids(worker.pid, token),
                        ([worker_identity], False),
                    )
                with mock.patch.object(os, "getpgid", side_effect=PermissionError):
                    self.assertTrue(PROCESS_SUPERVISOR.group_alive(worker.pid))
                with mock.patch.object(
                    PROCESS_SUPERVISOR, "linux_proc_shows_all_pids", return_value=False
                ):
                    self.assertTrue(PROCESS_SUPERVISOR.group_alive(worker.pid))

    @unittest.skipUnless(sys.platform == "linux", "requires Linux zombie process groups")
    def test_shell_retirement_probes_reject_live_workers_and_accept_zombies(self) -> None:
        with subprocess.Popen(
            [sys.executable, "-c", "import sys; sys.stdin.read()"],
            stdin=subprocess.PIPE,
            start_new_session=True,
        ) as worker:
            assert worker.stdin is not None
            for mode in ("--pid-retired", "--group-retired"):
                command = [sys.executable, str(SUPERVISOR), mode, str(worker.pid)]
                self.assertEqual(subprocess.run(command, check=False, timeout=3).returncode, 1)
            worker.stdin.close()
            os.waitid(os.P_PID, worker.pid, os.WEXITED | os.WNOWAIT)
            os.killpg(worker.pid, 0)
            for mode in ("--pid-retired", "--group-retired"):
                command = [sys.executable, str(SUPERVISOR), mode, str(worker.pid)]
                self.assertEqual(subprocess.run(command, check=False, timeout=3).returncode, 0)

    @unittest.skipUnless(sys.platform == "linux", "requires Linux zombie process groups")
    def test_group_with_zombie_leader_and_live_worker_is_alive(self) -> None:
        stdin_waiter = [sys.executable, "-c", "import sys; sys.stdin.read()"]
        with subprocess.Popen(stdin_waiter, stdin=subprocess.PIPE, process_group=0) as leader:
            with subprocess.Popen(
                stdin_waiter, stdin=subprocess.PIPE, process_group=leader.pid
            ) as worker:
                assert leader.stdin is not None
                leader.stdin.close()
                os.waitid(os.P_PID, leader.pid, os.WEXITED | os.WNOWAIT)
                with mock.patch.object(
                    PROCESS_SUPERVISOR, "all_process_ids", return_value=[leader.pid, worker.pid]
                ):
                    self.assertTrue(PROCESS_SUPERVISOR.group_alive(leader.pid))

    @unittest.skipUnless(sys.platform == "linux", "requires Linux process inventory")
    def test_group_retirement_rejects_child_injected_between_snapshots(self) -> None:
        leader = 41001
        child = 41002
        identities = {leader: (leader, 11), child: (child, 12)}
        inventories = [[leader], [leader, child]]
        with (
            mock.patch.object(os, "killpg"),
            mock.patch.object(os, "getpgid", return_value=leader),
            mock.patch.object(
                PROCESS_SUPERVISOR, "all_process_ids", side_effect=inventories
            ),
            mock.patch.object(
                PROCESS_SUPERVISOR,
                "process_identity",
                side_effect=lambda pid: identities[pid],
            ),
            mock.patch.object(
                PROCESS_SUPERVISOR,
                "linux_process_is_zombie",
                side_effect=lambda pid: pid == leader,
            ),
            mock.patch.object(
                PROCESS_SUPERVISOR, "linux_proc_shows_all_pids", return_value=True
            ),
        ):
            self.assertTrue(PROCESS_SUPERVISOR.group_alive(leader))

    @unittest.skipUnless(sys.platform == "linux", "requires Linux process state")
    def test_zombie_thread_leader_is_not_proof_other_threads_exited(self) -> None:
        fields = [b"Z"] + [b"0"] * 16 + [b"2"]  # state and two threads
        with mock.patch.object(Path, "read_bytes", return_value=b"77 (worker) " + b" ".join(fields)):
            self.assertFalse(PROCESS_SUPERVISOR.linux_process_is_zombie(77))

    @unittest.skipUnless(sys.platform == "linux", "requires Linux process inventory")
    def test_filtered_linux_proc_inventory_cannot_prove_group_retirement(self) -> None:
        mountinfo = b"1 0 0:1 / /proc rw - proc proc rw,hidepid=2\n"
        with mock.patch.object(Path, "read_bytes", return_value=mountinfo):
            self.assertFalse(PROCESS_SUPERVISOR.linux_proc_shows_all_pids())

    @unittest.skipUnless(sys.platform == "linux", "requires Linux zombie process groups")
    def test_orphaned_guardian_deadline_with_zombie_group_and_unknown_inventory(self) -> None:
        with subprocess.Popen(
            [sys.executable, "-c", "pass"], start_new_session=True
        ) as worker:
            os.waitid(os.P_PID, worker.pid, os.WEXITED | os.WNOWAIT)
            os.killpg(worker.pid, 0)
            with mock.patch.dict(os.environ, {"TOKEN_TEST_FORCE_INDETERMINATE": "1"}):
                guardian, control_fd = start_scoped_guardian(secrets.token_hex(24), worker.pid)
            try:
                try:
                    os.write(control_fd, f"{worker.pid}\n".encode("ascii"))
                finally:
                    os.close(control_fd)
                self.assertEqual(guardian.wait(timeout=6.0), 1)
                # The guardian stops after its failed inventory deadline even if
                # its process group still contains a zombie it cannot reap.
                os.killpg(worker.pid, 0)
            finally:
                if guardian.returncode is None:
                    guardian.kill()
                    guardian.wait()

    def test_abandoned_guardian_keeps_reaping_visible_owned_process(self) -> None:
        control_read_fd, control_write_fd = os.pipe()
        os.close(control_write_fd)
        token_read_fd, token_write_fd = os.pipe()
        os.write(token_write_fd, secrets.token_hex(24).encode("ascii"))
        os.close(token_write_fd)
        owned = [True]
        result = []
        with mock.patch.object(PROCESS_SUPERVISOR, "reap_owned"), mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_alive",
            side_effect=lambda *_args, **_kwargs: owned[0],
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_process_ids",
            side_effect=lambda *_args, **_kwargs: (
                ([(12345, 1)], False) if owned[0] else ([], False)
            ),
        ), mock.patch.object(PROCESS_SUPERVISOR, "group_alive", return_value=False):
            guardian = threading.Thread(
                target=lambda: result.append(
                    PROCESS_SUPERVISOR.guardian_main(
                        control_read_fd, token_read_fd, frozenset()
                    )
                ),
                daemon=True,
            )
            guardian.start()
            time.sleep(PROCESS_SUPERVISOR.ORPHAN_INDETERMINATE_GRACE_SECONDS + 0.2)
            self.assertTrue(
                guardian.is_alive(),
                "guardian retired while a concrete owned process remained visible",
            )
            owned[0] = False
            guardian.join(timeout=1.0)
        self.assertFalse(guardian.is_alive())
        self.assertEqual(result, [0])

    def test_disarm_accepts_empty_confirmation_inventory(self) -> None:
        control_read_fd, control_write_fd = os.pipe()
        os.write(control_write_fd, b"D\n")
        os.close(control_write_fd)
        token_read_fd, token_write_fd = os.pipe()
        os.write(token_write_fd, secrets.token_hex(24).encode("ascii"))
        os.close(token_write_fd)
        with mock.patch.object(
            PROCESS_SUPERVISOR, "wait_owned_quiescent", return_value=False
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "owned_process_inventory", return_value=[]
        ), mock.patch.object(PROCESS_SUPERVISOR, "reap_owned") as reap_owned:
            self.assertEqual(
                PROCESS_SUPERVISOR.guardian_main(
                    control_read_fd, token_read_fd, frozenset()
                ),
                0,
            )
        reap_owned.assert_not_called()

    def test_parent_retries_only_uncertain_inventories_before_reaping(self) -> None:
        supervisor = PROCESS_SUPERVISOR
        for outcome, expected in (
            ("clears", True), ("persistent", False), ("owned", False), ("group", False)
        ):
            clock = [0.0]
            def inspect(*_args):
                if clock[0] < 0.5 or outcome == "persistent":
                    return [], True
                if outcome == "owned":
                    return [(200, 1)], False
                return [], False

            with self.subTest(outcome=outcome), mock.patch.object(
                supervisor, "owned_process_ids", side_effect=inspect
            ), mock.patch.object(
                supervisor, "group_alive", side_effect=lambda _: outcome == "group" and clock[0] >= 0.5
            ), mock.patch.object(
                supervisor.time, "monotonic", side_effect=lambda: clock[0]
            ), mock.patch.object(
                supervisor.time, "sleep", side_effect=lambda delay: clock.__setitem__(0, clock[0] + delay)
            ):
                self.assertEqual(
                    supervisor.wait_owned_quiescent(77, "a" * 48, inspection_grace=1.5),
                    expected,
                )
                if expected:
                    self.assertGreaterEqual(clock[0], 0.65)
                elif outcome == "persistent":
                    self.assertLess(clock[0], 2.0)
                else:
                    self.assertLess(clock[0], 0.55)

    def test_quiescence_requires_stable_absence(self) -> None:
        ownership = iter([False, True, False, False, False, False])
        clock = [100.0]

        def advance(seconds: float) -> None:
            clock[0] += seconds

        with mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_alive",
            side_effect=lambda *_args, **_kwargs: next(ownership, False),
        ) as owned_alive, mock.patch.object(
            PROCESS_SUPERVISOR.time, "monotonic", side_effect=lambda: clock[0]
        ), mock.patch.object(PROCESS_SUPERVISOR.time, "sleep", side_effect=advance):
            self.assertTrue(
                PROCESS_SUPERVISOR.wait_owned_quiescent(
                    12345, secrets.token_hex(24), grace_seconds=0.05
                )
            )
        self.assertGreaterEqual(
            owned_alive.call_count,
            4,
            "quiescence accepted the first empty ownership snapshot",
        )

    def test_reap_takes_one_inventory_sweep_per_round(self) -> None:
        # Two live rounds, then retirement. Each round's sweep must both prove
        # liveness and name the signal targets; a rescan per signal multiplied
        # loaded cleanup time past the SIGKILL-holder wrapper budget.
        identity = (4242, 7)
        inventory = iter([([identity], False), ([identity], False), ([], False)])
        with mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_process_ids",
            side_effect=lambda *_args, **_kwargs: next(inventory, ([], False)),
        ) as owned_process_ids, mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=identity
        ), mock.patch.object(PROCESS_SUPERVISOR.os, "kill") as kill:
            self.assertTrue(
                PROCESS_SUPERVISOR.reap_owned(
                    None, secrets.token_hex(24), grace_seconds=5.0
                )
            )
        self.assertEqual(owned_process_ids.call_count, 3)
        self.assertEqual(
            kill.call_args_list,
            [mock.call(4242, signal.SIGTERM), mock.call(4242, signal.SIGCONT)] * 2,
        )

    def test_reap_escalation_takes_one_inventory_sweep_per_kill_round(self) -> None:
        # A fake clock ticks one second per sleep, so a two-second grace gives
        # exactly two TERM rounds before escalation. Escalation takes one fresh
        # sweep; every SIGKILL round then takes exactly one more.
        clock = [0.0]
        fake_time = mock.Mock()
        fake_time.monotonic.side_effect = lambda: clock[0]
        fake_time.sleep.side_effect = lambda _seconds: clock.__setitem__(
            0, clock[0] + 1.0
        )
        identity = (4242, 7)
        live = ([identity], False)
        inventory = iter([live, live, live, live, live, ([], False)])
        with mock.patch.object(PROCESS_SUPERVISOR, "time", fake_time), mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_process_ids",
            side_effect=lambda *_args, **_kwargs: next(inventory, ([], False)),
        ) as owned_process_ids, mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=identity
        ), mock.patch.object(PROCESS_SUPERVISOR.os, "kill") as kill:
            self.assertTrue(
                PROCESS_SUPERVISOR.reap_owned(
                    None, secrets.token_hex(24), grace_seconds=2.0
                )
            )
        # Initial sweep, two TERM rounds, the escalation sweep, one live
        # SIGKILL round and the retiring sweep.
        self.assertEqual(owned_process_ids.call_count, 6)
        self.assertEqual(
            kill.call_args_list,
            [mock.call(4242, signal.SIGTERM), mock.call(4242, signal.SIGCONT)] * 3
            + [mock.call(4242, signal.SIGKILL)] * 2,
        )

    def test_reap_does_not_signal_unidentified_live_group(self) -> None:
        inventory = iter([([], False), ([], False)])
        with mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_process_ids",
            side_effect=lambda *_args, **_kwargs: next(inventory, ([], False)),
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "group_alive", side_effect=[True, False]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "signal_group"
        ) as signal_group, mock.patch.object(PROCESS_SUPERVISOR.os, "kill") as kill:
            self.assertTrue(
                PROCESS_SUPERVISOR.reap_owned(
                    77, secrets.token_hex(24), grace_seconds=5.0
                )
            )
        signal_group.assert_not_called()
        kill.assert_not_called()

    def test_reap_treats_indeterminate_inventory_as_live(self) -> None:
        # An unreadable owned process is not proof of retirement, but a bare
        # numeric group ID is not safe to signal after possible PID reuse.
        inventory = iter([([], True), ([], False)])
        with mock.patch.object(
            PROCESS_SUPERVISOR,
            "owned_process_ids",
            side_effect=lambda *_args, **_kwargs: next(inventory, ([], False)),
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "group_alive", return_value=False
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "signal_group"
        ) as signal_group, mock.patch.object(PROCESS_SUPERVISOR.os, "kill") as kill:
            self.assertTrue(
                PROCESS_SUPERVISOR.reap_owned(
                    77, secrets.token_hex(24), grace_seconds=5.0
                )
            )
        signal_group.assert_not_called()
        kill.assert_not_called()

    def test_parent_allows_last_darwin_disarm_retry(self) -> None:
        guardian = mock.Mock(returncode=0)
        read_fd, write_fd = os.pipe()
        try:
            with mock.patch.object(sys, "platform", "darwin"):
                self.assertTrue(PROCESS_SUPERVISOR.stop_guardian(
                    guardian, write_fd, 77, "a" * 48, frozenset()
                ))
            self.assertGreaterEqual(
                guardian.wait.call_args.kwargs["timeout"],
                1.0 + sum(PROCESS_SUPERVISOR.DISARM_RETRY_DELAYS),
            )
        finally:
            os.close(read_fd)

    def test_slow_green_guardian_remains_a_successful_disarm(self) -> None:
        read_fd, write_fd = os.pipe()
        guardian = mock.Mock()
        guardian.returncode = 0
        guardian.wait.side_effect = [
            subprocess.TimeoutExpired("guardian", 1.0),
            0,
        ]
        try:
            with mock.patch.object(
                PROCESS_SUPERVISOR, "reap_owned"
            ) as reap_owned, mock.patch.object(
                PROCESS_SUPERVISOR, "owned_alive", return_value=False
            ):
                self.assertTrue(
                    PROCESS_SUPERVISOR.stop_guardian(
                        guardian, write_fd, 77, "a" * 48, frozenset()
                    )
                )
            reap_owned.assert_called_once()
            guardian.terminate.assert_not_called()
            guardian.kill.assert_not_called()
        finally:
            os.close(read_fd)

    def test_unreadable_same_uid_reparent_stays_indeterminate(self) -> None:
        protected = frozenset({(150, 1)})
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", side_effect=lambda pid: {200: 150}[pid]
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "process_identity",
            side_effect=lambda pid: {200: (200, 2), 150: (150, 1)}[pid],
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "a" * 48, protected),
                ([], True),
            )

    @unittest.skipUnless(sys.platform == "linux", "requires Linux process identities")
    def test_subreaper_snapshot_does_not_read_peer_environments(self) -> None:
        identities = {200: (200, 2), 201: (201, 3)}
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200, 201]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", side_effect=identities.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=(100, 1)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token"
        ) as process_has_token:
            self.assertEqual(
                PROCESS_SUPERVISOR.preexisting_indeterminate_identities("a" * 48),
                frozenset(identities.values()),
            )
        process_has_token.assert_not_called()

    @unittest.skipUnless(sys.platform == "linux", "requires Linux prctl")
    def test_failed_subreaper_setup_clears_stale_identity(self) -> None:
        fake_libc = mock.Mock()
        fake_libc.prctl.return_value = -1
        with mock.patch.dict(
            os.environ,
            {PROCESS_SUPERVISOR.SUBREAPER_IDENTITY_ENV: "123:456"},
            clear=False,
        ), mock.patch.object(
            PROCESS_SUPERVISOR.ctypes, "CDLL", return_value=fake_libc
        ):
            self.assertFalse(PROCESS_SUPERVISOR.enable_linux_child_subreaper())
            self.assertNotIn(
                PROCESS_SUPERVISOR.SUBREAPER_IDENTITY_ENV, os.environ
            )

    def test_supervised_child_never_inherits_subreaper_identity(self) -> None:
        internal = PROCESS_SUPERVISOR.SUBREAPER_IDENTITY_ENV
        with mock.patch.dict(os.environ, {internal: "123:456"}, clear=False):
            child_env = PROCESS_SUPERVISOR.supervised_environment(
                "SUPERVISED_TEST", "a" * 48
            )
        self.assertNotIn(internal, child_env)
        self.assertEqual(child_env["SUPERVISED_TEST"], "1")
        self.assertEqual(
            child_env[PROCESS_SUPERVISOR.token_env_name("a" * 48)], "a" * 48
        )

    @unittest.skipUnless(sys.platform == "linux", "requires Linux process state")
    def test_zombie_recorded_subreaper_is_not_active(self) -> None:
        internal = PROCESS_SUPERVISOR.SUBREAPER_IDENTITY_ENV
        with mock.patch.dict(os.environ, {internal: "123:456"}, clear=False), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=(123, 456)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "linux_process_is_zombie", return_value=True
        ):
            self.assertIsNone(PROCESS_SUPERVISOR.active_subreaper_identity())

    def test_token_match_precedes_ancestry_without_containment(self) -> None:
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", return_value=1
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=(200, 2)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=None
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "d" * 48),
                ([(200, 2)], False),
            )

    def test_darwin_busy_procargs_is_distinct_from_denied_access(self) -> None:
        library = mock.Mock()
        library.sysctl.return_value = -1
        with mock.patch.object(sys, "platform", "darwin"), mock.patch.object(
            PROCESS_SUPERVISOR, "darwin_libc", return_value=library
        ):
            for error, expected in (
                (errno.EIO, PROCESS_SUPERVISOR.PROCARGS_TRANSIENT),
                (errno.EACCES, None),
                (errno.EPERM, None),
            ):
                with self.subTest(error=error), mock.patch.object(ctypes, "get_errno", return_value=error):
                    self.assertIs(PROCESS_SUPERVISOR.process_has_token(100, b"probe"), expected)

    def test_busy_procargs_requires_a_resolved_read_of_the_same_process(self) -> None:
        busy = PROCESS_SUPERVISOR.PROCARGS_TRANSIENT
        for outcome, generation, expected in (
            (True, 1, ([(200, 1)], False)),
            (False, 1, ([], False)),
            (True, 2, ([], True)),
            (False, 2, ([], True)),
            (None, 1, ([], True)),
            (busy, 1, ([], True)),
        ):
            with self.subTest(outcome=outcome, generation=generation), mock.patch.object(
                PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
            ), mock.patch.object(
                PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
            ), mock.patch.object(
                PROCESS_SUPERVISOR, "process_identity", side_effect=[(200, 1), (200, generation)]
            ), mock.patch.object(
                PROCESS_SUPERVISOR, "process_has_token", side_effect=[busy] + [outcome] * 5
            ) as read, mock.patch.object(PROCESS_SUPERVISOR.time, "sleep"):
                self.assertEqual(PROCESS_SUPERVISOR.owned_process_ids(None, "a" * 48), expected)
                self.assertEqual(read.call_count, 6 if outcome is busy else 2)

    def test_busy_exit_needs_retirement_and_a_fresh_inventory(self) -> None:
        supervisor = PROCESS_SUPERVISOR
        busy = supervisor.PROCARGS_TRANSIENT
        hidden = supervisor.ENVIRONMENT_HIDDEN
        protected = frozenset({(100, 1)})
        for outcome, retired, anchor, next_pids, expected in (
            (False, True, (100, 1), [], ([], False)),
            (False, True, (100, 1), [300], ([(300, 2)], False)),
            (False, False, (100, 1), [], ([], True)),
            (hidden, True, (100, 1), [300], ([(300, 2)], False)),
            (hidden, False, (100, 1), [], ([], True)),
            # A detached parent could have left a hidden orphan. An absent
            # or reused session witness must not permit a green rescan.
            (False, True, None, [300], ([], True)),
            (hidden, True, (100, 2), [300], ([], True)),
        ):
            with self.subTest(outcome=outcome, retired=retired, anchor=anchor), mock.patch.object(
                supervisor, "all_process_ids", side_effect=[[200, 100], next_pids]
            ) as scans, mock.patch.object(
                supervisor, "process_matches_effective_uid", return_value=True
            ), mock.patch.object(
                supervisor, "process_identity", side_effect=lambda pid: next(identities[pid])
            ), mock.patch.object(
                supervisor, "process_has_token", side_effect=lambda pid, *_: next(reads[pid])
            ), mock.patch.object(
                supervisor, "active_subreaper_identity", return_value=None
            ), mock.patch.object(
                supervisor, "descends_from_protected_process", return_value=None
            ), mock.patch.object(
                supervisor.os, "getsid", return_value=50
            ), mock.patch.object(
                supervisor, "pid_retired", return_value=retired
            ), mock.patch.object(supervisor.time, "sleep"):
                identities = {
                    100: iter([(100, 1), anchor]),
                    200: iter([(200, 1)] * 2 + [None] * 5),
                    300: iter([(300, 2)]),
                }
                reads = {200: iter([busy] + [outcome] * 5), 300: iter([True])}
                self.assertEqual(supervisor.owned_process_ids(77, "a" * 48, protected), expected)
                self.assertEqual(scans.call_count, 2 if retired and anchor == (100, 1) else 1)

    def test_confirmation_rechecks_busy_process_after_regular_backoff(self) -> None:
        supervisor = PROCESS_SUPERVISOR
        busy = supervisor.PROCARGS_TRANSIENT
        for outcome, expected in (
            (False, []),
            (True, ["owned"]),
            (busy, ["? ? ? ? <process inventory indeterminate>"]),
        ):
            with self.subTest(outcome=outcome), mock.patch.object(
                supervisor, "all_process_ids", return_value=[200]
            ), mock.patch.object(
                supervisor, "process_matches_effective_uid", return_value=True
            ), mock.patch.object(
                supervisor, "process_identity", return_value=(200, 1)
            ), mock.patch.object(
                supervisor, "process_has_token", side_effect=[busy] * 9 + [outcome]
            ) as reads, mock.patch.object(
                supervisor, "process_inventory_row", return_value="owned"
            ), mock.patch.object(supervisor.time, "sleep"):
                rows = supervisor.owned_process_inventory(None, "a" * 48, confirmation=True)
                self.assertEqual(rows, expected)
                self.assertEqual(reads.call_count, 10)

    def test_procargs_image_without_environment_is_hidden(self) -> None:
        def image(argv: list[bytes], env: list[bytes]) -> bytes:
            return (
                len(argv).to_bytes(4, sys.byteorder)
                + b"/bin/sleep\0\0\0"
                + b"".join(arg + b"\0" for arg in argv)
                + b"".join(entry + b"\0" for entry in env)
                + b"\0" * 8
            )

        hidden = PROCESS_SUPERVISOR.darwin_procargs_environment_hidden
        self.assertTrue(hidden(image([b"sleep", b"5"], [])))
        self.assertFalse(hidden(image([b"sleep", b"5"], [b"HOME=/x"])))
        self.assertTrue(hidden(b"\1\0"))

    def test_environment_hidden_descendant_of_owned_process_is_owned(self) -> None:
        # CORE-3962: Darwin withholds /bin/bash's and /bin/sleep's environment.
        # Owned coordinator 200 -> hidden body 300 (own session) -> hidden 400.
        # Hidden 500 under unowned 600 and hidden 700 under launchd stay peers.
        parents = {200: 100, 300: 200, 400: 300, 500: 600, 600: 1, 700: 1}
        tokens = {
            200: True,
            300: PROCESS_SUPERVISOR.ENVIRONMENT_HIDDEN,
            400: PROCESS_SUPERVISOR.ENVIRONMENT_HIDDEN,
            500: PROCESS_SUPERVISOR.ENVIRONMENT_HIDDEN,
            600: False,
            700: PROCESS_SUPERVISOR.ENVIRONMENT_HIDDEN,
        }
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=list(tokens)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "process_has_token",
            side_effect=lambda pid, *_: tokens[pid],
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", side_effect=parents.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", side_effect=lambda pid: (pid, 1)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=None
        ), mock.patch("os.getsid", return_value=999):
            found, indeterminate = PROCESS_SUPERVISOR.owned_process_ids(100, "e" * 48)
        self.assertEqual(sorted(found), [(200, 1), (300, 1), (400, 1)])
        self.assertFalse(indeterminate)

    def test_environment_hidden_child_of_reused_owned_pid_is_not_owned(self) -> None:
        identities = iter([(200, 1), (300, 1), (200, 2)])
        tokens = {200: True, 300: PROCESS_SUPERVISOR.ENVIRONMENT_HIDDEN}
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200, 300]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "process_has_token",
            side_effect=lambda pid, *_: tokens[pid],
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", return_value=200
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "process_identity",
            side_effect=lambda _pid: next(identities),
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=None
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "f" * 48),
                ([(200, 1)], False),
            )

    def test_detached_platform_binary_under_owned_process_is_owned(self) -> None:
        # The real shape on the host: a token-carrying process starts
        # /bin/sleep in a new session. Darwin hides the sleep's environment; Linux shows
        # it. Either way the sweep must name the sleep as owned.
        token = secrets.token_hex(24)
        sleeper = None
        try:
            env = os.environ.copy()
            env[PROCESS_SUPERVISOR.token_env_name(token)] = token
            sleeper = subprocess.Popen(
                [sys.executable, "-c",
                 "import os, subprocess, sys; "
                 "child = subprocess.Popen(['/bin/sleep', '60'], start_new_session=True); "
                 "print(child.pid, flush=True); child.wait()"],
                env=env,
                stdout=subprocess.PIPE,
            )
            assert sleeper.stdout is not None
            sleep_pid = int(sleeper.stdout.readline())
            found, _ = PROCESS_SUPERVISOR.owned_process_ids(None, token)
            self.assertIn(PROCESS_SUPERVISOR.process_identity(sleep_pid), found)
        finally:
            if sleeper is not None:
                for pid, _ in PROCESS_SUPERVISOR.owned_process_ids(None, token)[0]:
                    try:
                        os.kill(pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                sleeper.wait(timeout=10)
                assert sleeper.stdout is not None
                sleeper.stdout.close()

    def test_signal_skips_reused_pid_identity(self) -> None:
        with mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=(4242, 8)
        ), mock.patch.object(PROCESS_SUPERVISOR.os, "kill") as kill:
            PROCESS_SUPERVISOR.signal_owned_ids(
                None, [(4242, 7)], signal.SIGTERM
            )
        kill.assert_not_called()

    def test_same_session_reuse_during_classification_is_not_a_target(self) -> None:
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "process_identity",
            side_effect=[(200, 2), (200, 3)],
        ), mock.patch("os.getsid", return_value=100):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "a" * 48),
                ([], True),
            )

    def test_ancestry_reuse_during_classification_is_not_a_target(self) -> None:
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR,
            "process_identity",
            side_effect=[(200, 2), (200, 3)],
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=(90, 1)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "descends_from_protected_process", return_value=False
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "b" * 48),
                ([], True),
            )

    def test_new_ssh_login_under_preexisting_root_listener_is_a_peer(self) -> None:
        # CORE-1564: sshd listener 204 (root) predates the run; a new login
        # spawns root sshd-session 300 and same-UID, unreadable sshd-session 400.
        uid_matches = {204: False, 300: False, 400: None}
        identities = {204: (204, 10), 300: (300, 20), 400: (400, 30)}
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[204]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", side_effect=uid_matches.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", side_effect=identities.get
        ):
            protected = PROCESS_SUPERVISOR.preexisting_indeterminate_identities("c" * 48)
        self.assertEqual(protected, frozenset({(204, 10)}))
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[204, 300, 400]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", side_effect=uid_matches.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", side_effect={400: 300, 300: 204, 204: 1}.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", side_effect=identities.get
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "c" * 48, protected),
                ([], False),
            )

    def test_leak_reparented_to_preexisting_foreign_subreaper_stays_indeterminate(self) -> None:
        # Root subreaper 204 (WSL's /init, PID > 1) predates the run. Our
        # unreadable leak 400 is reparented straight to it: no new process of
        # another user lies between them, so nothing proves a peer (CORE-1564).
        uid_matches = {204: False, 400: None}
        identities = {204: (204, 10), 400: (400, 30)}
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[204, 400]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", side_effect=uid_matches.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", side_effect={400: 204, 204: 1}.get
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", side_effect=identities.get
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "c" * 48, frozenset({(204, 10)})),
                ([], True),
            )

    def test_unreadable_owned_descendant_is_a_concrete_signal_target(self) -> None:
        protected = frozenset({(150, 1)})
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", return_value=100
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=(200, 2)
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "b" * 48, protected),
                ([(200, 2)], False),
            )

    def test_verified_subreaper_excludes_unrelated_pid1_orphan(self) -> None:
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=None
        ) as process_has_token, mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", return_value=1
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=(200, 2)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=(90, 1)
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "d" * 48),
                ([], False),
            )
        process_has_token.assert_not_called()

    def test_pid1_orphan_stays_indeterminate_without_live_subreaper(self) -> None:
        with mock.patch.object(
            PROCESS_SUPERVISOR, "all_process_ids", return_value=[200]
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_matches_effective_uid", return_value=True
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_has_token", return_value=None
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_parent_id", return_value=1
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "process_identity", return_value=(200, 2)
        ), mock.patch.object(
            PROCESS_SUPERVISOR, "active_subreaper_identity", return_value=None
        ), mock.patch("os.getsid", return_value=999):
            self.assertEqual(
                PROCESS_SUPERVISOR.owned_process_ids(100, "e" * 48),
                ([], True),
            )

    @unittest.skipUnless(sys.platform == "linux", "requires Linux child subreapers")
    def test_double_fork_setsid_descendant_reparents_to_subreaper(self) -> None:
        probe = f'''\
import ctypes
import errno
import importlib.util
import os
import signal
import time
from pathlib import Path

path = Path({str(SUPERVISOR)!r})
spec = importlib.util.spec_from_file_location("supervisor_probe", path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
assert module.enable_linux_child_subreaper()
read_fd, write_fd = os.pipe()
child = os.fork()
if child == 0:
    os.close(read_fd)
    os.setsid()
    grandchild = os.fork()
    if grandchild == 0:
        os.write(write_fd, str(os.getpid()).encode("ascii"))
        os.close(write_fd)
        while True:
            signal.pause()
    os._exit(0)
os.close(write_fd)
os.waitpid(child, 0)
grandchild = int(os.read(read_fd, 32))
os.close(read_fd)
deadline = time.monotonic() + 2
while module.process_parent_id(grandchild) != os.getpid() and time.monotonic() < deadline:
    time.sleep(0.01)
assert module.process_parent_id(grandchild) == os.getpid()
module.all_process_ids = lambda: [grandchild]
module.process_matches_effective_uid = lambda _pid: True
module.process_has_token = lambda *_args, **_kwargs: None
owned, indeterminate = module.owned_process_ids(999999, "f" * 48)
assert owned == [module.process_identity(grandchild)] and not indeterminate
module.signal_owned_ids(999999, owned, signal.SIGTERM)
os.waitpid(grandchild, 0)
assert module.process_identity(grandchild) is None
'''
        completed = subprocess.run(
            [sys.executable, "-c", probe], check=False, timeout=5
        )
        self.assertEqual(completed.returncode, 0)

    @unittest.skipUnless(sys.platform == "linux", "requires Linux child subreapers")
    def test_zombie_supervisor_parent_cannot_hide_detached_descendant(self) -> None:
        probe_token = secrets.token_hex(24)
        probe = f'''\
import ctypes
import errno
import importlib.util
import os
import signal
import sys
import time
from pathlib import Path

path = Path({str(SUPERVISOR)!r})
spec = importlib.util.spec_from_file_location("supervisor_parent_death_probe", path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)
assert module.enable_linux_child_subreaper()
outer_identity = module.process_identity(os.getpid())
assert outer_identity is not None
token = {probe_token!r}
read_fd, write_fd = os.pipe()
parent = os.fork()
if parent == 0:
    os.close(read_fd)
    assert module.enable_linux_child_subreaper()
    child = os.fork()
    if child == 0:
        os.setsid()
        grandchild = os.fork()
        if grandchild == 0:
            os.set_inheritable(write_fd, True)
            env = os.environ.copy()
            env[module.token_env_name(token)] = token
            env["SUPERVISOR_PROBE_READY_FD"] = str(write_fd)
            code = """\
import os
import signal
fd = int(os.environ.pop("SUPERVISOR_PROBE_READY_FD"))
os.write(fd, str(os.getpid()).encode("ascii"))
os.close(fd)
while True:
    signal.pause()
"""
            os.execve(sys.executable, [sys.executable, "-c", code], env)
        os._exit(0)
    os.waitpid(child, 0)
    os._exit(0)
os.close(write_fd)
parent_identity = None
deadline = time.monotonic() + 2
while parent_identity is None and time.monotonic() < deadline:
    parent_identity = module.process_identity(parent)
assert parent_identity is not None
grandchild = int(os.read(read_fd, 32))
os.close(read_fd)
os.waitid(os.P_PID, parent, os.WEXITED | os.WNOWAIT)
assert module.linux_process_is_zombie(parent)
deadline = time.monotonic() + 2
while module.process_parent_id(grandchild) != os.getpid() and time.monotonic() < deadline:
    time.sleep(0.01)
assert module.process_parent_id(grandchild) == os.getpid()
os.environ[module.SUBREAPER_IDENTITY_ENV] = f"{{parent_identity[0]}}:{{parent_identity[1]}}"
assert module.active_subreaper_identity() is None
module.all_process_ids = lambda: [grandchild]
owned, indeterminate = module.owned_process_ids(parent, token, frozenset({{outer_identity}}))
grandchild_identity = module.process_identity(grandchild)
assert grandchild_identity is not None
assert owned == [grandchild_identity] and not indeterminate
module.process_has_token = lambda *_args, **_kwargs: None
owned, indeterminate = module.owned_process_ids(parent, token, frozenset({{outer_identity}}))
assert owned == [] and indeterminate
os.kill(grandchild, signal.SIGKILL)
os.waitpid(grandchild, 0)
os.waitpid(parent, 0)
'''
        try:
            completed = subprocess.run(
                [sys.executable, "-c", probe], check=False, timeout=8
            )
        finally:
            # Keep a failed planted-child assertion from contaminating the
            # host that the supervisor inventory tests are meant to protect.
            identities, _ = PROCESS_SUPERVISOR.owned_process_ids(
                None, probe_token
            )
            PROCESS_SUPERVISOR.signal_owned_ids(
                None, identities, signal.SIGKILL
            )
        self.assertEqual(completed.returncode, 0)

    def test_only_shard_supervisors_get_extended_quiescence(self) -> None:
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(
                PROCESS_SUPERVISOR.quiescence_grace_seconds(
                    "ROADMAP_TEST_SHARD_7_SUPERVISED"
                ),
                PROCESS_SUPERVISOR.SHARD_QUIESCENCE_GRACE_SECONDS,
            )
            self.assertEqual(
                PROCESS_SUPERVISOR.quiescence_grace_seconds(
                    "ROADMAP_FINISH_GATE_SUPERVISED"
                ),
                0.15,
            )
        ancestor_token = PROCESS_SUPERVISOR.token_env_name("c" * 48)
        with mock.patch.dict(os.environ, {ancestor_token: "c" * 48}, clear=True):
            self.assertEqual(
                PROCESS_SUPERVISOR.quiescence_grace_seconds(
                    "ROADMAP_MERGE_GATE_SUPERVISED"
                ),
                PROCESS_SUPERVISOR.SHARD_QUIESCENCE_GRACE_SECONDS,
            )


if __name__ == "__main__":
    if sys.argv[1:2] == ["--guardian"]:
        owner = os.environ.pop("TOKEN_TEST_OWNER_PID", None)
        owner_match = os.environ.pop("TOKEN_TEST_OWNER_TOKEN_MATCH", None)
        if os.environ.pop("TOKEN_TEST_FORCE_INDETERMINATE", None) == "1":
            PROCESS_SUPERVISOR.owned_process_ids = lambda *_args, **_kwargs: ([], True)
        if owner is not None:
            owner_pid = int(owner)

            def scoped_process_ids() -> list[int]:
                try:
                    os.kill(owner_pid, 0)
                except ProcessLookupError:
                    return []
                return [owner_pid]

            PROCESS_SUPERVISOR.all_process_ids = scoped_process_ids
            if owner_match is not None:
                expected_match = owner_match == "1"

                def scoped_token_match(pid: int, *_args: object, **_kwargs: object) -> bool:
                    if pid != owner_pid:
                        return False
                    if PROCESS_SUPERVISOR.process_identity(pid) is None:
                        return False
                    if (
                        sys.platform == "linux"
                        and PROCESS_SUPERVISOR.linux_process_is_zombie(pid)
                    ):
                        return False
                    return expected_match

                PROCESS_SUPERVISOR.process_has_token = scoped_token_match
        protected = frozenset(
            tuple(map(int, identity.split(":")))
            for identity in sys.argv[4].split(",")
            if identity
        )
        raise SystemExit(
            PROCESS_SUPERVISOR.guardian_main(int(sys.argv[2]), int(sys.argv[3]), protected)
        )
    unittest.main()
