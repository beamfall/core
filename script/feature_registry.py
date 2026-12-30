"""Shared metadata, ticket grammar, and atomic publication for features.yaml writers (ADR-0237)."""
import contextlib
import fcntl
import os
import pathlib
import re
import tempfile


SERVER_TARGET = "server"
DECISION_ORDER = ("unsupported", "tickets", "release", "distributions")
_BLOCK_HEADER = re.compile(r"(unsupported|tickets|release|distributions):((?:[ \t]+#.*)?[ \t]*|.*)\Z")
_TICKET_ENTRY = re.compile(r"      ([a-z0-9]+):[ \t]+\S.*\Z")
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


_SCAN_JOBS_RE = re.compile(r"^var scanJobs = \[\]scanJob\{\n(.*?)^\}$", re.S | re.M)
_SCAN_TARGETS_RE = re.compile(r"\btargets:\s*\[\]string\{([^}]*)\}")


def scanner_targets(go_source):
    """Return the target names featurecheck's scanJobs credit, read from its source."""
    block = _SCAN_JOBS_RE.search(go_source)
    found = set()
    if block:
        for names in _SCAN_TARGETS_RE.findall(block[1]):
            found.update(re.findall(r'"([a-z0-9]+)"', names))
    if not found:
        raise ValueError("cannot read featurecheck scanner targets")
    return found


def check_scanner_targets(targets, source):
    """Fail like featurecheck when registry targets differ from its scanner targets.

    featurecheck rejects the mismatch only after a writer may have created
    tickets or edited the registry, so the writers check it up front.
    """
    try:
        scanner = scanner_targets(pathlib.Path(source).read_text(encoding="utf-8"))
    except OSError as exc:
        raise ValueError(f"cannot read featurecheck scanner targets: {exc.strerror or exc}") from exc
    registry = set(targets)
    missing, unknown = sorted(scanner - registry), sorted(registry - scanner)
    if missing or unknown:
        raise ValueError(
            "registry targets do not match scanner targets "
            f"(missing: {', '.join(missing)}; unknown: {', '.join(unknown)})"
        )


# featurecheck splits only on LF and drops one trailing CR, so these Python
# splitlines() separators inside a line make it reject what Python would split.
_SPLITLINES_ONLY = re.compile("[\r\x0b\x0c\x1c\x1d\x1e\x85\u2028\u2029]")


def check_line_separators(text):
    """Fail closed on a separator only Python's splitlines() honours, before any writer parses it."""
    for number, raw in enumerate(text.split("\n"), 1):
        line = raw[:-1] if raw.endswith("\r") else raw
        if _SPLITLINES_ONLY.search(line):
            raise ValueError(f"registry line {number} has a line separator featurecheck does not split on")


_FEATURE_STATUSES = ("planned", "partial", "shipped")
_SPACED_DECISION_HEADER = re.compile(r"(?:unsupported|tickets|release|distributions)[ \t]+:")


# Go's strings.TrimSpace set (unicode.IsSpace), which featurecheck applies to scalars,
# comment prefixes and lines. str.strip() with no argument differs (it adds FS/GS/RS/US).
_GO_SPACE = "\t\n\v\f\r \x85\xa0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"


_GO_SPACE_NON_ASCII = tuple(_GO_SPACE.replace(" ", "").replace("\t", ""))


def _go_trim(value):
    return value.strip(_GO_SPACE)


def _flow_items(value):
    """Port of featurecheck parseFlowList: bracket-trimmed, comma-split, non-empty items."""
    value = _go_trim(value)
    value = value[1:] if value.startswith("[") else value
    value = value[:-1] if value.endswith("]") else value
    return [_go_trim(item) for item in value.split(",") if _go_trim(item)]


def check_registry_structure(text):
    """Refuse registry shapes featurecheck rejects (or silently skips) before a writer mutates.

    Mirrors parseRegistryWithMeta: required feature fields, allowed status, unique non-empty
    applies, bracketed unique graphql fields, one column-0 schemaVersion, and decision headers written with a space before the
    colon, which featurecheck skips so their links and owner decisions would go unchecked.
    """
    versions, features, cur, block, block_indent = 0, 0, None, None, 0

    def flush():
        if cur is None:
            return
        missing = [name for name in ("area", "summary", "adr", "applies", "status") if not cur[name]]
        if missing:
            raise ValueError(f"feature {cur['id']!r} missing required field(s): {', '.join(missing)}")
        if cur["status"] not in _FEATURE_STATUSES:
            raise ValueError(f"feature {cur['id']!r} has invalid status {cur['status']!r} (want planned, partial, or shipped)")
        if len(set(cur["applies"])) != len(cur["applies"]):
            raise ValueError(f"feature {cur['id']!r} has a duplicate applies target")

    for number, raw in enumerate(text.split("\n"), 1):
        line = (raw[:-1] if raw.endswith("\r") else raw).rstrip(" \t")
        trimmed = _go_trim(line)
        if not trimmed or trimmed.startswith("#"):
            continue
        indent = len(line) - len(line.lstrip(" \t"))
        # featurecheck trims every Unicode space before matching a key, so a structural
        # line indented with one (NBSP, U+3000, ...) is read differently by each side.
        if line.lstrip(" \t")[:1] in _GO_SPACE_NON_ASCII and not trimmed.startswith("#"):
            raise ValueError(f"registry line {number}: structural line has non-canonical leading whitespace")
        if block is not None:
            if indent > block_indent:
                continue
            block = None
        if cur is not None:
            if _SPACED_DECISION_HEADER.match(trimmed):
                raise ValueError(f"registry line {number}: decision header must be `name:` with no space before the colon")
            name = next((n for n in DECISION_ORDER if trimmed.startswith(n + ":")), None)
            if name:
                block, block_indent = name, indent
                continue
        if re.match(r"(?:targets|fullParity)[ \t]*:", trimmed):
            continue
        if trimmed.startswith("schemaVersion:"):
            versions += 1
            if indent or versions > 1:
                raise ValueError(f"registry line {number}: schemaVersion must be declared once at column 0")
            continue
        if trimmed.startswith("-"):
            flush()
            features += 1
            cur = {"id": trimmed, "area": "", "summary": "", "adr": [], "applies": [], "status": ""}
            match = FEATURE_ID.fullmatch(line)
            if match:
                cur["id"] = match[1]
            continue
        if cur is None:
            continue
        for key in ("area", "summary", "status"):
            if trimmed.startswith(key + ":"):
                cur[key] = _go_trim(trimmed[len(key) + 1:])
        for key in ("adr", "applies"):
            if trimmed.startswith(key + ":"):
                cur[key] = _flow_items(trimmed[len(key) + 1:])
        if trimmed.startswith("graphql:"):
            value = _strip_comment(trimmed[len("graphql:"):])
            if not (value.startswith("[") and value.endswith("]")):
                raise ValueError(f"feature {cur['id']!r} graphql must be a one-line flow list `[field, ...]`, got {value!r}")
            fields = _flow_items(value)
            if len(set(fields)) != len(fields):
                raise ValueError(f"feature {cur['id']!r} has a duplicate graphql field")
    flush()
    if not features:
        raise ValueError("registry has no features")


def parse_registry_meta(text):
    """Accept the same one-line, bare-name lists as featurecheck."""
    check_line_separators(text)
    check_registry_structure(text)
    lists = {}
    schema_version = None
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
        if line.startswith("schemaVersion:"):
            # featurecheck: strconv.Atoi of the whole trimmed value (no inline comment), then == 1.
            value = _go_trim(line[len("schemaVersion:"):])
            if not re.fullmatch(r"[+-]?[0-9]+", value):
                raise ValueError(f"registry schemaVersion must be 1, got {value!r}")
            schema_version = int(value)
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
        values = [v.strip(" \t") for v in match[1].split(",")] if match[1].strip(" \t") else []
        if len(values) != len(set(values)) or any(not re.fullmatch("[a-z0-9]+", v) for v in values):
            raise ValueError(f"invalid or duplicate name in {name}")
        lists[name] = values
    if schema_version != 1:
        raise ValueError(f"registry schemaVersion must be 1, got {schema_version if schema_version is not None else 'missing'}")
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
        if path.read_bytes().decode("utf-8") != expected:
            raise RuntimeError("feature registry changed during update; rerun with the same arguments")
        with tempfile.TemporaryDirectory(dir=path.parent) as directory:
            staged = pathlib.Path(directory) / path.name
            staged.write_bytes(updated.encode("utf-8"))
            staged.chmod(path.stat().st_mode)
            staged.replace(path)
        return after_publish() if after_publish else None


def _is_filler(line):
    stripped = _go_trim(line)
    return not stripped or stripped.startswith("#")


def _strip_comment(value):
    """Port of featurecheck stripComment: drop a trailing ` #` comment outside quotes."""
    value = _go_trim(value)
    quote = value[0] if value[:1] in ('"', "'") else ""
    i = 1 if quote else 0
    while i < len(value):
        ch = value[i]
        if quote:
            if quote == '"' and ch == "\\":
                i += 1
            elif quote == "'" and ch == "'" and value[i + 1:i + 2] == "'":
                i += 1
            elif ch == quote:
                quote = ""
        elif ch == "#" and (i == 0 or value[i - 1] in " \t"):
            return _go_trim(value[:i])
        i += 1
    return value


_GO_SIMPLE_ESCAPES = {"a": "\a", "b": "\b", "f": "\f", "n": "\n", "r": "\r", "t": "\t", "v": "\v", "\\": "\\", '"': '"'}
_GO_ESCAPE_RE = re.compile(r'\\(?:([abfnrtv\\"])|x([0-9A-Fa-f]{2})|u([0-9A-Fa-f]{4})|U([0-9A-Fa-f]{8})|([0-7]{3}))')


def _unquote(value):
    """Port of featurecheck unquote; an undecodable double-quoted string keeps its inner text."""
    if len(value) >= 2 and value[0] == value[-1] == "'":
        return value[1:-1].replace("''", "'")
    if len(value) >= 2 and value[0] == value[-1] == '"':
        inner = value[1:-1]
        out, pos = [], 0
        while pos < len(inner):
            ch = inner[pos]
            if ch in '"\n':
                return inner
            if ch != "\\":
                out.append(ch)
                pos += 1
                continue
            match = _GO_ESCAPE_RE.match(inner, pos)
            if not match:
                return inner
            if match[1]:
                out.append(_GO_SIMPLE_ESCAPES[match[1]])
            else:
                code = int(match[2] or match[3] or match[4] or match[5], 8 if match[5] else 16)
                if code > 0x10FFFF or (match[5] and code > 255) or 0xD800 <= code < 0xE000:
                    return inner
                out.append(chr(code))
            pos = match.end()
        return "".join(out)
    return value


def _scan_feature(feature_lines):
    """Locate decision blocks in one feature (featurecheck's blockStart rules); refuse other forms."""
    blocks, current = {}, None
    for n, raw in enumerate(feature_lines):
        if n == 0 or _is_filler(raw):
            continue
        line = raw.rstrip(" \t\r")
        indent = len(line) - len(line.lstrip(" \t"))
        if "\t" in line[:indent]:
            raise ValueError(f"unsupported tab indentation in features.yaml: {line!r}")
        if current and indent > 4:
            blocks[current]["end"] = n + 1
            if current == "tickets":
                entry = _TICKET_ENTRY.fullmatch(line)
                if not entry:
                    raise ValueError(f"unsupported tickets entry (want `surface: ticket`): {line!r}")
                key = entry[1]
                value = _unquote(_strip_comment(line.partition(":")[2]))
                if not SHORT_TICKET_ID_RE.fullmatch(value):
                    raise ValueError(f"ticket {value!r} for {key!r} is not a ticket ID (want PREFIX-NUMBER): {line!r}")
            else:
                key, sep, _ = _go_trim(line).partition(":")
                if not sep:
                    raise ValueError(f"unsupported {current} entry (want `surface: value`): {line!r}")
                key = _go_trim(key)
            if key in blocks[current]["keys"]:
                raise ValueError(f"feature has duplicate {current} surface {key!r}")
            blocks[current]["keys"].add(key)
            if current == "tickets":
                blocks[current]["entries"].append((n, key))
            continue
        current = None
        header = _BLOCK_HEADER.fullmatch(line[indent:])
        if header:
            name = header[1]
            if indent != 4:
                raise ValueError(f"{name} block must be indented 4 spaces: {line!r}")
            if _go_trim(header[2]) and not re.fullmatch(r"[ \t]+#.*", header[2]):
                raise ValueError(f"{name} must be a block of `surface: value` lines: {line!r}")
            if name in blocks:
                raise ValueError(f"feature has more than one {name} block")
            blocks[name] = {"start": n, "end": n + 1, "entries": [], "keys": set()}
            current = name
    for name, block in blocks.items():
        if block["end"] == block["start"] + 1:
            raise ValueError(f"feature has an empty {name} block")
    return blocks


def _with_tickets(feature_lines, adds, order, eol):
    blocks = _scan_feature(feature_lines)
    if not adds:
        return feature_lines
    rank = lambda surface: order.get(surface, 99)
    if "tickets" in blocks:
        block = blocks["tickets"]
        existing = {surface for _, surface in block["entries"]}
        missing = sorted((s for s in adds if s not in existing), key=rank)
        inserts = {}
        for surface in missing:
            at = next((n for n, other in block["entries"] if rank(other) > rank(surface)), None)
            if at is None:
                at = block["entries"][-1][0] + 1 if block["entries"] else block["start"] + 1
            inserts.setdefault(at, []).append(f"      {surface}: {adds[surface]}{eol}")
        out = []
        for n, line in enumerate(feature_lines):
            out.extend(inserts.get(n, []))
            out.append(line)
        out.extend(inserts.get(len(feature_lines), []))
        return out
    new = [f"    tickets:{eol}"] + [f"      {s}: {adds[s]}{eol}" for s in sorted(adds, key=rank)]
    if "unsupported" in blocks:
        at = blocks["unsupported"]["end"]
    else:
        later = [blocks[b]["start"] for b in ("release", "distributions") if b in blocks]
        if later:
            at = min(later)
            while at > 1 and feature_lines[at - 1].lstrip().startswith("#"):
                at -= 1  # keep a comment attached to the block that follows it
        else:
            at = len(feature_lines)
    return feature_lines[:at] + new + feature_lines[at:]


DISTRIBUTION_CHANNELS = frozenset({"app-store", "direct", "google-play", "web"})
_RELEASE_RE = re.compile(r"\A[0-9]+\.[0-9]+(\.[0-9]+)?\Z")
_OWNER_DECISION_RE = re.compile(r"\(owner [0-9]{4}-[0-9]{2}-[0-9]{2}\)")


def _flow_list(value):
    """featurecheck parseFlowList: trim, drop one leading `[` and one trailing `]`, split on commas."""
    value = _go_trim(value)
    value = value[1:] if value.startswith("[") else value
    value = value[:-1] if value.endswith("]") else value
    return [_go_trim(part) for part in value.split(",") if _go_trim(part)]


def validate_decisions(registry_text, targets, full_parity):
    """Port of featurecheck validateDecisions for the current registry; raises ValueError."""
    known = set(targets)
    parity = set(full_parity)
    for surface in full_parity:
        if surface not in known or surface == SERVER_TARGET:
            raise ValueError(f"fullParity names {surface!r}, which is not a surface")
    lines = registry_text.split("\n")
    starts = [n for n, line in enumerate(lines) if FEATURE_ID.fullmatch(line.rstrip("\r"))]
    for index, begin in enumerate(starts):
        feature = [line.rstrip("\r") for line in lines[begin:starts[index + 1] if index + 1 < len(starts) else len(lines)]]
        fid = FEATURE_ID.fullmatch(feature[0])[1]
        blocks = _scan_feature(feature)
        inside = {n for block in blocks.values() for n in range(block["start"], block["end"])}
        applies_list = []
        for n, raw in enumerate(feature):
            if n and n not in inside and _go_trim(raw).startswith("applies:"):
                applies_list = _flow_list(_go_trim(raw)[len("applies:"):])
        applies = set()
        for surface in applies_list:
            if surface in applies:
                raise ValueError(f"feature {fid!r} has duplicate applies target {surface!r}")
            applies.add(surface)
            if surface not in known:
                raise ValueError(f"feature {fid!r} applies to unknown target {surface!r}")
        values = {}
        for name, block in blocks.items():
            entries = values[name] = {}
            for n in range(block["start"] + 1, block["end"]):
                if _is_filler(feature[n]):
                    continue
                key, _, rest = _go_trim(feature[n]).partition(":")
                entries[_go_trim(key)] = _unquote(_strip_comment(rest))
        for name in DECISION_ORDER:
            for surface, value in sorted(values.get(name, {}).items()):
                if surface not in known or surface == SERVER_TARGET:
                    raise ValueError(f"feature {fid!r} {name} names {surface!r}, which is not a surface")
                if name == "unsupported":
                    if surface in applies:
                        raise ValueError(f"feature {fid!r} is both in applies and unsupported for {surface!r}")
                    if not value:
                        raise ValueError(f"feature {fid!r} unsupported {surface!r} has no reason")
                    if surface in parity and not _OWNER_DECISION_RE.search(value):
                        raise ValueError(
                            f"feature {fid!r} unsupported {surface!r} needs an owner decision: "
                            f"{surface!r} is a full-parity surface, so the reason must carry (owner YYYY-MM-DD)")
                    continue
                if surface not in applies:
                    raise ValueError(f"feature {fid!r} has {name} for {surface!r}, which is not in applies")
                if name == "tickets" and not SHORT_TICKET_ID_RE.fullmatch(value):
                    raise ValueError(f"feature {fid!r} ticket {value!r} for {surface!r} is not a ticket ID")
                if name == "release" and not _RELEASE_RE.fullmatch(value):
                    raise ValueError(f"feature {fid!r} release {value!r} for {surface!r} is not a version (want X.Y or X.Y.Z)")
                if name == "distributions":
                    if not (value.startswith("[") and value.endswith("]")):
                        raise ValueError(f"feature {fid!r} distributions for {surface!r} must be a one-line flow list")
                    channels = _flow_list(value)
                    if not channels:
                        raise ValueError(f"feature {fid!r} distributions for {surface!r} has no channels")
                    if len(channels) != len(set(channels)):
                        raise ValueError(f"feature {fid!r} distributions for {surface!r} has duplicate channel")
                    unknown = [c for c in channels if c not in DISTRIBUTION_CHANNELS]
                    if unknown:
                        raise ValueError(f"feature {fid!r} distributions for {surface!r} names unknown channel {unknown[0]!r}")
        if "distributions" in values:
            for surface in applies_list:
                if surface != SERVER_TARGET and not values["distributions"].get(surface):
                    raise ValueError(f"feature {fid!r} distributions omits applicable surface {surface!r}")


def record_tickets(registry_text, assignments, targets):
    """Add `surface: ticket` lines to each feature's tickets: block (shared by both writers).

    assignments maps feature id -> {surface: ticket}. Existing lines, comments, and
    assignments are kept verbatim; `server` is never emitted; new entries follow target
    order. A block is created after `unsupported:` (or before `release:` / `distributions:`,
    or at the end of the feature). Every feature is validated, so an unsupported layout
    raises ValueError before the caller writes anything; an empty assignments is a preflight.
    """
    lines = registry_text.split("\n")
    order = {t: n for n, t in enumerate(targets)}
    out, i = [], 0
    while i < len(lines):
        match = FEATURE_ID.fullmatch(lines[i].rstrip("\r"))
        if not match:
            out.append(lines[i])
            i += 1
            continue
        j, last = i + 1, i
        while j < len(lines) and (_is_filler(lines[j]) or lines[j].startswith(" " * 4)):
            if not _is_filler(lines[j]):
                last = j
            j += 1
        j = last + 1
        nxt = next((k for k in range(j, len(lines)) if not _is_filler(lines[k])), None)
        if nxt is not None and lines[nxt].startswith((" ", "\t")) and not FEATURE_ID.fullmatch(lines[nxt].rstrip("\r")):
            raise ValueError(f"unsupported registry layout near: {lines[nxt]!r}")
        adds = {s: t for s, t in assignments.get(match[1], {}).items() if s != SERVER_TARGET}
        eol = "\r" if lines[i].endswith("\r") else ""
        out.extend(_with_tickets(lines[i:j], adds, order, eol))
        i = j
    return "\n".join(out)
