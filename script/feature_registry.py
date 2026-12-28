"""Shared metadata, ticket grammar, and atomic publication for features.yaml writers (ADR-0237)."""
import contextlib
import fcntl
import os
import pathlib
import re
import tempfile


FEATURE_ID = re.compile(r"\A  - id:[ \t]+([a-z0-9]+(?:-[a-z0-9]+)*)(?:[ \t]+#.*)?[ \t]*\Z")
# ASCII digits only, matching cmd/featurecheck's `ticketRE = ^[A-Z][A-Z0-9]*-[0-9]+$`.
SHORT_TICKET_ID_RE = re.compile(r"\A[A-Z][A-Z0-9]*-[0-9]+\Z")
FULL_TICKET_ID_RE = re.compile(r"\Aticket:[a-z0-9_-]+:[a-z0-9_-]+:([A-Z][A-Z0-9]*-[0-9]+)\Z")
# Delimiter guards prevent partial matches inside invalid or suffixed tokens in prose.
_TOKEN_BEFORE = r"(?<![^ \t\r\n\"'()\[\]{},;`])"
_TOKEN_AFTER = r"(?![^ \t\r\n\"'()\[\]{},;`.!?]|\.(?=[^ \t\r\n\"'()\[\]{},;`]))"
FULL_TICKET_ID_TOKEN_RE = re.compile(
    _TOKEN_BEFORE + r"ticket:[a-z0-9_-]+:[a-z0-9_-]+:[A-Z][A-Z0-9]*-[0-9]+" + _TOKEN_AFTER
)
BARE_TICKET_ID_TOKEN_RE = re.compile(
    _TOKEN_BEFORE + r"[A-Z][A-Z0-9]*-[0-9]{3,}" + _TOKEN_AFTER
)

def short_id(ticket_id):
    """Return the validated short ticket ID from a short or full Corvint ticket ID."""
    if not isinstance(ticket_id, str):
        raise ValueError(f"not a ticket id: {ticket_id!r}")
    if SHORT_TICKET_ID_RE.fullmatch(ticket_id):
        return ticket_id
    match = FULL_TICKET_ID_RE.fullmatch(ticket_id)
    if match:
        return match.group(1)
    raise ValueError(f"not a ticket id: {ticket_id!r}")


def _iter_json_strings(value):
    if isinstance(value, str):
        yield value
    elif isinstance(value, dict):
        for entry in value.values():
            yield from _iter_json_strings(entry)
    elif isinstance(value, (list, tuple)):
        for entry in value:
            yield from _iter_json_strings(entry)


def extract_ticket_id(item):
    """Return an explicit ticketId from a Corvint item, or an exact full-ID string leaf."""
    if not isinstance(item, dict):
        return None
    ticket_id = item.get("ticketId")
    if ticket_id is None and isinstance(item.get("ticket"), dict):
        ticket_id = item["ticket"].get("ticketId")
    if ticket_id is not None:
        return ticket_id
    return next((s for s in _iter_json_strings(item) if FULL_TICKET_ID_RE.fullmatch(s)), None)


def duplicate_matches(result):
    """Ticket ids a DUPLICATE_ID refusal names without partial matches on invalid tokens."""
    if not isinstance(result, dict):
        return []
    full_ids = set()
    for key, value in result.items():
        if key == "warnings":
            continue
        for s in _iter_json_strings(value):
            if FULL_TICKET_ID_RE.fullmatch(s):
                full_ids.add(s)
    bare_ids = set()
    for warning in result.get("warnings") or []:
        if not isinstance(warning, str):
            continue
        full_ids.update(FULL_TICKET_ID_TOKEN_RE.findall(warning))
        bare_ids.update(BARE_TICKET_ID_TOKEN_RE.findall(warning))
    full_short_ids = {short_id(fid) for fid in full_ids}
    return sorted(full_ids | (bare_ids - full_short_ids))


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


@contextlib.contextmanager
def registry_lock(path):
    """Hold one exclusive lock on the registry's parent directory. Do not nest."""
    fd = os.open(pathlib.Path(path).parent, os.O_RDONLY)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX)
        yield
    finally:
        os.close(fd)


def publish_registry(path, expected, updated, after_publish=None):
    """Atomically replace the registry if it still equals `expected`.

    The lock is held through `after_publish()` (if given), whose result is returned.
    """
    path = pathlib.Path(path)
    with registry_lock(path):
        if path.read_text() != expected:
            raise RuntimeError("feature registry changed during update; rerun with the same arguments")
        with tempfile.TemporaryDirectory(dir=path.parent) as directory:
            staged = pathlib.Path(directory) / path.name
            staged.write_text(updated)
            staged.chmod(path.stat().st_mode)
            staged.replace(path)
        return after_publish() if after_publish else None
