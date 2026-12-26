#!/usr/bin/env python3
"""Run a test in an isolated session and reap every process it creates."""

from __future__ import annotations

import os
from pathlib import Path
import hashlib
import math
import re
import secrets
import select
import signal
import struct
import subprocess
import sys
import time
import ctypes
import ctypes.util
import errno
from functools import lru_cache
from typing import Optional


TOKEN_ENV_PREFIX = "BEAMFALL_PROCESS_SUPERVISOR_TOKEN_"
SIGNAL_GRACE_ENV = "BEAMFALL_PROCESS_SUPERVISOR_SIGNAL_GRACE_SECONDS"
TIMEOUT_SECONDS_ENV = "BEAMFALL_PROCESS_SUPERVISOR_TIMEOUT_SECONDS"
TIMEOUT_MARKER_ENV = "BEAMFALL_PROCESS_SUPERVISOR_TIMEOUT_MARKER"
SESSION_FILE_ENV = "BEAMFALL_PROCESS_SUPERVISOR_SESSION_FILE"
SESSION_FILE_DELAY_ENV = "BEAMFALL_PROCESS_SUPERVISOR_SESSION_FILE_DELAY_SECONDS"
CAPACITY_LOCK_FD = "BEAMFALL_GATE_CAPACITY_FD"
SUBREAPER_IDENTITY_ENV = "BEAMFALL_PROCESS_SUPERVISOR_SUBREAPER_IDENTITY"
PR_SET_CHILD_SUBREAPER = 36
PR_GET_CHILD_SUBREAPER = 37
ORPHAN_INDETERMINATE_GRACE_SECONDS = 1.0
SHARD_QUIESCENCE_GRACE_SECONDS = 1.0
GROUP_RETIREMENT_QUIET_SECONDS = 0.1
GROUP_RETIREMENT_MAX_PROBE_SECONDS = 0.3
GROUP_RETIREMENT_POLL_SECONDS = 0.02
ProcessIdentity = tuple[int, int]
# process_has_token's answer for a live Darwin process whose environment the
# kernel withholds. It is neither a token miss nor indeterminate: Darwin 27
# hides the environment of platform binaries such as /bin/bash and /bin/sleep
# even from same-UID readers, so owned_process_ids proves those by ancestry
# instead (CORE-3962).
ENVIRONMENT_HIDDEN = "environment-hidden"
PROCARGS_TRANSIENT = "procargs-transient"
DISARM_RETRY_DELAYS = (0.1, 0.2, 0.4, 0.8)


class InspectionIndeterminate(RuntimeError):
    """The process inventory could not prove absence."""


def token_env_name(token: str) -> str:
    # One key per nested supervisor keeps every ancestor's ownership marker in
    # the inherited environment. Reusing one key would make the inner boundary
    # invisible to an outer cancellation sweep.
    return f"{TOKEN_ENV_PREFIX}{token}"


def supervised_environment(env_flag: str, token: str) -> dict[str, str]:
    """Build the child environment without internal containment authority."""
    env = os.environ.copy()
    env.pop(SUBREAPER_IDENTITY_ENV, None)
    env[env_flag] = "1"
    env[token_env_name(token)] = token
    return env


def inherited_capacity_fd() -> Optional[int]:
    raw_fd = os.environ.get(CAPACITY_LOCK_FD)
    if raw_fd is None:
        return None
    if not raw_fd.isdecimal():
        raise OSError(errno.EBADF, f"invalid {CAPACITY_LOCK_FD}: {raw_fd!r}")
    capacity_fd = int(raw_fd)
    try:
        os.fstat(capacity_fd)
    except OSError as error:
        if error.errno != errno.EBADF:
            raise
        os.environ.pop(CAPACITY_LOCK_FD, None)
        print(
            f"test process supervisor discarded stale {CAPACITY_LOCK_FD}={raw_fd}",
            file=sys.stderr,
        )
        return None
    return capacity_fd


@lru_cache(maxsize=1)
def darwin_libc() -> ctypes.CDLL:
    library = ctypes.CDLL(ctypes.util.find_library("c"), use_errno=True)
    library.sysctl.argtypes = [
        ctypes.POINTER(ctypes.c_int),
        ctypes.c_uint,
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_size_t),
        ctypes.c_void_p,
        ctypes.c_size_t,
    ]
    library.sysctl.restype = ctypes.c_int
    return library


@lru_cache(maxsize=1)
def darwin_libproc() -> ctypes.CDLL:
    library = ctypes.CDLL("/usr/lib/libproc.dylib", use_errno=True)
    library.proc_listallpids.argtypes = [ctypes.c_void_p, ctypes.c_int]
    library.proc_listallpids.restype = ctypes.c_int
    library.proc_pidinfo.argtypes = [
        ctypes.c_int,
        ctypes.c_int,
        ctypes.c_uint64,
        ctypes.c_void_p,
        ctypes.c_int,
    ]
    library.proc_pidinfo.restype = ctypes.c_int
    library.proc_pidpath.argtypes = [ctypes.c_int, ctypes.c_void_p, ctypes.c_uint32]
    library.proc_pidpath.restype = ctypes.c_int
    return library


@lru_cache(maxsize=1)
def darwin_procargs_capacity() -> int:
    # KERN_PROCARGS2 may require the host's full ARG_MAX. A fixed smaller
    # buffer makes an unusually large argv/environment invisible to cleanup.
    try:
        return max(256 * 1024, int(os.sysconf("SC_ARG_MAX")))
    except (OSError, ValueError):
        return 1024 * 1024


def all_process_ids() -> list[int]:
    if sys.platform == "darwin":
        library = darwin_libproc()
        count = max(1024, library.proc_listallpids(None, 0) + 256)
        buffer = (ctypes.c_int * count)()
        found = library.proc_listallpids(buffer, ctypes.sizeof(buffer))
        if found < 0:
            raise InspectionIndeterminate("cannot enumerate Darwin processes")
        return [pid for pid in buffer[:found] if pid > 0]
    proc = Path("/proc")
    if proc.is_dir():
        try:
            return [int(entry.name) for entry in proc.iterdir() if entry.name.isdigit()]
        except OSError as error:
            raise InspectionIndeterminate("cannot enumerate /proc") from error
    raise InspectionIndeterminate("no process inventory is available")


def darwin_procargs_environment_hidden(image: bytes) -> bool:
    """Return whether a KERN_PROCARGS2 image ends after its argument strings.

    The image is argc, the exec path, NUL padding, argc argument strings and
    then the environment. When the kernel withholds the environment the image
    stops after argv; a process started with an empty environment looks the
    same. Neither can be proven ours by token. A malformed image counts as
    hidden, which only lets ancestry prove it.
    """
    if len(image) < 4:
        return True
    argc = struct.unpack_from("=i", image)[0]
    position = image.find(b"\0", 4)
    if argc < 0 or position < 0:
        return True
    while position < len(image) and image[position] == 0:
        position += 1
    for _ in range(argc):
        end = image.find(b"\0", position)
        if end < 0:
            return True
        position = end + 1
    return not image[position:].strip(b"\0")


def process_has_token(
    pid: int, token_entry: bytes, darwin_buffer: Optional[ctypes.Array] = None
) -> Optional[bool] | str:
    if sys.platform == "darwin":
        mib = (ctypes.c_int * 3)(1, 49, pid)  # CTL_KERN, KERN_PROCARGS2, pid
        # One buffer belongs to one enumeration sweep. Signal handlers can
        # start a nested sweep, so a process-global mutable buffer is unsafe.
        buffer = (
            darwin_buffer
            if darwin_buffer is not None
            else ctypes.create_string_buffer(darwin_procargs_capacity())
        )
        size = ctypes.c_size_t(len(buffer))
        ctypes.set_errno(0)
        if darwin_libc().sysctl(mib, 3, buffer, ctypes.byref(size), None, 0) != 0:
            error = ctypes.get_errno()
            if error == errno.EIO:
                return PROCARGS_TRANSIENT
            if error == errno.ESRCH:
                return False
            if error in (errno.EPERM, errno.EACCES):
                return None
            # KERN_PROCARGS2 reports EINVAL for zombies/kernel processes whose
            # argument/environment image no longer exists; they cannot carry an
            # inherited supervisor token. Other live inspection errors remain
            # indeterminate.
            return False if error == errno.EINVAL else None
        # Copy only the bytes the kernel wrote: ``buffer.raw`` materializes the
        # whole ARG_MAX buffer per process, about a gigabyte per full sweep.
        image = ctypes.string_at(buffer, min(size.value, len(buffer)))
        if token_entry + b"\0" in image:
            return True
        return ENVIRONMENT_HIDDEN if darwin_procargs_environment_hidden(image) else False
    try:
        return token_entry + b"\0" in Path(f"/proc/{pid}/environ").read_bytes()
    except (FileNotFoundError, ProcessLookupError):
        return False
    except PermissionError:
        return None
    except OSError as error:
        return False if error.errno in (errno.ENOENT, errno.ESRCH) else None


def process_matches_effective_uid(pid: int) -> Optional[bool]:
    """Return whether a Linux process can inherit this supervisor's token.

    Procfs commonly denies ``environ`` for unrelated users (including PID 1 on
    hosted CI). Such a process cannot be one of our descendants, so its denial
    is not global inventory ambiguity. Same-UID and non-proc platforms remain
    fail-closed when token inspection is unavailable.
    """
    if sys.platform == "darwin":
        return None
    proc = Path("/proc")
    if not proc.is_dir():
        return None
    try:
        return (proc / str(pid)).stat().st_uid == os.geteuid()
    except (FileNotFoundError, ProcessLookupError):
        return False
    except OSError as error:
        return False if error.errno in (errno.ENOENT, errno.ESRCH) else None


def parse_linux_process_identity(pid: int, stat_text: str) -> Optional[ProcessIdentity]:
    """Return (pid, starttime) from proc stat, whose comm field may contain ') '."""
    delimiter = stat_text.rfind(") ")
    if delimiter < 0:
        return None
    fields = stat_text[delimiter + 2 :].split()
    # fields[0] is proc field 3 (state), so field 22 (starttime) is index 19.
    if len(fields) <= 19:
        return None
    try:
        return pid, int(fields[19])
    except ValueError:
        return None


def linux_process_identity(pid: int) -> Optional[ProcessIdentity]:
    if sys.platform == "darwin":
        return None
    proc = Path("/proc")
    if not proc.is_dir():
        return None
    try:
        stat_text = (proc / str(pid) / "stat").read_text(encoding="utf-8")
    except (FileNotFoundError, ProcessLookupError):
        return None
    except OSError:
        return None
    return parse_linux_process_identity(pid, stat_text)


def linux_process_is_zombie(pid: int) -> bool:
    try:
        process_stat = Path(f"/proc/{pid}/stat").read_bytes()
    except OSError:
        return False
    _, delimiter, tail = process_stat.rpartition(b") ")
    fields = tail.split()
    # The leader can be a zombie before the last thread exits. Only a
    # single-threaded zombie is proof that this process can no longer run.
    # fields[17] is proc stat's num_threads (field 20).
    return bool(delimiter) and len(fields) > 17 and fields[0] == b"Z" and fields[17] == b"1"


def linux_proc_shows_all_pids() -> bool:
    try:
        if os.readlink("/proc/self") != str(os.getpid()):
            return False
        mounts = Path("/proc/self/mountinfo").read_bytes().splitlines()
    except OSError:
        return False
    proc_found = False
    for line in mounts:
        mount, _, filesystem = line.partition(b" - ")
        mount_fields = mount.split()
        if len(mount_fields) < 5 or mount_fields[4] != b"/proc":
            continue
        filesystem_fields = filesystem.split()
        if len(filesystem_fields) != 3 or filesystem_fields[0] != b"proc" or any(
            option.startswith(b"hidepid=") and option not in (b"hidepid=0", b"hidepid=off")
            for option in filesystem_fields[2].split(b",")
        ):
            return False
        proc_found = True
    return proc_found


def process_identity(pid: int) -> Optional[ProcessIdentity]:
    """Return a PID-reuse-safe identity for a live process."""
    identity = linux_process_identity(pid)
    if identity is not None or sys.platform != "darwin":
        return identity
    info = darwin_process_info(pid)
    if info is None:
        return None
    _, _, started_seconds, started_microseconds = info
    return pid, started_seconds * 1_000_000 + started_microseconds


def enable_linux_child_subreaper() -> bool:
    """Adopt detached descendants so their ownership remains provable."""
    os.environ.pop(SUBREAPER_IDENTITY_ENV, None)
    if sys.platform != "linux":
        return False
    libc = ctypes.CDLL(None, use_errno=True)
    enabled = ctypes.c_int()
    ctypes.set_errno(0)
    if libc.prctl(PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0) != 0:
        return False
    if libc.prctl(PR_GET_CHILD_SUBREAPER, ctypes.byref(enabled), 0, 0, 0) != 0:
        return False
    identity = process_identity(os.getpid())
    if enabled.value != 1 or identity is None:
        return False
    os.environ[SUBREAPER_IDENTITY_ENV] = f"{identity[0]}:{identity[1]}"
    return True


def active_subreaper_identity() -> Optional[ProcessIdentity]:
    """Return the live supervisor identity that currently contains orphans."""
    raw = os.environ.get(SUBREAPER_IDENTITY_ENV, "")
    try:
        pid_text, started_text = raw.split(":", 1)
        expected = int(pid_text), int(started_text)
    except (TypeError, ValueError):
        return None
    if process_identity(expected[0]) != expected:
        return None
    if sys.platform == "linux" and linux_process_is_zombie(expected[0]):
        return None
    return expected


def preexisting_indeterminate_identities(token: str) -> Optional[frozenset[ProcessIdentity]]:
    """Snapshot protected identities before the supervised child can exist."""
    token_entry = f"{token_env_name(token)}={token}".encode()
    identities: set[ProcessIdentity] = set()
    try:
        process_ids = all_process_ids()
    except (InspectionIndeterminate, OSError):
        return None
    if sys.platform == "linux" and active_subreaper_identity() is not None:
        # Before the supervised child exists, every currently live identity is
        # conclusively a peer: none can have inherited this invocation's new
        # token. Record PID/starttime directly instead of reading environ for
        # thousands of same-UID processes on a shared CI host. If one remains
        # live but cannot be identified, retry/fail closed as before.
        for pid in process_ids:
            identity = process_identity(pid)
            if identity is not None:
                identities.add(identity)
                continue
            try:
                os.kill(pid, 0)
            except (ProcessLookupError, PermissionError):
                continue
            return None
        return frozenset(identities)
    darwin_buffer = (
        ctypes.create_string_buffer(darwin_procargs_capacity())
        if sys.platform == "darwin"
        else None
    )
    for pid in process_ids:
        if process_matches_effective_uid(pid) is False:
            # Another user's process cannot carry our token, but it can be the
            # ancestor of a concurrent same-UID peer: a new SSH login's
            # unreadable sshd-session descends from the root sshd listener,
            # which is also the gate's own ancestor when it was launched over
            # SSH (CORE-1564). Recording it lets that lineage prove the peer.
            # Real descendants still reach the supervised session first.
            identity = process_identity(pid)
            if identity is not None:
                identities.add(identity)
            continue
        try:
            os.getsid(pid)
        except (FileNotFoundError, ProcessLookupError):
            continue
        except PermissionError:
            identity = process_identity(pid)
            if identity is None:
                return None
            identities.add(identity)
            continue
        token_match = process_has_token(pid, token_entry, darwin_buffer)
        if token_match is None or token_match is PROCARGS_TRANSIENT:
            identity = process_identity(pid)
            if identity is None:
                return None
            identities.add(identity)
        else:
            identity = process_identity(pid)
            if identity is not None:
                identities.add(identity)
    return frozenset(identities)


def descends_from_protected_process(
    pid: int,
    session_id: int,
    protected: frozenset[ProcessIdentity],
) -> Optional[bool]:
    """Classify an unreadable process without mistaking concurrent peers for ours.

    A candidate whose ancestry reaches the supervised session remains
    indeterminate and therefore fail-closed. A candidate whose ancestry first
    reaches a process that existed before our child is a concurrent peer and
    cannot have inherited this invocation's new token. Reparented candidates
    remain indeterminate because their lineage can no longer prove either case.
    """
    current = pid
    subreaper = active_subreaper_identity()
    seen: set[int] = set()
    # Another user's protected ancestor proves a peer only through a new
    # process of another user between it and the candidate, such as a new SSH
    # login's root sshd-session (CORE-1564). Without that hop the candidate may
    # be our own leak reparented to a pre-existing subreaper (WSL's /init).
    crossed_new_foreign = False
    while current > 1 and current not in seen:
        seen.add(current)
        parent = process_parent_id(current)
        if parent is None:
            return None
        if parent <= 1:
            # While our verified Linux subreaper is alive, an owned orphan
            # cannot reach PID 1: the kernel reparents it to us first. Without
            # that containment guarantee, preserve the old fail-closed answer.
            return True if subreaper is not None else None
        if parent == session_id:
            return False
        identity = process_identity(parent)
        if identity is None:
            return None
        if subreaper is not None and identity == subreaper:
            return False
        uid_match = process_matches_effective_uid(parent)
        if identity in protected:
            if subreaper is not None:
                # A verified live subreaper would have adopted every escaped
                # descendant before it could reach this preexisting process.
                return True
            return True if uid_match is False and crossed_new_foreign else None
        if uid_match is False:
            crossed_new_foreign = True
        current = parent
    return None


def owned_process_ids(
    session_id: Optional[int],
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity] = frozenset(),
    *,
    extra_delays: tuple[float, ...] = (),
    rescans: int = 2,
) -> tuple[list[ProcessIdentity], bool]:
    token_entry = f"{token_env_name(token)}={token}".encode()
    darwin_buffer = (
        ctypes.create_string_buffer(darwin_procargs_capacity())
        if sys.platform == "darwin"
        else None
    )
    found: list[ProcessIdentity] = []
    hidden: dict[int, ProcessIdentity] = {}
    retry: dict[int, ProcessIdentity] = {}
    session_members: dict[int, ProcessIdentity] = {}
    busy_sessions: dict[int, int] = {}
    indeterminate = False
    try:
        process_ids = all_process_ids()
    except (InspectionIndeterminate, OSError):
        return found, True
    for pid in process_ids:
        # Bind every relationship proof below to the exact PID generation that
        # was inspected. A process can exit between getsid/ancestry inspection
        # and signalling; capturing first and revalidating before append keeps
        # a reused PID from turning an old ownership proof into a signal target.
        identity = process_identity(pid)
        sid = None
        if session_id is not None:
            try:
                sid = os.getsid(pid)
            except ProcessLookupError:
                continue
            except PermissionError:
                if process_matches_effective_uid(pid) is not False:
                    indeterminate = True
                continue
            if sid == session_id:
                if sys.platform == "linux" and linux_process_is_zombie(pid):
                    continue
                if identity is None:
                    indeterminate = True
                elif process_identity(pid) != identity:
                    indeterminate = True
                elif identity not in found:
                    found.append(identity)
                continue
        if process_matches_effective_uid(pid) is False:
            continue
        if identity is not None and identity in preexisting_indeterminate:
            # This exact PID/starttime existed before the per-run token was
            # minted, so it cannot belong to this invocation. Check this before
            # environ: shared CI hosts may have thousands of protected peers.
            if sid is not None and sid > 1:
                session_members.setdefault(sid, identity)
            continue
        subreaper = active_subreaper_identity()
        if session_id is not None and subreaper is not None:
            peer = descends_from_protected_process(
                pid, session_id, preexisting_indeterminate
            )
            if peer is True:
                continue
            if peer is False:
                if identity is None:
                    indeterminate = True
                elif process_identity(pid) != identity:
                    indeterminate = True
                elif identity not in found:
                    found.append(identity)
                continue
        token_match = process_has_token(pid, token_entry, darwin_buffer)
        if token_match is True:
            if identity is None:
                indeterminate = True
            elif identity not in found:
                found.append(identity)
            continue
        if token_match is ENVIRONMENT_HIDDEN:
            if identity is not None:
                hidden[pid] = identity
            continue
        if token_match is None or token_match is PROCARGS_TRANSIENT:
            if (
                token_match is PROCARGS_TRANSIENT and sid is not None
                and identity is not None and process_identity(pid) == identity
            ):
                busy_sessions[pid] = sid
            if session_id is not None:
                peer = descends_from_protected_process(
                    pid, session_id, preexisting_indeterminate
                )
                if peer is True:
                    continue
                if peer is False:
                    if identity is None:
                        indeterminate = True
                    elif process_identity(pid) != identity:
                        indeterminate = True
                    elif identity not in found:
                        found.append(identity)
                    continue
            if token_match is PROCARGS_TRANSIENT and identity is not None:
                retry[pid] = identity
            else:
                indeterminate = True

    # KERN_PROCARGS2 can fail with EIO during exec. Retry only unresolved
    # reads, sharing one bounded backoff across the sweep. Never transfer a
    # result across PID generations or discard evidence already collected.
    # Only the final disarm inventory waits longer for a live busy
    # process. Keep signal and quiescence sweeps responsive.
    delays = (0, 0.002, 0.008, 0.025, 0.055)
    retired = False
    for index, delay in enumerate(delays + extra_delays):
        if not retry:
            break
        if index >= len(delays):
            if found or indeterminate:
                break
            # Share one disarm budget across any fresh sweeps.
            extra_delays = extra_delays[1:]
        if delay:
            time.sleep(delay)
        for pid, identity in list(retry.items()):
            match = process_has_token(pid, token_entry, darwin_buffer)
            if match is PROCARGS_TRANSIENT:
                continue
            current = process_identity(pid)
            if current is None and (match is False or match is ENVIRONMENT_HIDDEN):
                # After EIO the process may exit during a negative or
                # redacted read. Missing metadata alone never proves exit.
                if not pid_retired(pid):
                    continue
                # The child starts in a new session. Neither it nor a
                # detached descendant can join a pre-launch peer's session.
                # Without that proof a vanished parent could have left a
                # redacted orphan that a fresh inventory cannot attribute.
                sid = busy_sessions.get(pid)
                member = session_members.get(sid) if sid is not None else None
                try:
                    if member is None or os.getsid(member[0]) != sid or process_identity(member[0]) != member:
                        indeterminate = True
                except OSError:
                    indeterminate = True
                retired = True
            elif match is None or current != identity:
                indeterminate = True
            elif match is True:
                found.append(identity)
            elif match is ENVIRONMENT_HIDDEN:
                hidden[pid] = identity
            del retry[pid]
    if retry:
        indeterminate = True
    for identity in hidden_descendants_of_owned(hidden, found):
        if identity not in found:
            found.append(identity)
    if retired:
        # An exiting process could have forked after enumeration. Require
        # another complete sweep, never clearing other evidence or looping
        # indefinitely on a host with continuous process churn.
        if found or indeterminate or not rescans:
            return found, True
        return owned_process_ids(
            session_id, token, preexisting_indeterminate,
            extra_delays=extra_delays, rescans=rescans - 1,
        )
    return found, indeterminate


def hidden_descendants_of_owned(
    hidden: dict[int, ProcessIdentity], found: list[ProcessIdentity]
) -> list[ProcessIdentity]:
    """Prove environment-hidden processes ours through their live parents.

    Without this, a Darwin platform binary that left the supervised session
    (the gate worker's /bin/bash, its /bin/sleep) is invisible: it carries the
    token, but the kernel will not show it. Its parent chain still proves it
    ours while that chain is intact, so every link above the candidate must be
    another hidden candidate until one is an owned process with the identity
    this sweep recorded. A reparented candidate proves nothing and stays
    unowned, as before (CORE-3962).
    """
    owned = {identity[0]: identity for identity in found}
    proven: list[ProcessIdentity] = []
    for pid, identity in hidden.items():
        current = pid
        seen: set[int] = set()
        while current not in seen:
            seen.add(current)
            parent = process_parent_id(current)
            if parent is None or parent <= 1:
                break
            if parent in owned:
                if process_identity(parent) == owned[parent]:
                    proven.append(identity)
                break
            if parent not in hidden:
                break
            current = parent
    return proven


def linux_zombie_group_snapshot(
    group_id: int,
) -> Optional[frozenset[ProcessIdentity]]:
    """Return a complete, identity-bound zombie-only group inventory.

    ``None`` means a live member was seen or the inventory could not prove
    zombie-only membership. An empty set means the complete inventory saw no
    member; callers must confirm that the process group also disappeared.
    """
    if not linux_proc_shows_all_pids():
        return None
    try:
        process_ids = all_process_ids()
    except (InspectionIndeterminate, OSError):
        return None

    zombies: set[ProcessIdentity] = set()
    for pid in process_ids:
        try:
            matches = os.getpgid(pid) == group_id
        except ProcessLookupError:
            continue
        except OSError:
            return None
        if not matches:
            continue
        # Avoid a /proc stat read for every unrelated system process. Once a
        # preliminary group match is found, bind its identity and repeat the
        # relationship proof so PID reuse cannot turn that shortcut unsafe.
        identity = process_identity(pid)
        try:
            still_matches = os.getpgid(pid) == group_id
        except OSError:
            return None
        if (
            identity is None
            or not still_matches
            or not linux_process_is_zombie(pid)
            or process_identity(pid) != identity
        ):
            return None
        zombies.add(identity)
    return frozenset(zombies)


def group_exists(group_id: int) -> Optional[bool]:
    try:
        os.killpg(group_id, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return None
    return True


def group_alive(group_id: int) -> bool:
    exists = group_exists(group_id)
    if exists is False:
        return False
    if exists is None:
        # EPERM cannot prove that all group members have exited.
        return True
    if sys.platform != "linux":
        return True

    # Linux's zero-signal probe succeeds while a zombie still occupies the
    # group, even if PID 1 will never reap it. A single /proc snapshot is not
    # enough: a leader can fork a child missed by that snapshot and then turn
    # into a zombie. Require the same PID/start-time generations to remain a
    # complete zombie-only inventory for a quiet interval. Membership churn
    # resets the interval, and the overall probe remains bounded.
    snapshot = linux_zombie_group_snapshot(group_id)
    if snapshot is None:
        return True
    if not snapshot:
        return group_exists(group_id) is not False

    started = time.monotonic()
    quiet_since = started
    deadline = started + GROUP_RETIREMENT_MAX_PROBE_SECONDS
    while time.monotonic() < deadline:
        time.sleep(GROUP_RETIREMENT_POLL_SECONDS)
        exists = group_exists(group_id)
        if exists is False:
            return False
        if exists is None:
            return True
        current = linux_zombie_group_snapshot(group_id)
        if current is None:
            return True
        if not current:
            return group_exists(group_id) is not False
        now = time.monotonic()
        if current != snapshot:
            snapshot = current
            quiet_since = now
        elif now - quiet_since >= GROUP_RETIREMENT_QUIET_SECONDS:
            return False
    return True


def pid_retired(pid: int) -> bool:
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return True
    except OSError:
        return False
    return sys.platform == "linux" and linux_process_is_zombie(pid)


def signal_group(group_id: int, sig: signal.Signals) -> None:
    try:
        os.killpg(group_id, sig)
    except ProcessLookupError:
        pass
    except PermissionError:
        # Preserve the unknown/live result for the subsequent group_alive probe.
        pass


def signal_owned(
    session_id: Optional[int],
    token: str,
    sig: signal.Signals,
    preexisting_indeterminate: frozenset[ProcessIdentity] = frozenset(),
) -> None:
    pids, _ = owned_process_ids(session_id, token, preexisting_indeterminate)
    signal_owned_ids(session_id, pids, sig)


def signal_owned_ids(
    _session_id: Optional[int], identities: list[ProcessIdentity], sig: signal.Signals
) -> None:
    if not identities:
        # A numeric session/group ID alone is not PID-reuse safe. Inventory
        # must supply an exact live identity before any process is signalled.
        return
    for identity in identities:
        pid = identity[0]
        if process_identity(pid) != identity:
            continue
        try:
            os.kill(pid, sig)
        except (ProcessLookupError, PermissionError):
            pass


def owned_alive(
    session_id: Optional[int],
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity] = frozenset(),
) -> bool:
    pids, indeterminate = owned_process_ids(
        session_id, token, preexisting_indeterminate
    )
    return bool(pids) or indeterminate or (
        session_id is not None and group_alive(session_id)
    )


def reap_owned(
    session_id: Optional[int],
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity] = frozenset(),
    grace_seconds: float = 1.0,
) -> bool:
    # Each round takes one inventory sweep that both proves liveness and names
    # the signal targets. A sweep is a full process-table scan; repeating it
    # per signal tripled every round's cost and stretched loaded cleanup far
    # past its grace windows.
    def sweep() -> Optional[list[ProcessIdentity]]:
        pids, indeterminate = owned_process_ids(
            session_id, token, preexisting_indeterminate
        )
        if pids or indeterminate or (
            session_id is not None and group_alive(session_id)
        ):
            return pids
        return None

    pids = sweep()
    if pids is None:
        return False
    signal_owned_ids(session_id, pids, signal.SIGTERM)
    signal_owned_ids(session_id, pids, signal.SIGCONT)
    deadline = time.monotonic() + grace_seconds
    while time.monotonic() < deadline:
        pids = sweep()
        if pids is None:
            return True
        signal_owned_ids(session_id, pids, signal.SIGTERM)
        signal_owned_ids(session_id, pids, signal.SIGCONT)
        time.sleep(0.05)
    signal_owned(session_id, token, signal.SIGKILL, preexisting_indeterminate)
    deadline = time.monotonic() + grace_seconds
    while time.monotonic() < deadline:
        pids = sweep()
        if pids is None:
            break
        signal_owned_ids(session_id, pids, signal.SIGKILL)
        time.sleep(0.05)
    return True


def wait_owned_quiescent(
    session_id: int,
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity] = frozenset(),
    grace_seconds: float = 0.15,
    *,
    inspection_grace: float = 0.0,
) -> bool:
    """Require sustained absence so a delayed descendant cannot race disarm."""
    if grace_seconds <= 0:
        return not owned_alive(session_id, token, preexisting_indeterminate)
    deadline = time.monotonic() + grace_seconds * 3
    original_deadline = deadline
    quiet_since: Optional[float] = None
    while time.monotonic() < deadline:
        if inspection_grace:
            # An uncertain sweep resets the entire quiet window. Allow
            # bounded time to prove absence before the parent starts reaping,
            # but never extend the lifetime of a known process or group.
            pids, uncertain = owned_process_ids(session_id, token, preexisting_indeterminate)
            present = bool(pids) or (session_id is not None and group_alive(session_id))
            if present:
                deadline = original_deadline
                inspection_grace = 0.0
            elif uncertain:
                deadline = original_deadline + inspection_grace
            busy = present or uncertain
        else:
            busy = owned_alive(session_id, token, preexisting_indeterminate)
        if busy:
            quiet_since = None
        elif quiet_since is None:
            quiet_since = time.monotonic()
        elif time.monotonic() - quiet_since >= grace_seconds:
            return True
        time.sleep(0.025)
    return False


def quiescence_grace_seconds(env_flag: str) -> float:
    inherited_supervision = any(
        name.startswith(TOKEN_ENV_PREFIX) for name in os.environ
    )
    if env_flag.startswith("ROADMAP_TEST_SHARD_") or inherited_supervision:
        return SHARD_QUIESCENCE_GRACE_SECONDS
    return 0.15


def owned_process_inventory(
    session_id: Optional[int],
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity] = frozenset(),
    *,
    confirmation: bool = False,
) -> list[str]:
    pids, indeterminate = owned_process_ids(
        session_id, token, preexisting_indeterminate,
        extra_delays=DISARM_RETRY_DELAYS if confirmation else (),
    )
    rows: list[str] = []
    for pid, _started in sorted(pids):
        rows.append(process_inventory_row(pid))
    if indeterminate:
        rows.append("? ? ? ? <process inventory indeterminate>")
    if not rows and session_id is not None and group_alive(session_id):
        rows.append(f"{session_id} ? {session_id} {session_id} <group inventory unavailable>")
    return rows


def guardian_main(
    control_fd: int,
    token_fd: int,
    preexisting_indeterminate: frozenset[ProcessIdentity],
) -> int:
    try:
        token = os.read(token_fd, 256).decode("ascii")
    finally:
        os.close(token_fd)
    if not re.fullmatch(r"[0-9a-f]{48}", token):
        print("test process supervisor guardian received an invalid ownership token", file=sys.stderr)
        return 70
    run_id = hashlib.sha256(token.encode()).hexdigest()[:16]
    try:
        control = b""
        while True:
            chunk = os.read(control_fd, 64)
            if not chunk:
                break
            control += chunk
    finally:
        os.close(control_fd)
    lines = control.splitlines()
    session_line = lines[0] if lines and lines[0].isdigit() else b""
    session_id = int(session_line) if session_line.isdigit() else None
    disarmed = (
        lines == [b"D"]
        or (
            len(lines) == 2
            and session_id is not None
            and lines[1] == b"D"
        )
    )
    if disarmed and wait_owned_quiescent(
        session_id, token, preexisting_indeterminate
    ):
        return 0
    reported = False
    disarm_inventory = (
        owned_process_inventory(
            session_id, token, preexisting_indeterminate, confirmation=True
        )
        if disarmed
        else []
    )
    # The first quiescence window can end on a transient process-table result.
    # A second complete empty snapshot proves there is nothing to reap. Concrete
    # or indeterminate inventory still enters the fail-closed rejection path.
    if disarmed and not disarm_inventory:
        return 0
    orphan_indeterminate_since: Optional[float] = None
    while True:
        reap_owned(session_id, token, preexisting_indeterminate, grace_seconds=0.1)
        if not owned_alive(session_id, token, preexisting_indeterminate):
            if disarmed:
                print(
                    "test process supervisor guardian rejected disarm with owned processes:\n"
                    "PID PPID PGID SID COMMAND\n"
                    + "\n".join(disarm_inventory),
                    file=sys.stderr,
                )
                return 1
            return 0
        pids, indeterminate = owned_process_ids(
            session_id, token, preexisting_indeterminate
        )
        if disarmed or pids or not indeterminate or (
            session_id is not None and group_alive(session_id)
        ):
            orphan_indeterminate_since = None
        elif orphan_indeterminate_since is None:
            orphan_indeterminate_since = time.monotonic()
        elif (
            time.monotonic() - orphan_indeterminate_since
            >= ORPHAN_INDETERMINATE_GRACE_SECONDS
        ):
            print(
                "test process supervisor orphan guardian could not resolve "
                f"indeterminate inventory; exiting failed (run_id={run_id})",
                file=sys.stderr,
            )
            return 1
        if not reported:
            print(
                "test process supervisor guardian could not prove descendant "
                f"retirement; retrying fail closed (run_id={run_id}):\n"
                "PID PPID PGID SID COMMAND\n"
                + "\n".join(
                    owned_process_inventory(
                        session_id, token, preexisting_indeterminate
                    )
                ),
                file=sys.stderr,
            )
            reported = True
        time.sleep(0.05)


class GuardianProcess:
    """Minimal subprocess-compatible handle for the forked guardian."""

    def __init__(self, pid: int) -> None:
        self.pid = pid
        self.returncode: Optional[int] = None

    def wait(self, timeout: Optional[float] = None) -> int:
        if self.returncode is not None:
            return self.returncode
        deadline = None if timeout is None else time.monotonic() + timeout
        while True:
            try:
                waited_pid, status = os.waitpid(self.pid, os.WNOHANG)
            except ChildProcessError:
                if self.returncode is None:
                    self.returncode = 0
                return self.returncode
            if waited_pid == self.pid:
                self.returncode = os.waitstatus_to_exitcode(status)
                return self.returncode
            if deadline is not None and time.monotonic() >= deadline:
                raise subprocess.TimeoutExpired("guardian", timeout)
            time.sleep(0.01)

    def terminate(self) -> None:
        try:
            os.kill(self.pid, signal.SIGTERM)
        except ProcessLookupError:
            pass

    def kill(self) -> None:
        try:
            os.kill(self.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass


def start_guardian(
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity],
    inherited_fds: tuple[int, ...] = (),
) -> tuple[GuardianProcess, int]:
    read_fd, write_fd = os.pipe()
    token_read_fd, token_write_fd = os.pipe()
    exec_read_fd, exec_write_fd = os.pipe()
    protected = ",".join(
        f"{pid}:{started}" for pid, started in preexisting_indeterminate
    )
    guardian_env = os.environ.copy()
    guardian_env.pop(token_env_name(token), None)
    guardian_env.pop(CAPACITY_LOCK_FD, None)
    try:
        guardian_pid = os.fork()
    except BaseException:
        os.close(read_fd)
        os.close(write_fd)
        os.close(token_read_fd)
        os.close(token_write_fd)
        os.close(exec_read_fd)
        os.close(exec_write_fd)
        raise
    if guardian_pid == 0:
        try:
            os.close(write_fd)
            os.close(token_write_fd)
            os.close(exec_read_fd)
            for inherited_fd in inherited_fds:
                os.close(inherited_fd)
            os.set_inheritable(read_fd, True)
            os.set_inheritable(token_read_fd, True)
            os.setsid()
            os.execve(
                sys.executable,
                [
                    sys.executable,
                    str(Path(__file__).resolve()),
                    "--guardian",
                    str(read_fd),
                    str(token_read_fd),
                    protected,
                ],
                guardian_env,
            )
        except BaseException as error:
            try:
                os.write(exec_write_fd, repr(error).encode(errors="replace"))
            except OSError:
                pass
            os._exit(70)
    os.close(read_fd)
    os.close(token_read_fd)
    try:
        os.write(token_write_fd, token.encode("ascii"))
    finally:
        os.close(token_write_fd)
    os.close(exec_write_fd)
    exec_error = os.read(exec_read_fd, 4096)
    os.close(exec_read_fd)
    if exec_error:
        os.close(write_fd)
        os.waitpid(guardian_pid, 0)
        detail = exec_error.decode(errors="replace")
        raise OSError(f"cannot start process guardian: {detail}")
    return GuardianProcess(guardian_pid), write_fd


def stop_guardian(
    guardian: GuardianProcess,
    control_fd: int,
    session_id: Optional[int],
    token: str,
    preexisting_indeterminate: frozenset[ProcessIdentity],
) -> bool:
    disarmed = True
    try:
        os.write(control_fd, b"D\n")
    except OSError:
        disarmed = False
    finally:
        os.close(control_fd)
    try:
        # Don't race the guardian's final Darwin process-table confirmation.
        extra = sum(DISARM_RETRY_DELAYS) if sys.platform == "darwin" else 0
        guardian.wait(timeout=1.0 + extra)
    except subprocess.TimeoutExpired:
        reap_owned(
            session_id,
            token,
            preexisting_indeterminate,
            grace_seconds=0.1,
        )
        if owned_alive(session_id, token, preexisting_indeterminate):
            # The guardian is the last independent containment boundary after
            # this supervisor exits. Never retire it while ownership remains
            # live or indeterminate.
            return False
        # A shared host can make the guardian's sustained-empty proof take
        # longer than the fast-path second. The parent independently proved
        # quiescence above, so give the authenticated disarm time to finish;
        # a timeout is not itself a failed disarm.
        try:
            guardian.wait(timeout=3.0)
        except subprocess.TimeoutExpired:
            guardian.terminate()
            try:
                guardian.wait(timeout=0.1)
            except subprocess.TimeoutExpired:
                guardian.kill()
                guardian.wait()
    return disarmed and guardian.returncode == 0


def supervised_child(control_fd: int) -> int:
    """Arm the guardian before allowing the requested command to exec."""
    command = sys.argv[3:]
    try:
        os.write(control_fd, f"{os.getpid()}\n".encode())
    finally:
        os.close(control_fd)
    os.execvpe(command[0], command, os.environ)
    return 70


def process_inventory_row(pid: int) -> str:
    ppid: int | str = "?"
    pgid: int | str = "?"
    session_id: int | str = "?"
    command = "<command unavailable>"
    if Path("/proc").is_dir():
        try:
            stat_text = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8")
            delimiter = stat_text.rfind(") ")
            fields = stat_text[delimiter + 2 :].split()
            ppid, pgid, session_id = map(int, fields[1:4])
            raw_command = Path(f"/proc/{pid}/cmdline").read_bytes().rstrip(b"\0")
            command = raw_command.replace(b"\0", b" ").decode(errors="replace")
        except (FileNotFoundError, ProcessLookupError, OSError, ValueError):
            pass
    elif sys.platform == "darwin":
        bsd_info = darwin_process_ids(pid)
        if bsd_info is not None:
            ppid, pgid = bsd_info
        path = ctypes.create_string_buffer(4096)
        found = darwin_libproc().proc_pidpath(pid, path, ctypes.sizeof(path))
        if found > 0:
            command = path.value.decode(errors="replace")
    try:
        pgid = os.getpgid(pid)
        session_id = os.getsid(pid)
    except (ProcessLookupError, PermissionError):
        pass
    return f"{pid} {ppid} {pgid} {session_id} {command}"


def darwin_process_info(pid: int) -> Optional[tuple[int, int, int, int]]:
    info = ctypes.create_string_buffer(256)
    found = darwin_libproc().proc_pidinfo(
        pid, 3, 0, info, ctypes.sizeof(info)  # PROC_PIDTBSDINFO
    )
    if found < 136:
        return None
    ppid = struct.unpack_from("=I", info.raw, 16)[0]
    pgid = struct.unpack_from("=I", info.raw, 96)[0]
    started_seconds = struct.unpack_from("=Q", info.raw, 120)[0]
    started_microseconds = struct.unpack_from("=Q", info.raw, 128)[0]
    return ppid, pgid, started_seconds, started_microseconds


def darwin_process_ids(pid: int) -> Optional[tuple[int, int]]:
    info = darwin_process_info(pid)
    return None if info is None else info[:2]


def process_parent_id(pid: int) -> Optional[int]:
    if Path("/proc").is_dir():
        try:
            stat_text = Path(f"/proc/{pid}/stat").read_text(encoding="utf-8")
            delimiter = stat_text.rfind(") ")
            return int(stat_text[delimiter + 2 :].split()[1])
        except (FileNotFoundError, ProcessLookupError, OSError, ValueError, IndexError):
            return None
    if sys.platform == "darwin":
        info = darwin_process_info(pid)
        return None if info is None else info[0]
    return None


def reap_adopted_children(excluded_pids: frozenset[int] = frozenset()) -> None:
    """Reap exited children adopted by this Linux subreaper."""
    if active_subreaper_identity() is None:
        return
    try:
        process_ids = all_process_ids()
    except (InspectionIndeterminate, OSError):
        return
    for pid in process_ids:
        if pid in excluded_pids or process_parent_id(pid) != os.getpid():
            continue
        try:
            os.waitpid(pid, os.WNOHANG)
        except (ChildProcessError, ProcessLookupError):
            pass


def reap_exited_adopted_children(excluded_pids: frozenset[int]) -> None:
    """Reap orphans this Linux subreaper adopted that have already exited.

    Runs while the supervised command is still alive: an unreaped adopted
    zombie keeps its process group signalable, so a supervised coordinator
    waiting for a cancelled worker's group to empty would wait forever
    (CORE-3940). Peeks with WNOWAIT so the supervised child's and guardian's
    exit statuses stay with their own waiters.
    """
    if active_subreaper_identity() is None:
        return
    while True:
        try:
            exited = os.waitid(
                os.P_ALL, 0, os.WEXITED | os.WNOHANG | os.WNOWAIT
            )
        except ChildProcessError:
            return
        if exited is None or exited.si_pid in excluded_pids:
            return
        try:
            os.waitpid(exited.si_pid, os.WNOHANG)
        except ChildProcessError:
            return


def process_group_id(pid: int) -> Optional[int]:
    try:
        return os.getpgid(pid)
    except (ProcessLookupError, PermissionError):
        if sys.platform == "darwin":
            ids = darwin_process_ids(pid)
            return None if ids is None else ids[1]
        return None


def print_group_inventory(group_id: int) -> int:
    try:
        process_ids = all_process_ids()
    except (InspectionIndeterminate, OSError):
        print("PID PPID PGID SID COMMAND\n? ? ? ? <process inventory indeterminate>")
        return 1
    print("PID PPID PGID SID COMMAND")
    found = False
    for pid in process_ids:
        if process_group_id(pid) == group_id:
            print(process_inventory_row(pid))
            found = True
    if not found and group_alive(group_id):
        print(f"? ? {group_id} ? <live group inventory unavailable>")
    return 0


def owned_supervisor_main(identity_path: str, cleanup_seconds: float, args: list[str]) -> int:
    """Own one supervisor child until every possible signal has completed.

    The shell controls this owner through stdin, never through a numeric PID.
    Python remains the child's sole waiter, so ``Popen`` serializes poll,
    signal, kill, and reap on Linux and Darwin without a PID-reuse window.
    """
    try:
        identity_delay = float(
            os.environ.pop(
                "BEAMFALL_PROCESS_SUPERVISOR_OWNER_IDENTITY_DELAY_SECONDS", "0"
            )
        )
    except ValueError:
        return 2
    if identity_delay < 0:
        return 2
    requested_signal = 0

    def request_cleanup(signum: int, _frame: object) -> None:
        nonlocal requested_signal
        requested_signal = signum

    for caught in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(caught, request_cleanup)
    if requested_signal:
        return 128 + requested_signal

    capacity_fd = inherited_capacity_fd()
    inherited_fds = () if capacity_fd is None else (capacity_fd,)
    child_env = os.environ.copy()
    if capacity_fd is None:
        child_env.pop(CAPACITY_LOCK_FD, None)
    child = subprocess.Popen(
        [sys.executable, str(Path(__file__).resolve()), *args],
        env=child_env,
        stdin=subprocess.DEVNULL,
        pass_fds=inherited_fds,
    )
    identity = process_identity(child.pid)
    if identity is None:
        child.kill()
        child.wait()
        return 1
    if identity_delay:
        time.sleep(identity_delay)
    try:
        Path(identity_path).write_text(
            f"{identity[0]}:{identity[1]}\n", encoding="ascii"
        )
    except OSError:
        child.kill()
        child.wait()
        return 1

    while child.poll() is None and not requested_signal:
        try:
            readable, _, _ = select.select([sys.stdin.buffer], [], [], 0.05)
        except InterruptedError:
            continue
        if not readable:
            continue
        control = os.read(sys.stdin.fileno(), 64)
        if not control or b"T" in control:
            requested_signal = signal.SIGTERM
            break

    if requested_signal and child.poll() is None:
        child.send_signal(signal.SIGTERM)
        try:
            child.wait(timeout=cleanup_seconds)
        except subprocess.TimeoutExpired:
            child.kill()
            child.wait()
    elif child.returncode is None:
        child.wait()

    return_code = child.returncode or 0
    return 128 - return_code if return_code < 0 else return_code


def main() -> int:
    if sys.argv[1:2] == ["--owned-supervisor"]:
        if len(sys.argv) < 6:
            return 2
        try:
            cleanup_seconds = float(sys.argv[3])
        except ValueError:
            return 2
        if cleanup_seconds <= 0:
            return 2
        return owned_supervisor_main(sys.argv[2], cleanup_seconds, sys.argv[4:])
    if sys.argv[1:2] == ["--supervised-child"]:
        if len(sys.argv) < 4:
            return 2
        return supervised_child(int(sys.argv[2]))
    if sys.argv[1:2] == ["--guardian"]:
        if len(sys.argv) != 5:
            return 2
        for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
            signal.signal(sig, signal.SIG_IGN)
        protected = frozenset(
            (int(pid), int(started))
            for item in sys.argv[4].split(",")
            if item
            for pid, started in [item.split(":", 1)]
        )
        own_identity = process_identity(os.getpid())
        if own_identity is not None:
            protected = protected | frozenset({own_identity})
        return guardian_main(int(sys.argv[2]), int(sys.argv[3]), protected)
    if sys.argv[1:2] == ["--inventory-group"]:
        if len(sys.argv) != 3:
            print(f"usage: {sys.argv[0]} --inventory-group PGID", file=sys.stderr)
            return 2
        return print_group_inventory(int(sys.argv[2]))
    if sys.argv[1:2] in (["--pid-retired"], ["--group-retired"]):
        try:
            target = int(sys.argv[2]) if len(sys.argv) == 3 else 0
        except ValueError:
            target = 0
        if target <= 0:
            print(f"usage: {sys.argv[0]} {sys.argv[1]} ID", file=sys.stderr)
            return 2
        retired = pid_retired(target) if sys.argv[1] == "--pid-retired" else not group_alive(target)
        return 0 if retired else 1
    if len(sys.argv) < 3:
        print(f"usage: {sys.argv[0]} ENV_FLAG COMMAND [ARG ...]", file=sys.stderr)
        return 2
    env_flag, command = sys.argv[1], sys.argv[2:]
    quiescence_grace = quiescence_grace_seconds(env_flag)
    token = secrets.token_hex(24)
    env = supervised_environment(env_flag, token)
    timeout_seconds = 0.0
    timeout_marker = os.environ.get(TIMEOUT_MARKER_ENV, "")
    session_file = os.environ.get(SESSION_FILE_ENV, "")
    raw_session_delay = os.environ.get(SESSION_FILE_DELAY_ENV, "")
    session_file_delay = 0.0
    if raw_session_delay:
        try:
            session_file_delay = float(raw_session_delay)
        except ValueError:
            print(f"{SESSION_FILE_DELAY_ENV} must be numeric", file=sys.stderr)
            return 2
        if not math.isfinite(session_file_delay) or session_file_delay < 0:
            print(f"{SESSION_FILE_DELAY_ENV} must be non-negative", file=sys.stderr)
            return 2
    raw_timeout = os.environ.get(TIMEOUT_SECONDS_ENV, "")
    if raw_timeout:
        try:
            timeout_seconds = float(raw_timeout)
        except ValueError:
            print(f"{TIMEOUT_SECONDS_ENV} must be numeric", file=sys.stderr)
            return 2
        if not math.isfinite(timeout_seconds) or timeout_seconds <= 0:
            print(f"{TIMEOUT_SECONDS_ENV} must be positive", file=sys.stderr)
            return 2
    # A nested supervisor must establish its own timeout explicitly.
    env.pop(TIMEOUT_SECONDS_ENV, None)
    env.pop(TIMEOUT_MARKER_ENV, None)
    env.pop(SESSION_FILE_ENV, None)
    env.pop(SESSION_FILE_DELAY_ENV, None)
    # The supervised command receives the pre-subreaper environment above;
    # nested supervisors establish their own containment identity.
    enable_linux_child_subreaper()
    preexisting_indeterminate = None
    # A just-reaped Darwin process can remain briefly enumerable while its
    # identity/argv image is already unavailable. Retry that indeterminate
    # snapshot; persistent inspection failure still refuses launch.
    for _ in range(20):
        preexisting_indeterminate = preexisting_indeterminate_identities(token)
        if preexisting_indeterminate is not None:
            break
        time.sleep(0.025)
    if preexisting_indeterminate is None:
        print("test process supervisor cannot establish pre-launch process inventory", file=sys.stderr)
        return 1
    try:
        signal_grace = float(os.environ.get(SIGNAL_GRACE_ENV, "1"))
    except ValueError:
        print(f"{SIGNAL_GRACE_ENV} must be numeric", file=sys.stderr)
        return 2
    if signal_grace < 0:
        print(f"{SIGNAL_GRACE_ENV} must be non-negative", file=sys.stderr)
        return 2
    capacity_fd = inherited_capacity_fd()
    inherited_fds = () if capacity_fd is None else (capacity_fd,)
    if capacity_fd is None:
        env.pop(CAPACITY_LOCK_FD, None)
    guardian, guardian_control_fd = start_guardian(
        token, preexisting_indeterminate, inherited_fds
    )
    guardian_identity = process_identity(guardian.pid)
    if guardian_identity is None:
        stop_guardian(
            guardian,
            guardian_control_fd,
            None,
            token,
            preexisting_indeterminate,
        )
        print("test process supervisor cannot identify its guardian", file=sys.stderr)
        return 1
    runtime_protected = preexisting_indeterminate | frozenset({guardian_identity})
    # CORE-4609: the child can publish a generation before Popen returns.
    # Catch cancellation before spawning, without blocking signals in the
    # child or signalling a numeric PID before we know its session.
    session_id: Optional[int] = None
    pending_signals: list[int] = []
    forwarded_signal = 0
    forwarded_at = 0.0

    def forward(signum: int, _frame: object) -> None:
        nonlocal forwarded_signal, forwarded_at
        if session_id is None:
            pending_signals.append(signum)
            return
        forwarded_signal = signum
        if not forwarded_at:
            forwarded_at = time.monotonic()
        signal_owned(
            session_id, token, signal.Signals(signum), runtime_protected
        )

    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, forward)

    try:
        child = subprocess.Popen(
            [
                sys.executable,
                str(Path(__file__).resolve()),
                "--supervised-child",
                str(guardian_control_fd),
                *command,
            ],
            env=env,
            pass_fds=(guardian_control_fd, *inherited_fds),
            start_new_session=True,
        )
    except BaseException:
        stop_guardian(
            guardian,
            guardian_control_fd,
            None,
            token,
            runtime_protected,
        )
        raise
    session_id = child.pid
    for signum in pending_signals:
        forward(signum, None)
    if session_file:
        if session_file_delay:
            time.sleep(session_file_delay)
        try:
            Path(session_file).write_text(f"{session_id}\n", encoding="ascii")
        except OSError as error:
            child.kill()
            child.wait()
            stop_guardian(
                guardian,
                guardian_control_fd,
                session_id,
                token,
                runtime_protected,
            )
            print(
                f"test process supervisor cannot write session file: {error}",
                file=sys.stderr,
            )
            return 1
    escalated = False
    timed_out = False
    timeout_deadline = (
        time.monotonic() + timeout_seconds if timeout_seconds else 0.0
    )

    try:
        startup_barrier = os.environ.get(
            "BEAMFALL_PROCESS_SUPERVISOR_STARTUP_BARRIER"
        )
        if startup_barrier:
            ready = Path(f"{startup_barrier}.ready")
            proceed = Path(f"{startup_barrier}.go")
            fail = Path(f"{startup_barrier}.fail")
            ready.write_text(f"{child.pid}\n", encoding="utf-8")
            while (
                not proceed.exists()
                and not fail.exists()
                and not forwarded_signal
                and child.poll() is None
            ):
                time.sleep(0.01)
            if fail.exists():
                raise RuntimeError(
                    "forced process-supervisor startup-barrier failure"
                )
        while True:
            return_code = child.poll()
            if return_code is not None:
                break
            if timeout_deadline and time.monotonic() >= timeout_deadline and not timed_out:
                timed_out = True
                forwarded_at = time.monotonic()
                if timeout_marker:
                    try:
                        Path(timeout_marker).touch()
                    except OSError as error:
                        print(
                            f"test process supervisor cannot write timeout marker: {error}",
                            file=sys.stderr,
                        )
                signal_owned(
                    session_id, token, signal.SIGTERM, runtime_protected
                )
            if forwarded_at and time.monotonic() - forwarded_at >= signal_grace:
                escalated = True
                signal_owned(
                    session_id, token, signal.SIGKILL, runtime_protected
                )
            reap_exited_adopted_children(frozenset({child.pid, guardian.pid}))
            time.sleep(0.05)
    finally:
        reap_adopted_children(frozenset({guardian.pid}))
        # A successful shell may have joined its children while the kernel is
        # still retiring their process-group entries. Give that clean path a
        # short bounded drain; cancellation still starts containment at once.
        cleanly_drained = (
            not forwarded_signal
            and wait_owned_quiescent(
                session_id,
                token,
                runtime_protected,
                grace_seconds=quiescence_grace,
                inspection_grace=sum(DISARM_RETRY_DELAYS) if sys.platform == "darwin" else 0.0,
            )
        )
        cleanup_inventory = (
            []
            if cleanly_drained
            else owned_process_inventory(
                session_id, token, runtime_protected
            )
        )
        leaked = (
            False
            if cleanly_drained
            else reap_owned(session_id, token, runtime_protected)
        )
        reap_adopted_children(frozenset({guardian.pid}))
        guardian_stopped = stop_guardian(
            guardian,
            guardian_control_fd,
            session_id,
            token,
            runtime_protected,
        )

    if return_code < 0:
        return_code = 128 - return_code
    if timed_out:
        return_code = 124
    if forwarded_signal and (return_code == 0 or escalated):
        return_code = 128 + forwarded_signal
    if leaked and return_code == 0:
        print("test process supervisor reaped residual processes", file=sys.stderr)
        return_code = 1
    if not guardian_stopped and return_code == 0:
        print(
            f"test process supervisor guardian failed (exit={guardian.returncode})",
            file=sys.stderr,
        )
        return_code = 1
    if cleanup_inventory:
        print(
            "test process supervisor cleanup inventory:\n"
            "PID PPID PGID SID COMMAND\n"
            + "\n".join(cleanup_inventory),
            file=sys.stderr,
        )
    return return_code


if __name__ == "__main__":
    raise SystemExit(main())
