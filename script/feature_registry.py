"""Shared metadata and atomic publication for both features.yaml writers (ADR-0237)."""
import fcntl
import os
import pathlib
import re
import tempfile


FEATURE_ID = re.compile(r"^  - id:[ \t]+([a-z0-9]+(?:-[a-z0-9]+)*)(?:[ \t]+#.*)?[ \t]*$")


def parse_registry_meta(text):
    """Accept the same one-line, bare-name lists as featurecheck."""
    lists = {}
    ids = set()
    for line in text.splitlines():
        stripped = line.lstrip()
        if not stripped or stripped.startswith("#"):
            continue
        # Only canonical keys and one feature per list item are supported. Skipping
        # another YAML spelling could silently drop parity or duplicate-ID checks.
        if stripped.startswith("-"):
            match = FEATURE_ID.fullmatch(line)
            if not match:
                raise ValueError(f"invalid feature id declaration: {line}")
            if match[1] in ids:
                raise ValueError(f"duplicate feature id {match[1]!r}")
            ids.add(match[1])
            continue
        key = re.match(r"^\s*(targets|fullParity)\s*:", line)
        if not key:
            if stripped.startswith(('"', "'")) or (
                stripped == line and not re.fullmatch(r"schemaVersion:.*|features:(?:[ \t]+#.*)?[ \t]*", line)
            ):
                raise ValueError(f"unsupported registry declaration: {line}")
            continue
        name = key[1]
        match = re.fullmatch(name + r":[ \t]+\[([^\]]*)\](?:[ \t]+#.*)?[ \t]*", line)
        if not match or name in lists:
            raise ValueError(f"invalid or repeated {name} declaration: {line}")
        values = [v.strip() for v in match[1].split(",")] if match[1].strip() else []
        if len(values) != len(set(values)) or any(not re.fullmatch("[a-z0-9]+", v) for v in values):
            raise ValueError(f"invalid or duplicate name in {name}")
        lists[name] = values
    targets = lists.get("targets")
    if not targets:
        raise ValueError("testing/features.yaml is missing top-level targets: [...]")
    parity = lists.get("fullParity", [])
    if not set(parity) <= set(targets) - {"server"}:
        raise ValueError("fullParity may only contain surfaces in targets")
    return targets, parity, ids


def replace_registry(path, expected, updated):
    """Refuse stale input and publish atomically under a stable parent lock."""
    with tempfile.TemporaryDirectory(dir=path.parent) as directory:
        staged = pathlib.Path(directory) / path.name
        staged.write_text(updated)
        staged.chmod(path.stat().st_mode)
        directory_fd = os.open(path.parent, os.O_RDONLY)
        try:
            fcntl.flock(directory_fd, fcntl.LOCK_EX)
            if path.read_text() != expected:
                raise RuntimeError("feature registry changed during update; rerun with the same arguments")
            staged.replace(path)
        finally:
            os.close(directory_fd)
