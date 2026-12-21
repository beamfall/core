#!/usr/bin/env python3
"""Run one latest-wins gate per worktree and one gate per Git repository.

Generic descendants must remain in the worker process group. The canonical gate
opts into nested-session cleanup and runs this coordinator beneath an independent
parent-loss guardian. If the lock-holding coordinator is SIGKILLed, that guardian
retires every tagged descendant before any inherited lock can become available.

The cheap preflight lane (GATE_PREFLIGHT=1, `make gate-preflight`) never waits
on the full-gate capacity lock (CORE-1321): queued behind ~37-minute gates it
cost a whole slot for a seconds-scale check. It takes its own repository-wide
preflight lock with a FIFO cross-worktree waiter queue (CORE-4959) so older
eligible waiters make forward progress under repeated arrivals, keeps its
latest-wins generation apart from full gates so a preflight never supersedes a
full gate in the same worktree, and records queue time separately from worker
execution time. Every lock wait is announced on stderr with the recorded
holder, then again periodically.

A routed gate (GATE_LATEST_ROUTED=1, set by gate-entry.sh when the worktree's
gate runs on a Linux gate host, CORE-4852) keeps latest-wins with the other full
gates of its worktree but takes neither the machine slot nor repository
capacity: its work runs on the host, under that host's own slot.

A full gate first queues for the machine-wide gate slot (script/gate-slot.py,
CORE-1470), which every repository's gate shares, and holds it until its worker
and the worker's descendants are gone. A gate already running under the slot's
holder does not queue again, and a preflight never queues.
"""

from __future__ import annotations

from contextlib import ExitStack, contextmanager
from dataclasses import dataclass, field
import errno
import fcntl
import importlib.util
import json
import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time


SUPERSEDED_EXIT = 75
POLL_SECONDS = 0.05
WAIT_NOTICE_SECONDS = 30.0
ROOT = Path(__file__).resolve().parents[2]
COORDINATOR_SUPERVISED_FLAG = "GATE_LATEST_COORDINATOR_SUPERVISED"
CAPACITY_LOCK_FD = "BEAMFALL_GATE_CAPACITY_FD"
TIMING_FILE_ENV = "GATE_LATEST_TIMING_FILE"
MACHINE_SLOT = ROOT / "script" / "gate-slot.py"
PROCESS_SUPERVISOR_SIGNAL_GRACE = (
    "BEAMFALL_PROCESS_SUPERVISOR_SIGNAL_GRACE_SECONDS"
)


def git_common_dir() -> Path:
    common_dir = subprocess.run(
        [
            "git",
            "rev-parse",
            "--path-format=absolute",
            "--git-common-dir",
        ],
        cwd=ROOT,
        check=True,
        capture_output=True,
        text=True,
    ).stdout.strip()
    return Path(common_dir).resolve(strict=True)


def read_generation(path: Path) -> int:
    try:
        raw = path.read_text(encoding="utf-8").strip()
    except FileNotFoundError:
        return 0
    generation = int(raw)
    if generation < 0:
        raise ValueError(f"negative gate generation in {path}")
    return generation


def write_generation(path: Path, generation: int) -> None:
    fd, temporary = tempfile.mkstemp(prefix="generation.", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            stream.write(f"{generation}\n")
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
    finally:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass


def default_gocache_dir() -> Path:
    # GATE-GOCACHE-PERSIST-1: repo-root .gocache is the reserved, gitignored
    # convention (see .gitignore: "Local Go build cache (GOCACHE=.gocache;
    # never commit)"). GATE_LATEST_GOCACHE_DIR overrides it, mirroring
    # GATE_LATEST_STATE_DIR's override for hermetic tests.
    return Path(os.environ.get("GATE_LATEST_GOCACHE_DIR", str(ROOT / ".gocache")))


def allocate_generation(control_lock: Path, generation_path: Path) -> int:
    with control_lock.open("a+b") as stream:
        fcntl.flock(stream, fcntl.LOCK_EX)
        generation = read_generation(generation_path) + 1
        write_generation(generation_path, generation)
        return generation


def process_alive(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def lock_holder(stream) -> str:
    """Describe the holder a coordinator recorded in the lock file, if any.

    Only this coordinator records itself; a holder that does not (for example
    `script/gate-capacity.py`) or a record left by a SIGKILLed coordinator is
    reported as unrecorded rather than named wrongly.
    """
    try:
        stream.seek(0)
        record = stream.read(512).decode("utf-8", errors="replace").strip()
    except OSError:
        record = ""
    pid_field = record.split(" ", 2)[1:2] if record.startswith("pid ") else []
    if pid_field and pid_field[0].isdecimal() and process_alive(int(pid_field[0])):
        return record
    return "a holder that recorded no pid (script/gate-capacity.py or an external lock)"


def record_holder(stream, generation: int) -> None:
    # The lock file is opened "a+b": after truncation the append lands at 0.
    try:
        stream.truncate(0)
        stream.write(f"pid {os.getpid()} gate run {generation} in {ROOT}\n".encode())
        stream.flush()
    except OSError:
        pass


def clear_holder(stream) -> None:
    try:
        stream.truncate(0)
    except (OSError, ValueError):
        pass


def write_json_atomic(path: Path, payload: dict) -> None:
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    fd, temporary = tempfile.mkstemp(prefix=f"{path.name}.", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as stream:
            stream.write(json.dumps(payload, sort_keys=True) + "\n")
            stream.flush()
        os.replace(temporary, path)
    finally:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass


@dataclass
class AcquireResult:
    acquired: bool
    wait_seconds: float
    holders_seen: list[str] = field(default_factory=list)
    initial_position: int | None = None
    max_queue_depth: int | None = None


class LockWaitQueue:
    """Per-lock FIFO waiter queue with kernel-enforced crash recovery (CORE-4959).

    Each waiter allocates a monotonic sequence number under a short-lived mutex
    and holds an exclusive flock on its own ticket file until it either
    acquires the target lock, is superseded/cancelled, or dies. Because the
    kernel releases the ticket flock immediately on process exit or SIGKILL,
    dead waiters are reaped on the next queue scan with no timeout or ps poll.
    """

    def __init__(
        self,
        directory: Path,
        generation: int,
        generation_path: Path,
    ) -> None:
        self.directory = directory
        self.generation = generation
        self.generation_path = generation_path
        self.sequence: int | None = None
        self.ticket_path: Path | None = None
        self.ticket_stream = None

    @contextmanager
    def _mutex(self):
        self.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
        fd = os.open(
            self.directory / "mutex",
            os.O_CLOEXEC | os.O_CREAT | os.O_RDWR,
            0o600,
        )
        try:
            fcntl.flock(fd, fcntl.LOCK_EX)
            yield
        finally:
            os.close(fd)

    def _next_sequence(self, existing: list[tuple[int, Path]]) -> int:
        counter = self.directory / "sequence"
        try:
            last = int(counter.read_text(encoding="utf-8").strip() or "0")
        except (OSError, ValueError):
            last = 0
        sequence = max([last, *(seq for seq, _ in existing)]) + 1
        counter.write_text(f"{sequence}\n", encoding="utf-8")
        return sequence

    @staticmethod
    def _ticket_files(directory: Path) -> list[tuple[int, Path]]:
        tickets: list[tuple[int, Path]] = []
        for path in directory.glob("*.waiter"):
            prefix = path.name.split(".", 1)[0]
            if prefix.isdecimal():
                tickets.append((int(prefix), path))
        tickets.sort(key=lambda item: (item[0], item[1].name))
        return tickets

    def join(self) -> None:
        with self._mutex():
            existing = self._ticket_files(self.directory)
            sequence = self._next_sequence(existing)
            ticket_path = self.directory / f"{sequence:012d}.{os.getpid()}.waiter"
            fd = os.open(
                ticket_path,
                os.O_CLOEXEC | os.O_CREAT | os.O_RDWR,
                0o600,
            )
            stream = os.fdopen(fd, "r+b")
            try:
                fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
                payload = {
                    "seq": sequence,
                    "pid": os.getpid(),
                    "generation": self.generation,
                    "generation_path": str(self.generation_path),
                    "root": str(ROOT),
                    "enqueued_at": time.time(),
                }
                stream.truncate(0)
                stream.write((json.dumps(payload, sort_keys=True) + "\n").encode("utf-8"))
                stream.flush()
            except BaseException:
                stream.close()
                ticket_path.unlink(missing_ok=True)
                raise
            self.sequence = sequence
            self.ticket_path = ticket_path
            self.ticket_stream = stream

    def _other_waiter_eligible(self, path: Path) -> bool:
        """Return True if another waiter's ticket is alive and not superseded.

        Must be called with _mutex held. Unlinks stale tickets whose owner
        has exited or been SIGKILLed.
        """
        try:
            fd = os.open(path, os.O_CLOEXEC | os.O_RDWR)
        except FileNotFoundError:
            return False
        except OSError:
            return True
        try:
            try:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                raw = os.pread(fd, 4096, 0).decode("utf-8", errors="replace").strip()
                if raw:
                    try:
                        meta = json.loads(raw)
                        gen_path = Path(meta["generation_path"])
                        waiter_gen = int(meta["generation"])
                        if read_generation(gen_path) != waiter_gen:
                            return False
                    except (OSError, ValueError, KeyError, TypeError):
                        pass
                return True
            try:
                path.unlink(missing_ok=True)
            except OSError:
                pass
            return False
        finally:
            os.close(fd)

    def position(self) -> tuple[int, int]:
        """Return (1-based position, total live eligible waiters)."""
        assert self.sequence is not None and self.ticket_path is not None
        with self._mutex():
            ahead = 0
            total = 0
            seen_self = False
            for seq, path in self._ticket_files(self.directory):
                if path == self.ticket_path:
                    seen_self = True
                    total += 1
                    continue
                if not self._other_waiter_eligible(path):
                    continue
                total += 1
                if seq < self.sequence:
                    ahead += 1
            if not seen_self:
                total += 1
            return ahead + 1, total

    def leave(self) -> None:
        if self.ticket_stream is None:
            return
        stream = self.ticket_stream
        ticket_path = self.ticket_path
        self.ticket_stream = None
        self.ticket_path = None
        self.sequence = None
        try:
            with self._mutex():
                if ticket_path is not None:
                    ticket_path.unlink(missing_ok=True)
        except OSError:
            if ticket_path is not None:
                try:
                    ticket_path.unlink(missing_ok=True)
                except OSError:
                    pass
        finally:
            try:
                stream.close()
            except OSError:
                pass


def acquire_if_latest(
    stream,
    generation: int,
    generation_path: Path,
    stopped,
    label: str = "",
    wait_queue: LockWaitQueue | None = None,
) -> AcquireResult:
    started = time.monotonic()
    last_notice = None
    noticed_at = 0.0
    had_wait = False
    holders_seen: list[str] = []
    initial_position: int | None = None
    max_queue_depth: int | None = None

    def record_wait_notice(position: int | None, waiting: int | None) -> None:
        nonlocal last_notice, noticed_at, had_wait
        had_wait = True
        waited = time.monotonic() - started
        holder = lock_holder(stream)
        if holder not in holders_seen:
            holders_seen.append(holder)
        if not label:
            return
        notice = (holder, position)
        if notice != last_notice or waited - noticed_at >= WAIT_NOTICE_SECONDS:
            if position is not None and waiting is not None:
                print(
                    f"gate: run {generation} waiting for {label}, "
                    f"queue position {position} of {waiting}, held by "
                    f"{holder} ({waited:.0f}s so far)",
                    file=sys.stderr,
                    flush=True,
                )
            else:
                print(
                    f"gate: run {generation} waiting for {label} held by "
                    f"{holder} ({waited:.0f}s so far)",
                    file=sys.stderr,
                    flush=True,
                )
            last_notice = notice
            noticed_at = waited

    if wait_queue is not None:
        wait_queue.join()
    try:
        while not stopped():
            if read_generation(generation_path) != generation:
                return AcquireResult(
                    acquired=False,
                    wait_seconds=time.monotonic() - started,
                    holders_seen=holders_seen,
                    initial_position=initial_position,
                    max_queue_depth=max_queue_depth,
                )
            position = None
            waiting = None
            if wait_queue is not None:
                position, waiting = wait_queue.position()
                if initial_position is None:
                    initial_position = position
                if max_queue_depth is None or waiting > max_queue_depth:
                    max_queue_depth = waiting
                if position > 1:
                    record_wait_notice(position, waiting)
                    time.sleep(POLL_SECONDS)
                    continue
            try:
                fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                record_wait_notice(position, waiting)
                time.sleep(POLL_SECONDS)
                continue
            if read_generation(generation_path) != generation:
                try:
                    fcntl.flock(stream, fcntl.LOCK_UN)
                except OSError:
                    pass
                return AcquireResult(
                    acquired=False,
                    wait_seconds=time.monotonic() - started,
                    holders_seen=holders_seen,
                    initial_position=initial_position,
                    max_queue_depth=max_queue_depth,
                )
            wait_seconds = time.monotonic() - started
            if label:
                record_holder(stream, generation)
                if had_wait:
                    print(
                        f"gate: run {generation} acquired {label} after "
                        f"{wait_seconds:.2f}s",
                        file=sys.stderr,
                        flush=True,
                    )
            return AcquireResult(
                acquired=True,
                wait_seconds=wait_seconds,
                holders_seen=holders_seen,
                initial_position=initial_position,
                max_queue_depth=max_queue_depth,
            )
        return AcquireResult(
            acquired=False,
            wait_seconds=time.monotonic() - started,
            holders_seen=holders_seen,
            initial_position=initial_position,
            max_queue_depth=max_queue_depth,
        )
    finally:
        if wait_queue is not None:
            wait_queue.leave()


def machine_slot_module():
    """script/gate-slot.py as a module, when this checkout carries it."""
    if not MACHINE_SLOT.is_file():
        return None
    spec = importlib.util.spec_from_file_location("gate_slot", MACHINE_SLOT)
    if spec is None or spec.loader is None:
        return None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def take_machine_slot(
    locks: ExitStack,
    preflight: bool,
    capacity_inherited: bool,
    command: list[str],
    generation: int,
    generation_path: Path,
    stopped,
):
    """Queue for the machine-wide gate slot ahead of repository capacity.

    One full gate runs on a machine at a time across every repository
    (CORE-1470). A preflight never queues; it only says who holds the slot.
    Neither does a gate whose ancestor already took a repository's capacity
    (this one's or another's) without the slot: waiting for the slot while
    holding capacity would deadlock with a gate that holds the slot and waits
    for that capacity.
    Returns (False, None) when the run was cancelled or superseded while
    queued, otherwise (True, slot), where slot is None unless this run now
    holds the slot itself. The slot is advisory plumbing around the gate, not
    part of its verdict: a store that cannot be used is reported and the gate
    runs without it.
    """
    try:
        gate_slot = machine_slot_module()
        if gate_slot is None or gate_slot.reentrant() is not None:
            return True, None
        if preflight:
            entries, _notes = gate_slot.snapshot()
            if entries:
                print(
                    f"gate: the machine gate slot is held by {gate_slot.describe(entries[0])}; "
                    "this preflight does not wait for it",
                    file=sys.stderr,
                    flush=True,
                )
            return True, None
        if capacity_inherited:
            print(
                "gate: repository capacity was taken before the machine gate slot; "
                "running without waiting for the slot",
                file=sys.stderr,
                flush=True,
            )
            return True, None
        slot = gate_slot.Slot(command, cwd=ROOT)
        slot.join()
        locks.callback(slot.leave)
        started = time.monotonic()
        last_notice, noticed_at = None, 0.0
        while not stopped():
            if read_generation(generation_path) != generation:
                return False, None
            state = slot.poll()
            for note in state.notes:
                print(f"gate: {note}", file=sys.stderr, flush=True)
            if state.held:
                if last_notice is not None:
                    print(
                        f"gate: run {generation} took the machine gate slot after "
                        f"{time.monotonic() - started:.0f}s",
                        file=sys.stderr,
                        flush=True,
                    )
                return True, slot
            notice = (state.holder["path"], state.position, state.waiting)
            now = time.monotonic()
            if notice != last_notice or now - noticed_at >= WAIT_NOTICE_SECONDS:
                print(
                    f"gate: run {generation} {gate_slot.waiting_line(state)}",
                    file=sys.stderr,
                    flush=True,
                )
                last_notice, noticed_at = notice, now
            time.sleep(gate_slot.POLL_SECONDS)
        return False, None
    except (ImportError, OSError, SyntaxError) as error:
        print(
            f"gate: machine gate slot unusable ({error}); running without the machine slot",
            file=sys.stderr,
            flush=True,
        )
        return True, None


def capacity_held_above() -> bool:
    """Whether a process above this one already holds a repository capacity lock.

    True for any open FD named in CAPACITY_LOCK_FD, this repository's lock or
    another's: either way the gate must not then wait for the machine slot.
    """
    raw_fd = os.environ.get(CAPACITY_LOCK_FD)
    if raw_fd is None or not raw_fd.isdecimal():
        return False
    try:
        os.fstat(int(raw_fd))
    except OSError:
        return False
    return True


def inherited_capacity_lock(lock_path: Path) -> int | None:
    """Return a private duplicate of an ancestor-owned capacity lock, if any.

    `script/gate-capacity.py` is the one capacity authority: whichever process
    first acquires the common-dir lock names its FD in CAPACITY_LOCK_FD, and
    every nested gate layer adopts that ownership instead of opening a new
    description, which would wait forever on its own ancestor (CORE-0392).
    An FD naming another repository's lock (a nested gate for a different
    repository) or a closed FD is not ours; an FD naming this lock without
    owning it is refused rather than trusted.
    """
    raw_fd = os.environ.get(CAPACITY_LOCK_FD)
    if raw_fd is None:
        return None
    if not raw_fd.isdecimal():
        raise OSError(errno.EBADF, f"invalid {CAPACITY_LOCK_FD}: {raw_fd!r}")
    lock = int(raw_fd)
    try:
        inherited = os.fstat(lock)
    except OSError as error:
        if error.errno != errno.EBADF:
            raise
        return None
    try:
        canonical = lock_path.stat()
    except FileNotFoundError:
        return None
    if (inherited.st_dev, inherited.st_ino) != (canonical.st_dev, canonical.st_ino):
        return None
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError as error:
        raise OSError(
            errno.EBUSY, f"{CAPACITY_LOCK_FD} does not own {lock_path}"
        ) from error
    # The duplicate shares the ancestor's open file description, so the lock
    # it already holds is ours too, and closing the duplicate never releases it.
    return os.dup(lock)


def group_exists(process_group: int) -> bool:
    try:
        os.killpg(process_group, 0)
        return True
    except ProcessLookupError:
        return False
    except PermissionError:
        # Darwin reports EPERM when the unreaped group leader is already a
        # zombie and no signalable group member remains.
        return False


def signal_group(process_group: int, signum: int) -> None:
    try:
        os.killpg(process_group, signum)
    except ProcessLookupError:
        pass


def stop_worker(
    process: subprocess.Popen[bytes],
    first_signal: int,
    grace: float,
    worker_reaps_descendants: bool = False,
) -> int:
    process_group = process.pid
    signal_group(process_group, first_signal)
    if not worker_reaps_descendants:
        deadline = time.monotonic() + grace
        while group_exists(process_group) and time.monotonic() < deadline:
            time.sleep(min(POLL_SECONDS, max(0.0, deadline - time.monotonic())))
        if group_exists(process_group):
            signal_group(process_group, signal.SIGKILL)
    returncode = process.wait()
    while group_exists(process_group):
        time.sleep(POLL_SECONDS)
    return returncode


def finish_worker(
    process: subprocess.Popen[bytes], grace: float, worker_reaps_descendants: bool
) -> None:
    if group_exists(process.pid):
        stop_worker(process, signal.SIGTERM, grace, worker_reaps_descendants)
    else:
        process.wait()


def exit_status(returncode: int) -> int:
    if returncode >= 0:
        return returncode
    return 128 - returncode


def supervise_canonical_coordinator(command: list[str]) -> None:
    """Re-exec canonical coordinators beneath the parent-loss guardian."""
    if os.environ.get("GATE_WORKER_REAPS_DESCENDANTS") != "1":
        return
    if os.environ.get(COORDINATOR_SUPERVISED_FLAG) == "1":
        return
    supervisor = Path(
        os.environ.get(
            "GATE_PROCESS_SUPERVISOR",
            ROOT / "script" / "test-process-supervisor.py",
        )
    ).resolve()
    if not supervisor.is_file():
        raise OSError(f"gate process supervisor missing: {supervisor}")
    environment = os.environ.copy()
    os.execvpe(
        sys.executable,
        [
            sys.executable,
            str(supervisor),
            COORDINATOR_SUPERVISED_FLAG,
            sys.executable,
            str(Path(__file__).resolve()),
            "--",
            *command,
        ],
        environment,
    )


def supervise(command: list[str]) -> int:
    preflight = os.environ.get("GATE_PREFLIGHT") == "1"
    routed = not preflight and os.environ.get("GATE_LATEST_ROUTED") == "1"
    state_dir = Path(
        os.environ.get("GATE_LATEST_STATE_DIR", ROOT / ".agent-evidence" / "gate-latest")
    )
    if preflight:
        state_dir = state_dir / "preflight"
    state_dir.mkdir(mode=0o700, parents=True, exist_ok=True)
    generation_path = state_dir / "generation"
    grace = float(os.environ.get("GATE_CANCEL_GRACE_SECONDS", "2"))
    if grace < 0:
        raise ValueError("GATE_CANCEL_GRACE_SECONDS must be non-negative")
    worker_reaps_descendants = (
        os.environ.get("GATE_WORKER_REAPS_DESCENDANTS") == "1"
    )

    received_signal = 0

    def remember_signal(signum, _frame) -> None:
        nonlocal received_signal
        if not received_signal:
            received_signal = signum

    # Handlers go in before the generation is published: once a run is
    # visible as queued, a cancellation must be remembered, not lost to a
    # default handler.
    handled = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)
    previous_handlers = {signum: signal.signal(signum, remember_signal) for signum in handled}
    try:
        generation = allocate_generation(state_dir / "control.lock", generation_path)
        try:
            common_dir = git_common_dir()
        except subprocess.CalledProcessError:
            # A group-delivered cancellation also kills the git child; report
            # the cancellation, not a coordinator failure.
            if received_signal:
                return 128 + received_signal
            raise
        lane = "preflight" if preflight else ("routed" if routed else "full")
        slot_wait_seconds = 0.0
        capacity_wait_seconds = 0.0
        run_lock_wait_seconds = 0.0
        exec_seconds = 0.0
        capacity_holders_seen: list[str] = []
        capacity_initial_position: int | None = None
        capacity_max_queue_depth: int | None = None

        def record_timing(outcome: str, exit_code: int) -> None:
            queue_seconds = (
                slot_wait_seconds + capacity_wait_seconds + run_lock_wait_seconds
            )
            total_seconds = queue_seconds + exec_seconds
            payload = {
                "generation": generation,
                "lane": lane,
                "root": str(ROOT),
                "outcome": outcome,
                "exit_code": exit_code,
                "queue_seconds": round(queue_seconds, 6),
                "slot_queue_seconds": round(slot_wait_seconds, 6),
                "capacity_queue_seconds": round(capacity_wait_seconds, 6),
                "run_lock_queue_seconds": round(run_lock_wait_seconds, 6),
                "execution_seconds": round(exec_seconds, 6),
                "total_seconds": round(total_seconds, 6),
                "holders_seen": capacity_holders_seen,
                "initial_queue_position": capacity_initial_position,
                "max_queue_depth": capacity_max_queue_depth,
            }
            try:
                if read_generation(generation_path) == generation:
                    write_json_atomic(state_dir / "timing.json", payload)
            except (OSError, ValueError):
                pass
            timing_override = os.environ.get(TIMING_FILE_ENV)
            if timing_override:
                try:
                    write_json_atomic(Path(timing_override), payload)
                except OSError:
                    pass
            if preflight:
                print(
                    f"gate: run {generation} preflight timing: "
                    f"queue={queue_seconds:.2f}s exec={exec_seconds:.2f}s "
                    f"total={total_seconds:.2f}s",
                    file=sys.stderr,
                    flush=True,
                )

        preflight_queue: LockWaitQueue | None = None
        if preflight:
            capacity_path = common_dir / "beamfall-gate.preflight.lock"
            capacity_label = f"the gate-preflight lock ({capacity_path})"
            capacity_fd = None
            preflight_queue = LockWaitQueue(
                common_dir / "beamfall-gate.preflight.queue",
                generation,
                generation_path,
            )
        elif routed:
            # Not repository capacity: a per-worktree lock, so a newer gate of
            # this worktree, routed or local, still cancels this one.
            capacity_path = state_dir / "routed.lock"
            capacity_label = f"this worktree's routed-gate lock ({capacity_path})"
            capacity_fd = None
        else:
            capacity_path = common_dir / "beamfall-gate.capacity.lock"
            capacity_label = f"gate capacity ({capacity_path})"
            capacity_fd = inherited_capacity_lock(capacity_path)
        capacity_inherited = not preflight and not routed and capacity_held_above()
        if capacity_fd is None:
            capacity_fd = os.open(
                capacity_path,
                os.O_CLOEXEC | os.O_CREAT | os.O_RDWR,
                0o600,
            )
        with ExitStack() as locks:
            capacity_lock = locks.enter_context(os.fdopen(capacity_fd, "a+b"))
            slot_started = time.monotonic()
            proceed, machine_slot = (True, None) if routed else take_machine_slot(
                locks,
                preflight,
                capacity_inherited,
                command,
                generation,
                generation_path,
                lambda: bool(received_signal),
            )
            if not preflight and not routed:
                slot_wait_seconds = time.monotonic() - slot_started
            if not proceed:
                if received_signal:
                    status = 128 + received_signal
                    record_timing("cancelled", status)
                    return status
                print(
                    f"gate: run {generation} superseded before start by run "
                    f"{read_generation(generation_path)}",
                    file=sys.stderr,
                )
                record_timing("superseded", SUPERSEDED_EXIT)
                return SUPERSEDED_EXIT
            capacity_result = acquire_if_latest(
                capacity_lock,
                generation,
                generation_path,
                lambda: bool(received_signal),
                capacity_label,
                wait_queue=preflight_queue,
            )
            capacity_wait_seconds = capacity_result.wait_seconds
            capacity_holders_seen = capacity_result.holders_seen
            capacity_initial_position = capacity_result.initial_position
            capacity_max_queue_depth = capacity_result.max_queue_depth
            if not capacity_result.acquired:
                if received_signal:
                    status = 128 + received_signal
                    record_timing("cancelled", status)
                    return status
                print(
                    f"gate: run {generation} superseded before start by run "
                    f"{read_generation(generation_path)}",
                    file=sys.stderr,
                )
                record_timing("superseded", SUPERSEDED_EXIT)
                return SUPERSEDED_EXIT
            locks.callback(clear_holder, capacity_lock)

            run_lock = locks.enter_context((state_dir / "run.lock").open("a+b"))
            run_lock_result = acquire_if_latest(
                run_lock,
                generation,
                generation_path,
                lambda: bool(received_signal),
                f"this worktree's run lock ({state_dir / 'run.lock'})",
            )
            run_lock_wait_seconds = run_lock_result.wait_seconds
            if not run_lock_result.acquired:
                if received_signal:
                    status = 128 + received_signal
                    record_timing("cancelled", status)
                    return status
                print(
                    f"gate: run {generation} superseded before start by run "
                    f"{read_generation(generation_path)}",
                    file=sys.stderr,
                )
                record_timing("superseded", SUPERSEDED_EXIT)
                return SUPERSEDED_EXIT
            locks.callback(clear_holder, run_lock)

            environment = os.environ.copy()
            environment.pop("GATE_WORKER_REAPS_DESCENDANTS", None)
            environment.pop(COORDINATOR_SUPERVISED_FLAG, None)
            environment.pop(PROCESS_SUPERVISOR_SIGNAL_GRACE, None)
            environment["GATE_RUN_ID"] = str(generation)
            if routed:
                environment.pop(CAPACITY_LOCK_FD, None)
            elif preflight:
                # The preflight lock is not gate capacity: never name it as
                # such, and tell gate.sh not to re-acquire capacity itself.
                environment.pop(CAPACITY_LOCK_FD, None)
                environment["BEAMFALL_GATE_CAPACITY_HELD"] = "1"
            else:
                environment[CAPACITY_LOCK_FD] = str(capacity_lock.fileno())
            if machine_slot is not None:
                environment["BEAMFALL_GATE_SLOT_HELD"] = str(machine_slot.path)
            process = None
            exec_started: float | None = None
            try:
                if "GOCACHE" not in os.environ:
                    # Environment presence is the coordinator boundary: even an
                    # explicit empty value is forwarded byte-for-byte. Default
                    # to a persistent, gitignored cache dir (reused, never
                    # deleted here) instead of a fresh-then-discarded tempdir,
                    # so warm `go build`/`go test` reuse survives across gate
                    # runs. Safe to share across concurrent repositories: the
                    # Go build/test cache is designed for concurrent access
                    # (internally lock-file guarded). This makes every gate
                    # `go test` call's own result cache load-bearing, which is
                    # why every such call under tools/ and script/ must carry
                    # -count=1 (audited by tools/gate/go-test-count1-check.sh)
                    # so a warm cache can never silently replay a stale PASS.
                    default_cache = default_gocache_dir()
                    default_cache.mkdir(parents=True, exist_ok=True)
                    environment["GOCACHE"] = str(default_cache.resolve())
                exec_started = time.monotonic()
                process = subprocess.Popen(
                    command,
                    cwd=ROOT,
                    env=environment,
                    pass_fds=(capacity_lock.fileno(), run_lock.fileno()),
                    start_new_session=True,
                )
                while True:
                    if received_signal:
                        stop_worker(
                            process,
                            received_signal,
                            grace,
                            worker_reaps_descendants,
                        )
                        exec_seconds = time.monotonic() - exec_started
                        status = 128 + received_signal
                        record_timing("cancelled", status)
                        return status

                    desired = read_generation(generation_path)
                    if desired != generation:
                        print(
                            f"gate: run {generation} superseded by run {desired}; cancelling",
                            file=sys.stderr,
                        )
                        stop_worker(
                            process,
                            signal.SIGTERM,
                            grace,
                            worker_reaps_descendants,
                        )
                        exec_seconds = time.monotonic() - exec_started
                        record_timing("superseded", SUPERSEDED_EXIT)
                        return SUPERSEDED_EXIT

                    returncode = process.poll()
                    if returncode is not None:
                        exec_seconds = time.monotonic() - exec_started
                        if read_generation(generation_path) != generation:
                            record_timing("superseded", SUPERSEDED_EXIT)
                            return SUPERSEDED_EXIT
                        status = exit_status(returncode)
                        record_timing("completed", status)
                        return status
                    time.sleep(POLL_SECONDS)
            finally:
                if process is not None:
                    finish_worker(process, grace, worker_reaps_descendants)
    finally:
        for signum, previous in previous_handlers.items():
            signal.signal(signum, previous)


def main() -> int:
    command = sys.argv[1:]
    if command[:1] == ["--"]:
        command = command[1:]
    if not command:
        print("usage: gate_latest.py -- COMMAND [ARG ...]", file=sys.stderr)
        return 64
    try:
        supervise_canonical_coordinator(command)
        return supervise(command)
    except (OSError, subprocess.SubprocessError, ValueError) as error:
        if os.environ.get("GATE_LATEST_DEBUG"):
            raise
        print(f"gate coordinator: {error}", file=sys.stderr)
        return 70


if __name__ == "__main__":
    raise SystemExit(main())
