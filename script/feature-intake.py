#!/usr/bin/env python3
"""Intake a new product feature into testing/features.yaml and Corvint Tasks.

Infers applicable targets/surfaces from the feature area, validates all
ADR-0237 surface-decision rules (matching cmd/featurecheck) before making any
writes, appends the canonical entry to testing/features.yaml, and ensures one
Corvint Tasks ticket per target (`server` first, with every non-server surface
ticket depending on it).

Shared conventions:
  - Feature ID: lowercase kebab-case (^[a-z0-9]+(-[a-z0-9]+)*$)
  - Requirement ref: feature:<id> in every ticket's requirementRefs
  - Ensure key: feature:<id>:<target>
  - Dependency wiring: non-server surface tickets depend on the server ticket
    via [{"gateId": null, "obligation": "COMPLETED", "ticketId": "<full server id>"}]

  script/feature-intake.py --id offline-downloads --area playback --summary "..."
  script/feature-intake.py --id offline-downloads --area playback --summary "..." --apply
  script/feature-intake.py --id offline-downloads --area playback --summary "..." --release 1.0 --add-to-release --apply
"""
import argparse
import hashlib
import json
import os
import pathlib
import re
import subprocess
import sys
import time

try:
    from feature_registry import (
        FEATURE_ID,
        FULL_TICKET_ID_RE,
        SHORT_TICKET_ID_RE,
        check_scanner_targets,
        duplicate_matches,
        extract_ticket_id,
        parse_registry_meta,
        publish_registry,
        record_tickets,
        short_id,
        validate_decisions,
    )
except ModuleNotFoundError:  # Tests loaded by module name from the repository root.
    from script.feature_registry import (
        FEATURE_ID,
        FULL_TICKET_ID_RE,
        SHORT_TICKET_ID_RE,
        check_scanner_targets,
        duplicate_matches,
        extract_ticket_id,
        parse_registry_meta,
        publish_registry,
        record_tickets,
        short_id,
        validate_decisions,
    )

ROOT = pathlib.Path(__file__).resolve().parents[1]
REGISTRY = ROOT / "testing" / "features.yaml"
SCANNER_SOURCE = ROOT / "cmd" / "featurecheck" / "main.go"
SERVER_TARGET = "server"
PARKED = {"windows"}
DEFAULT_ADR = ["0237"]
OWNER_WEB_ONLY_DATE = "2026-11-18"
MAX_REQUEST_ID_BYTES = 64
MAX_TITLE_BYTES = 512

FEATURE_ID_RE = re.compile(r"\A[a-z0-9]+(?:-[a-z0-9]+)*\Z")
# ASCII digits only, matching cmd/featurecheck's `[0-9]` (Python's \d accepts Unicode digits).
RELEASE_RE = re.compile(r"\A[0-9]+\.[0-9]+(?:\.[0-9]+)?\Z")
OWNER_DECISION_RE = re.compile(r"\(owner [0-9]{4}-[0-9]{2}-[0-9]{2}\)")
TICKET_ID_RE = SHORT_TICKET_ID_RE
# Python splitlines() line separators (CR, LF, VT, FF, FS, GS, RS, NEL, U+2028, U+2029)
# plus remaining unsafe YAML C0 controls, excluding horizontal tab (\t).
SINGLE_LINE_UNSAFE_RE = re.compile(r"[\x00-\x08\x0a-\x1f\x85\u2028\u2029]")

DECISION_ORDER = ["unsupported", "tickets", "release", "distributions"]
VALID_PRIORITIES = ("P0", "P1", "P2", "P3")
MATRIX_PROFILE = "taskman-feature-matrix/0"
TASKS_RESULT_PROFILE = "taskman-command-result/0"
MATRIX_STATES = frozenset({"supported", "planned", "unsupported", "undecided"})
INCOMPLETE_MATRIX_DIAG = "featurecheck: incomplete matrix export; absent scan roots:"
RATCHET_PATH = "testing/feature-coverage-ratchet.json"

# Area default inference profiles.
VIEWER_ALL_AREAS = frozenset({
    "playback", "browse", "a11y", "ux", "assets", "transport", "plugin",
    "auth", "reveal", "l10n", "privacy", "client", "photos",
})
MANAGER_SERVER_AREAS = frozenset({
    "manage", "console", "ops", "backup", "workflow", "onboarding", "ingest",
})
WEB_ONLY_AREAS = frozenset({"marketing", "account"})
MOBILE_ONLY_AREAS = frozenset({"photo-backup"})
SERVER_ONLY_AREAS = frozenset({"api", "integration"})

MANAGER_TARGETS = ("server", "web", "ipad", "macos", "windows")
MOBILE_TARGETS = ("iphone", "androidmobile")

SURFACE_NAMES = {
    "server": "server",
    "web": "web",
    "tvos": "Apple TV",
    "androidtv": "Android TV",
    "iphone": "iPhone",
    "ipad": "iPad",
    "androidmobile": "Android phone",
    "macos": "macOS",
    "windows": "Windows",
}

YAML_SPECIAL_START = set("[]{}'\"#*&!|>%@`?,:-")


def compare_versions(a, b):
    """Compare dotted version strings already validated by RELEASE_RE."""
    left = [int(p) for p in a.split(".")]
    right = [int(p) for p in b.split(".")]
    length = max(len(left), len(right))
    left.extend([0] * (length - len(left)))
    right.extend([0] * (length - len(right)))
    return (left > right) - (left < right)


def split_csv(values):
    """Split a list of possibly comma-separated CLI flag values."""
    out = []
    for raw in values or []:
        for item in raw.split(","):
            item = item.strip()
            if item:
                out.append(item)
    return out


def validate_single_line(value, label):
    """Reject Python splitlines separators and unsafe YAML C0 controls (allowing tab)."""
    if SINGLE_LINE_UNSAFE_RE.search(value):
        raise ValueError(f"{label} must be single-line")


def parse_excludes(raw_excludes):
    """Parse repeatable TARGET=REASON entries, rejecting malformed or duplicate ones."""
    excludes = {}
    for entry in raw_excludes or []:
        if "=" not in entry:
            raise ValueError(f"--exclude must be TARGET=REASON, got {entry!r}")
        target, reason = entry.split("=", 1)
        target = target.strip()
        reason = reason.strip()
        if not target or not reason:
            raise ValueError(f"--exclude must have non-empty TARGET and REASON, got {entry!r}")
        validate_single_line(reason, f"--exclude reason for {target!r}")
        if target in excludes:
            raise ValueError(f"duplicate --exclude for target {target!r}")
        excludes[target] = reason
    return excludes


def normalize_adrs(raw_adrs):
    """Normalize ADR identifiers (e.g. 'ADR-0237' -> '0237')."""
    if not raw_adrs:
        return list(DEFAULT_ADR), True
    out = []
    seen = set()
    for item in split_csv(raw_adrs):
        val = re.sub(r"\A(?:ADR|adr)-", "", item).strip()
        if not val:
            raise ValueError(f"invalid ADR value: {item!r}")
        if val not in seen:
            seen.add(val)
            out.append(val)
    if not out:
        return list(DEFAULT_ADR), True
    return out, False


def humanize_id(feature_id):
    words = feature_id.replace("-", " ").strip()
    return words[:1].upper() + words[1:] if words else feature_id


def truncate_utf8(text, max_bytes):
    encoded = text.encode("utf-8")
    if len(encoded) <= max_bytes:
        return text
    return encoded[:max_bytes].decode("utf-8", errors="ignore").rstrip()


def ensure_key(feature_id, target):
    return f"feature:{feature_id}:{target}"


def requirement_ref(feature_id):
    return f"feature:{feature_id}"


def safe_request_id(base):
    """Keep Corvint --request-id within MAX_REQUEST_ID_BYTES deterministically."""
    raw = base
    if len(raw.encode("utf-8")) <= MAX_REQUEST_ID_BYTES:
        return raw
    digest = hashlib.sha256(raw.encode("utf-8")).hexdigest()[:12]
    budget = MAX_REQUEST_ID_BYTES - 1 - len(digest)
    prefix = truncate_utf8(base, max(1, budget)).rstrip(":-_")
    return f"{prefix}-{digest}"


def milestone_for(target, release):
    if target in PARKED or not release or compare_versions(release, "1.0") > 0:
        return "post-1-0"
    return "v1-0"


def infer_targets(area, targets, full_parity):
    """Infer default (applies_set, unsupported_dict, warnings) for an area."""
    known = set(targets)
    parity = set(full_parity)
    warnings = []
    unsupported = {}

    if area in VIEWER_ALL_AREAS:
        applies = set(targets)
    elif area in MANAGER_SERVER_AREAS:
        applies = {t for t in MANAGER_TARGETS if t in known}
        for t in targets:
            if t == SERVER_TARGET or t in applies:
                continue
            if t in parity:
                # Never fabricate an owner decision for a fullParity surface here.
                warnings.append(
                    f"area {area!r} left full-parity surface {t!r} undecided; "
                    f"pass --include {t} or --exclude '{t}=... (owner YYYY-MM-DD)'"
                )
            else:
                unsupported[t] = f"Manager/console area ({area}); not a TV or phone viewer surface."
    elif area in WEB_ONLY_AREAS:
        applies = {"web"} if "web" in known else set()
        for t in targets:
            if t == SERVER_TARGET or t in applies:
                continue
            if t in parity:
                unsupported[t] = (
                    f"Web-only {area} feature the server does not serve; "
                    f"full parity covers what the server supports (owner {OWNER_WEB_ONLY_DATE})."
                )
            else:
                unsupported[t] = f"Web-only {area} feature; native clients have no equivalent surface."
        if any(t in parity for t in unsupported):
            warnings.append(
                f"web-only area {area!r} cites owner {OWNER_WEB_ONLY_DATE} for fullParity exclusions; "
                f"review if this feature adds server support"
            )
    elif area in MOBILE_ONLY_AREAS:
        applies = {t for t in MOBILE_TARGETS if t in known}
    elif area in SERVER_ONLY_AREAS:
        applies = {SERVER_TARGET} if SERVER_TARGET in known else set()
    else:
        applies = ({SERVER_TARGET} if SERVER_TARGET in known else set()) | (known & parity)
        warnings.append(
            f"unrecognised area {area!r}: defaulted to server + fullParity targets "
            f"({', '.join(t for t in targets if t in applies)}); review mobile/TV applicability"
        )

    return applies, unsupported, warnings


def build_plan(
    feature_id,
    area,
    summary,
    title,
    adrs,
    release,
    priority,
    applies_override,
    includes,
    excludes,
    add_to_release,
    registry_text,
):
    """Validate inputs and compute the full intake plan without side effects."""
    if not FEATURE_ID_RE.fullmatch(feature_id):
        raise ValueError(
            f"invalid feature id {feature_id!r}: must match {FEATURE_ID_RE.pattern}"
        )
    if not FEATURE_ID_RE.fullmatch(area):
        raise ValueError(
            f"invalid area {area!r}: must match {FEATURE_ID_RE.pattern}"
        )
    summary = (summary or "").strip()
    if not summary:
        raise ValueError("--summary must be non-empty")
    validate_single_line(summary, "--summary")
    if title is not None:
        title = title.strip()
        if not title:
            raise ValueError("--title must be non-empty when provided")
        validate_single_line(title, "--title")
    if priority not in VALID_PRIORITIES:
        raise ValueError(f"invalid priority {priority!r}: want one of {', '.join(VALID_PRIORITIES)}")
    if release is not None and not RELEASE_RE.fullmatch(release):
        raise ValueError(f"invalid --release {release!r}: want X.Y or X.Y.Z")
    if add_to_release and not release:
        raise ValueError("--add-to-release requires --release VER")

    targets, full_parity, existing_ids = parse_registry_meta(registry_text)
    check_scanner_targets(targets, SCANNER_SOURCE)  # featurecheck would reject this only after writes
    record_tickets(registry_text, {}, targets)  # refuse unsupported layouts before any ticket or write
    validate_decisions(registry_text, targets, full_parity)  # featurecheck validateDecisions, before side effects
    known = set(targets)
    parity = set(full_parity)

    if feature_id in existing_ids:
        raise ValueError(f"duplicate feature id {feature_id!r}: already in testing/features.yaml")

    norm_adrs, adr_defaulted = normalize_adrs(adrs)
    applies_set, unsupported, warnings = infer_targets(area, targets, full_parity)
    if adr_defaulted:
        warnings.append(
            f"--adr not provided; defaulted to {DEFAULT_ADR} (update if a feature ADR exists)"
        )

    explicit_applies = split_csv(applies_override)
    explicit_includes = split_csv(includes)
    explicit_excludes = parse_excludes(excludes)

    for group_name, group in (
        ("--applies", explicit_applies),
        ("--include", explicit_includes),
        ("--exclude", list(explicit_excludes)),
    ):
        for t in group:
            if t not in known:
                raise ValueError(
                    f"unknown target {t!r} in {group_name}; valid targets: {', '.join(targets)}"
                )

    if SERVER_TARGET in explicit_excludes:
        raise ValueError(
            f"{SERVER_TARGET!r} is not a surface and cannot be placed in unsupported (--exclude)"
        )

    if explicit_applies:
        applies_set = set(explicit_applies)
        unsupported = {}
        warnings = [w for w in warnings if "full-parity surface" not in w and "owner " not in w]
    elif area in WEB_ONLY_AREAS and any(t != "web" for t in explicit_includes):
        # Adding server or a native client invalidates the web-only premise; leave
        # non-included surfaces undecided unless explicitly excluded below.
        unsupported = {}
        warnings = [w for w in warnings if f"web-only area {area!r}" not in w]

    explicit_applies_set = set(explicit_applies)
    explicit_includes_set = set(explicit_includes)
    for t in explicit_includes:
        if t in explicit_excludes:
            raise ValueError(f"target {t!r} is specified in both --include and --exclude")
        applies_set.add(t)
        unsupported.pop(t, None)

    for t, reason in explicit_excludes.items():
        if t in explicit_applies_set or t in explicit_includes_set:
            raise ValueError(f"target {t!r} is in both applies and unsupported (--exclude)")
        if t in parity and not OWNER_DECISION_RE.search(reason):
            raise ValueError(
                f"unsupported {t!r} needs an owner decision: {t!r} is a full-parity surface, "
                f"so the reason must carry (owner YYYY-MM-DD)"
            )
        applies_set.discard(t)
        unsupported[t] = reason

    # Final fail-closed consistency checks matching cmd/featurecheck.
    if not applies_set:
        raise ValueError("feature must apply to at least one target")
    overlap = sorted(applies_set & set(unsupported))
    if overlap:
        raise ValueError(f"target(s) in both applies and unsupported: {', '.join(overlap)}")
    if SERVER_TARGET in unsupported:
        raise ValueError(f"{SERVER_TARGET!r} is not a surface and cannot be in unsupported")
    for t, reason in unsupported.items():
        if t not in known or t == SERVER_TARGET:
            raise ValueError(f"invalid unsupported surface {t!r}")
        if not reason:
            raise ValueError(f"unsupported surface {t!r} has an empty reason")
        if t in parity and not OWNER_DECISION_RE.search(reason):
            raise ValueError(
                f"unsupported {t!r} needs an owner decision: {t!r} is a full-parity surface, "
                f"so the reason must carry (owner YYYY-MM-DD)"
            )

    ordered_applies = [t for t in targets if t in applies_set]
    ordered_unsupported = {t: unsupported[t] for t in targets if t in unsupported}
    surface_applies = [t for t in ordered_applies if t != SERVER_TARGET]

    # Build release block (never includes server; parked surfaces skip release <= 1.0).
    release_block = {}
    if release:
        for t in surface_applies:
            if t in PARKED and compare_versions(release, "1.0") <= 0:
                warnings.append(
                    f"parked surface {t!r} omitted from release {release!r} block (milestone post-1-0)"
                )
                continue
            release_block[t] = release

    base_title = title if title else humanize_id(feature_id)
    has_server = SERVER_TARGET in ordered_applies
    server_key = ensure_key(feature_id, SERVER_TARGET) if has_server else None
    req_ref = requirement_ref(feature_id)

    ticket_plans = []
    # Create/ensure server first, then non-server surfaces in registry order.
    ordered_ticket_targets = ([SERVER_TARGET] if has_server else []) + surface_applies
    for target in ordered_ticket_targets:
        key = ensure_key(feature_id, target)
        ms = milestone_for(target, release)
        labels = sorted({"feature-intake", "surface-ledger", area, target})
        deps = [server_key] if (has_server and target != SERVER_TARGET) else []
        ticket_plans.append({
            "target": target,
            "key": key,
            "milestone": ms,
            "labels": labels,
            "requirementRefs": [req_ref],
            "dependsOnKeys": deps,
        })

    return {
        "feature": {
            "id": feature_id,
            "area": area,
            "title": base_title,
            "summary": summary,
            "adr": norm_adrs,
            "priority": priority,
            "release": release,
            "status": "planned",
            "applies": ordered_applies,
            "unsupported": ordered_unsupported,
            "releaseBlock": release_block,
            "requirementRef": req_ref,
        },
        "targets": targets,
        "fullParity": full_parity,
        "addToRelease": bool(add_to_release and release),
        "warnings": warnings,
        "tickets": ticket_plans,
    }


def yaml_scalar(value):
    """Format a single-line YAML scalar safe for both featurecheck and PyYAML."""
    if not value:
        return '""'
    needs_quote = (
        value[0] in YAML_SPECIAL_START
        or ": " in value
        or value.endswith(":")
        or " #" in value
        or "\t" in value  # a tab before `#` also starts a YAML comment
        or value.startswith("#")
        or value != value.strip()
        or value.lower() in ("true", "false", "null", "yes", "no", "on", "off")
    )
    if needs_quote:
        return json.dumps(value, ensure_ascii=False)
    return value


def format_feature_yaml(feature, targets, tickets=None):
    """Format one canonical testing/features.yaml entry matching DECISION_ORDER."""
    order = {t: n for n, t in enumerate(targets)}
    adr_list = ", ".join(json.dumps(a) for a in feature["adr"])
    applies_list = ", ".join(feature["applies"])
    lines = [
        f"  - id: {feature['id']}",
        f"    area: {feature['area']}",
        f"    summary: {yaml_scalar(feature['summary'])}",
        f"    adr: [{adr_list}]",
        f"    applies: [{applies_list}]",
        f"    status: {feature['status']}",
    ]
    blocks = {
        "unsupported": feature.get("unsupported") or {},
        "tickets": {k: v for k, v in (tickets or {}).items() if k != SERVER_TARGET},
        "release": {k: v for k, v in (feature.get("releaseBlock") or {}).items() if k != SERVER_TARGET},
    }
    for name in DECISION_ORDER:
        entries = blocks.get(name)
        if not entries:
            continue
        lines.append(f"    {name}:")
        for surface in sorted(entries, key=lambda s: order.get(s, 99)):
            val = entries[surface]
            if name == "release":
                lines.append(f"      {surface}: {json.dumps(val)}")
            elif name == "tickets":
                lines.append(f"      {surface}: {val}")
            else:
                lines.append(f"      {surface}: {yaml_scalar(val)}")
    return "\n".join(lines)


def append_feature_entry(registry_text, entry_yaml):
    """Insert entry_yaml after the last feature and before trailing comments."""
    lines = registry_text.split("\n")
    # Strip trailing empty lines for scanning, then restore a single trailing newline.
    end = len(lines)
    while end > 0 and lines[end - 1].strip() == "":
        end -= 1

    # Walk backwards over trailing comment block (e.g. `# Evidence — ...`).
    insert_at = end
    while insert_at > 0 and (lines[insert_at - 1].lstrip().startswith("#") or lines[insert_at - 1].strip() == ""):
        insert_at -= 1

    head = lines[:insert_at]
    tail = lines[insert_at:end]
    # Trim blank lines between head and insertion point so spacing stays canonical.
    while head and head[-1].strip() == "":
        head.pop()
    while tail and tail[0].strip() == "":
        tail.pop(0)

    eol = "\r" if head and head[-1].endswith("\r") else ""
    out = head + [line + eol for line in entry_yaml.split("\n")]
    if tail:
        out.append(eol)
        out.extend(tail)
    return "\n".join(out) + "\n"


def extract_ticket_ids(result):
    """Return (full_ticket_id, short_ticket_id) from a Corvint ticket result."""
    item = (result.get("items") or [{}])[0]
    ticket_id = extract_ticket_id(item)
    if not isinstance(ticket_id, str) or not FULL_TICKET_ID_RE.fullmatch(ticket_id):
        raise ValueError(f"could not find valid ticketId in response: {result!r}")
    return ticket_id, short_id(ticket_id)


def is_unknown_ensure(result):
    """Return True when the installed corvint-tasks lacks `ticket ensure`."""
    if result.get("outcome") == "OK":
        return False
    codes = set(result.get("codes") or [])
    warnings = " ".join(str(w) for w in (result.get("warnings") or [])).lower()
    return (
        "UNSUPPORTED" in codes
        or "unknown ticket verb" in warnings
        or "unknown command" in warnings
        or "unknown flag" in warnings
        or ("ensure" in warnings and "unknown" in warnings)
        or ("--key" in warnings and "unknown" in warnings)
    )


def ticket_payload(feature, ticket_plan, server_full_id=None):
    """Build a canonical Corvint Tasks CREATE/ensure payload for one target."""
    target = ticket_plan["target"]
    name = SURFACE_NAMES.get(target, target)
    key = ticket_plan["key"]
    fid = feature["id"]
    area = feature["area"]
    adr_text = ", ".join(f"ADR-{a}" for a in feature["adr"])

    if target == SERVER_TARGET:
        title = truncate_utf8(f"{feature['title']} (server)", MAX_TITLE_BYTES)
        acceptance = [
            f"Server enforcement/logic for `{fid}` is implemented and passes focused Go tests.",
            f"A Go test under `internal/` carries a `// feature:{fid}` marker.",
        ]
        body_lines = [
            f"Ledger key: {key}",
            "",
            f"Server implementation ticket for feature `{fid}` (area `{area}`, {adr_text}).",
            f"Summary: {feature['summary']}",
            "",
            "Filed by `script/feature-intake.py`. Add a `// feature:" + fid + "` marker "
            "to the Go test that proves this feature on `server`.",
        ]
        dependencies = []
    else:
        title = truncate_utf8(f"{feature['title']} ({name})", MAX_TITLE_BYTES)
        acceptance = [
            f"`{fid}` is implemented on {name} (`{target}`) and proven by a test carrying "
            f"`feature:{fid}` attributable to `{target}`.",
            f"`go run ./cmd/featurecheck` reports `{fid} @ {target}` as proven.",
        ]
        body_lines = [
            f"Ledger key: {key}",
            "",
            f"{name} (`{target}`) ticket for feature `{fid}` (area `{area}`, {adr_text}).",
            f"Summary: {feature['summary']}",
            "",
            "Filed by `script/feature-intake.py`. Scope the test marker as "
            f"`feature:{fid}@{target}` when the test lives in a shared multi-surface repo.",
        ]
        if server_full_id:
            body_lines.append(f"Depends on server ticket: {server_full_id}")
            dependencies = [{"gateId": None, "obligation": "COMPLETED", "ticketId": server_full_id}]
        else:
            dependencies = []

    if feature.get("release"):
        body_lines.append(f"Target release: {feature['release']}")

    return {
        "acceptanceCriteria": acceptance,
        "body": "\n".join(body_lines),
        "capabilities": [],
        "dependencies": dependencies,
        "dueDate": None,
        "effects": {
            "coverage": "INCOMPLETE",
            "externalUnbounded": False,
            "resources": [],
            "touchPaths": [],
        },
        "estimateMinutes": None,
        "executionClass": "AUTONOMOUS",
        "kind": "FEATURE",
        "labels": sorted(set(ticket_plan["labels"])),
        "milestone": ticket_plan["milestone"],
        "order": "0",
        "owner": None,
        "priority": feature["priority"],
        "requiredGates": [],
        "requirementRefs": sorted(set(ticket_plan["requirementRefs"])),
        "source": {
            "kind": "NATIVE",
            "sourceItemId": None,
            "sourceQueueId": "queue:core:main",
            "sourceRevisionSha256": None,
        },
        "supersededBy": None,
        "supersedes": None,
        "title": title,
    }


def ledger_key(record):
    """Return one consistent native/legacy identity, "" for manual work, or None if unknown."""
    if not isinstance(record, dict):
        return None
    external, body = record.get("externalKey"), record.get("body")
    if external is not None and (not isinstance(external, str) or external != external.strip()):
        return None
    if not isinstance(body, str):
        return external if body is None and external else None
    keys = {external} if external else set()
    for line in body.splitlines():
        if line.startswith("Ledger key:"):
            marker = line.removeprefix("Ledger key:").strip()
            if not marker or line != f"Ledger key: {marker}":
                return None
            keys.add(marker)
    return next(iter(keys), "") if len(keys) <= 1 else None


class Tasks:
    """Thin corvint-tasks client; `run` is replaceable in tests."""

    def __init__(self, tasks_dir, binary="corvint-tasks"):
        self.tasks_dir, self.binary = tasks_dir, binary

    def run(self, args, stdin=None, attempts=6):
        for attempt in range(attempts):
            proc = subprocess.run(
                [self.binary, *args],
                cwd=self.tasks_dir,
                input=stdin,
                capture_output=True,
                text=True,
            )
            try:
                res = json.loads(proc.stdout)
            except json.JSONDecodeError:
                raise RuntimeError(
                    f"corvint-tasks {' '.join(args[:2])}: "
                    f"{proc.stderr.strip() or proc.stdout[:400]}"
                )
            if not res.get("retryable") or attempt == attempts - 1:
                return res
            time.sleep(10)

    def ensure(self, key, payload):
        return self.run(
            ["ticket", "ensure", "--key", key, "--payload-stdin"],
            stdin=json.dumps(payload),
        )

    def tickets_with_key(self, key):
        """Find exact ledger markers and native keys, including closed tickets."""
        found = {}
        for flag in ("--text", "--key"):
            res = self.run([
                "ticket", "search", flag, key, "--limit", "all",
                "--fields", "ticketId,status,title,record",
            ])
            if res.get("outcome") != "OK":
                if flag == "--key" and is_unknown_ensure(res):
                    continue  # Legacy search supports only the body marker.
                raise RuntimeError(f"ticket search {key}: {res.get('warnings')}")
            if (res.get("page") or {}).get("truncated"):
                raise RuntimeError(f"ticket search {key}: incomplete result")
            for item in res.get("items", []):
                identity = ledger_key(item.get("record"))
                if identity is None:
                    return None
                if identity != key:
                    continue
                ticket_id = item["ticketId"]
                found[ticket_id] = (ticket_id, item.get("status"), item.get("title"))
        return list(found.values())

    def ticket_record(self, ticket_id):
        res = self.run(["ticket", "show", ticket_id])
        if not isinstance(res, dict):
            return None
        items = res.get("items")
        if (
            res.get("outcome") != "OK"
            or not isinstance(items, list)
            or len(items) != 1
            or not isinstance(items[0], dict)
        ):
            return None
        actual = items[0].get("ticketId")
        # Duplicate warnings can identify a ticket by its short ID. A stored
        # dependency always supplies a full ID and must match exactly.
        if not isinstance(actual, str) or not FULL_TICKET_ID_RE.fullmatch(actual):
            return None
        if ticket_id not in (actual, short_id(actual)):
            return None
        record = items[0].get("record")
        return record if isinstance(record, dict) else None

    def ticket_key(self, ticket_id):
        return ledger_key(self.ticket_record(ticket_id))

    def is_intake_ticket(self, ticket_id):
        record = self.ticket_record(ticket_id)
        key = ledger_key(record)
        # A native key alone is not sufficient to override duplicate detection.
        return bool(key and key.startswith("feature:") and f"Ledger key: {key}" in (record.get("body") or "").splitlines())

    def create(self, request_id, payload, not_duplicate_of=()):
        args = ["ticket", "create", "--request-id", request_id, "--payload-stdin"]
        for t in not_duplicate_of:
            args += ["--not-duplicate-of", t]
        return self.run(args, stdin=json.dumps(payload))

    def release_show(self, release):
        return self.run(["release", "show", release])

    def release_membership_add(self, request_id, release, expected_revision, ticket_ids):
        args = [
            "release", "membership",
            "--request-id", request_id,
            "--target", release,
            "--expected-revision", str(expected_revision),
        ]
        for tid in ticket_ids:
            args += ["--add", tid]
        return self.run(args)


SCOPE_LINE_RE = re.compile(
    r"\A(?:Ledger key:|Summary:|(?:Server implementation|.+ \(`[^`]+`\)) ticket for feature `)"
)


def scope_lines(body):
    """Return the generated intake-owned scope lines, ignoring other body text."""
    lines = body.splitlines() if isinstance(body, str) else []
    return sorted(line for line in lines if SCOPE_LINE_RE.match(line))


def ensure_one_ticket(tasks, key, payload, log):
    """Check the stored surface links after lookup, native ensure or fallback create."""
    result = _resolve_ticket(tasks, key, payload, log)
    prefix, _, target = key.rpartition(":")
    if not result:
        return result

    # One show covers every path (lookup, native ensure, fallback replay), and
    # runs before registry publication or release membership.
    record = tasks.ticket_record(result["fullTicketId"])
    if not isinstance(record, dict):
        log(f"HOLD {key}: cannot verify persisted ticket")
        return None

    def release_markers(body):
        lines = body.splitlines() if isinstance(body, str) else []
        return sorted(line for line in lines if line.startswith("Target release:"))

    if (
        record.get("title") != payload.get("title")
        or record.get("milestone") != payload.get("milestone")
        # A missing or different stored priority fails closed like the rest.
        or record.get("priority") != payload.get("priority")
        or release_markers(record.get("body")) != release_markers(payload.get("body"))
    ):
        log(f"HOLD {key}: persisted title, milestone, priority or target release conflicts with this retry")
        return None
    # Human notes, extra labels and extra dependencies are not intake-owned.
    if scope_lines(record.get("body")) != scope_lines(payload.get("body")):
        log(f"HOLD {key}: persisted area, summary, ADR or target scope conflicts with this retry")
        return None
    for field, desc in (
        ("labels", "area or target"),
        ("requirementRefs", "feature reference"),
    ):
        wanted = payload.get(field) or []
        if wanted:
            stored_values = record.get(field)
            if not isinstance(stored_values, list) or any(item not in stored_values for item in wanted):
                log(f"HOLD {key}: persisted {field} lack this retry's {desc}")
                return None
    if target == SERVER_TARGET:
        return result

    stored = record.get("dependencies")
    if not isinstance(stored, list):
        log(f"HOLD {key}: cannot verify persisted dependencies")
        return None
    required = payload.get("dependencies")
    if required:
        if any(dep not in stored for dep in required):
            log(f"HOLD {key}: cannot verify the requested server dependency")
            return None
        return result

    # A retry can drop --include server after the surface tickets were created.
    # Only this feature's server link conflicts. Other prerequisites are valid.
    server_key = f"{prefix}:{SERVER_TARGET}"
    for dep in stored:
        dep_id = dep.get("ticketId") if isinstance(dep, dict) else None
        if not isinstance(dep_id, str) or not FULL_TICKET_ID_RE.fullmatch(dep_id):
            log(f"HOLD {key}: cannot verify persisted dependency linkage")
            return None
        identity = tasks.ticket_key(dep_id)
        if identity is None:
            log(f"HOLD {key}: cannot verify persisted dependency {dep_id}")
            return None
        if identity == server_key:
            log(f"HOLD {key}: persisted dependency {dep_id} still targets {server_key}")
            return None
    return result


def _resolve_ticket(tasks, key, payload, log):
    """Ensure one ticket, preferring `ticket ensure` with idempotent create fallback.

    Returns dict `{fullTicketId, shortId, method, reused}` or `None` if held.
    """
    # An interrupted legacy create leaves only a body marker. Native ensure
    # cannot find that ticket by externalKey after an upgrade.
    existing = tasks.tickets_with_key(key)
    if existing is None:
        log(f"HOLD {key}: native key conflicts with a ledger marker")
        return None
    if existing:
        if len(existing) != 1:
            log(f"HOLD {key}: multiple tickets carry this exact ledger key")
            return None
        chosen, _, title = existing[0]
        if not title or title != payload["title"]:
            log(f"HOLD {key}: {chosen} has a conflicting or missing title")
            return None
        return {
            "fullTicketId": chosen,
            "shortId": short_id(chosen),
            "method": "lookup",
            "reused": True,
        }

    res = tasks.ensure(key, payload)
    if res.get("outcome") == "OK":
        full_id, sid = extract_ticket_ids(res)
        item = res["items"][0]
        reused = bool(item.get("status") == "EXISTING" or item.get("reused")
                      or item.get("replayed") or res.get("replayed"))
        return {"fullTicketId": full_id, "shortId": sid, "method": "ensure", "reused": reused}

    if not is_unknown_ensure(res):
        raise RuntimeError(f"ticket ensure {key}: {res.get('codes')} {res.get('warnings')}")

    req_id = safe_request_id(key)
    create_res = tasks.create(req_id, payload)
    if create_res.get("outcome") != "OK" and "DUPLICATE_ID" in (create_res.get("codes") or []):
        matches = duplicate_matches(create_res)
        own = [m for m in matches if tasks.is_intake_ticket(m)]
        others = [m for m in matches if m not in own]
        if others or not own:
            log(
                f"HOLD {key}: duplicate check names {', '.join(matches) or '(no ids)'}; "
                f"map the cells manually or file with --not-duplicate-of"
            )
            return None
        create_res = tasks.create(req_id, payload, not_duplicate_of=own)
    if create_res.get("outcome") != "OK":
        raise RuntimeError(
            f"ticket create {key}: {create_res.get('codes')} {create_res.get('warnings')}"
        )
    full_id, sid = extract_ticket_ids(create_res)
    return {
        "fullTicketId": full_id,
        "shortId": sid,
        "method": "create-fallback",
        "reused": bool(create_res.get("replayed")),
    }


def extract_release_revision(result):
    items = result.get("items") or []
    if not items:
        return None
    item = items[0]
    for candidate in (item, item.get("record") or {}, item.get("release") or {}):
        if isinstance(candidate, dict) and candidate.get("revision") is not None:
            return candidate["revision"]
    return None


def add_tickets_to_release(tasks, feature_id, release, ticket_ids):
    """Add non-server surface tickets to a Corvint Tasks release."""
    if not ticket_ids:
        return {"skipped": True, "reason": "no non-server release tickets to add"}
    show_res = tasks.release_show(release)
    if show_res.get("outcome") != "OK":
        raise RuntimeError(f"release show {release}: {show_res.get('codes')} {show_res.get('warnings')}")
    revision = extract_release_revision(show_res)
    if revision is None:
        raise RuntimeError(f"release show {release}: missing revision in response")
    # A previous run may have added the tickets but lost the reply.
    item = show_res["items"][0]
    members = set(item.get("ticketIds") or (item.get("release") or {}).get("ticketIds") or [])
    ticket_ids = [tid for tid in ticket_ids if tid not in members]
    if not ticket_ids:
        return {"skipped": True, "reason": "all surface tickets already in release"}
    req_id = safe_request_id(f"feature-release:{feature_id}:{release}")
    res = tasks.release_membership_add(req_id, release, revision, ticket_ids)
    if res.get("outcome") != "OK":
        raise RuntimeError(
            f"release membership {release}: {res.get('codes')} {res.get('warnings')}"
        )
    return {
        "target": release,
        "expectedRevision": revision,
        "added": list(ticket_ids),
        "outcome": res.get("outcome"),
    }


def _parse_cells(entries):
    """Validate feature entries and return ({featureId: {surface: state}}, error)."""
    if not isinstance(entries, list):
        return None, "entries is not a list"
    cells = {}
    for entry in entries:
        if not isinstance(entry, dict):
            return None, "feature entry is not an object"
        fid = entry.get("featureId")
        if not isinstance(fid, str) or not fid:
            return None, "feature entry missing featureId"
        if fid in cells:
            return None, f"duplicate featureId {fid}"
        surfaces = entry.get("surfaces")
        if not isinstance(surfaces, dict) or not surfaces:
            return None, f"feature {fid} has no surfaces map"
        parsed = {}
        for surface, cell in surfaces.items():
            if not isinstance(surface, str) or not surface or not isinstance(cell, dict):
                return None, f"feature {fid} has malformed surface {surface!r}"
            state = cell.get("state")
            if not isinstance(state, str) or state not in MATRIX_STATES:
                return None, f"feature {fid}/{surface} has invalid state {state!r}"
            parsed[surface] = state
        cells[fid] = parsed
    return cells, None


def _feature_result(text, verb):
    """Require a complete, successful Tasks response for the requested command."""
    try:
        doc = json.loads(text)
    except (json.JSONDecodeError, TypeError):
        return None, f"feature {verb} returned invalid JSON"
    if not isinstance(doc, dict):
        return None, f"feature {verb} did not return a JSON object"
    if doc.get("outcome") != "OK":
        warnings = doc.get("warnings")
        detail = "; ".join(map(str, warnings)) if isinstance(warnings, list) else ""
        return None, f"feature {verb} returned {doc.get('outcome')!r} {detail}".strip()
    if doc.get("profile") != TASKS_RESULT_PROFILE or doc.get("command") != ["feature", verb]:
        return None, f"unexpected feature {verb} envelope"
    # This CLI returns an unpaged list. A partial cache cannot prove monotonicity.
    if "page" not in doc or doc["page"] is not None or not isinstance(doc.get("items"), list):
        return None, f"incomplete feature {verb} result"
    return doc["items"], None


def unsafe_matrix_reason(matrix_text, scan_log, cached_text, feature_id=None):
    """Return why syncing would damage the cached matrix, or None when safe.

    featurecheck -matrix-json exits 0 even when scan roots are absent (dropping
    proofs and downgrading cells to planned), so the export alone cannot be
    trusted. Guard against incomplete scan roots, invalid matrix or feature-list
    envelopes, missing features or surfaces, and lost supported cells.
    """
    for raw_line in (scan_log or "").splitlines():
        line = raw_line.strip()
        if line.startswith(INCOMPLETE_MATRIX_DIAG) or (line.startswith("SKIP ") and "unassessable" in line):
            return f"incomplete scan roots ({line})"

    try:
        doc = json.loads(matrix_text)
    except (json.JSONDecodeError, TypeError):
        return "featurecheck output is not valid JSON"
    if not isinstance(doc, dict) or doc.get("profile") != MATRIX_PROFILE:
        return f"featurecheck output is not a {MATRIX_PROFILE} document"
    targets = doc.get("targets")
    if (
        not isinstance(targets, list)
        or not targets
        or not all(isinstance(t, str) and t for t in targets)
        or len(set(targets)) != len(targets)
    ):
        return "matrix has invalid targets"
    target_set = set(targets)
    new, err = _parse_cells(doc.get("features"))
    if err or not new:
        return f"invalid matrix ({err or 'no features'})"
    for fid, surfaces in new.items():
        absent = [t for t in targets if t not in surfaces]
        if absent:
            return f"feature {fid} is missing surfaces {', '.join(absent)}"
        extra = sorted(t for t in surfaces if t not in target_set)
        if extra:
            return f"feature {fid} has unknown surfaces {', '.join(extra)}"
    if feature_id and feature_id not in new:
        return f"new feature {feature_id} is missing from the matrix"

    items, err = _feature_result(cached_text, "list")
    if err:
        return err
    old, err = _parse_cells(items)
    if err:
        return f"invalid feature cache ({err})"
    for fid, surfaces in old.items():
        if fid not in new:
            return f"feature {fid} would disappear from the cache"
        for t, state in surfaces.items():
            if t not in new[fid]:
                return f"surface {t} of {fid} would disappear from the cache"
            if state == "supported" and new[fid][t] != "supported":
                return f"supported cell {fid}/{t} would be lost"
    return None


def _run_step(cmd, cwd, *, env=None, stdin=None):
    try:
        return subprocess.run(
            cmd, cwd=str(cwd), env=env, input=stdin, capture_output=True, text=True
        ), None
    except FileNotFoundError as exc:
        return None, f"{cmd[0]} not available: {exc}"
    except OSError as exc:
        return None, f"{' '.join(cmd[:3])} failed to start: {exc}"


def _proc_error(proc):
    try:
        parsed = json.loads(proc.stdout) if proc.stdout.strip() else None
    except json.JSONDecodeError:
        parsed = None
    if isinstance(parsed, dict) and isinstance(parsed.get("warnings"), list) and parsed["warnings"]:
        return "; ".join(str(w) for w in parsed["warnings"])
    lines = (proc.stderr or proc.stdout or "").strip().splitlines()
    return lines[-1].strip() if lines else f"exit {proc.returncode}"


def sync_feature_matrix(tasks_dir, registry_root, tasks_binary="corvint-tasks", feature_id=None):
    """Best-effort export from `featurecheck -matrix-json` into `corvint-tasks feature sync`.

    Verifies the strict coverage ratchet, scan completeness and cached `feature list`
    monotonicity before syncing. Never raises: tool errors or unsafe diffs return
    `{"synced": False, "reason": ...}`. Only pre-sync failures guarantee no write.
    """
    def skip(reason, preserved=False):
        if preserved:
            reason = f"{reason}; cache preserved, fix the cause and run `feature sync` manually"
        return {"synced": False, "reason": reason}

    env = {**os.environ, "GOWORK": "off"}

    ratchet, err = _run_step(
        ["go", "run", "./cmd/featurecheck", "-ratchet", RATCHET_PATH],
        registry_root,
        env=env,
    )
    if err:
        return skip(err)
    if ratchet.returncode != 0:
        return skip(f"coverage ratchet failed ({_proc_error(ratchet)})", preserved=True)

    fc, err = _run_step(
        ["go", "run", "./cmd/featurecheck", "-matrix-json"],
        registry_root,
        env=env,
    )
    if err:
        return skip(err)
    if fc.returncode != 0:
        return skip(f"featurecheck -matrix-json failed ({_proc_error(fc)})", preserved=True)

    cached, err = _run_step([tasks_binary, "feature", "list"], tasks_dir)
    if err:
        return skip(err)
    if cached.returncode != 0:
        return skip(f"{tasks_binary} feature list failed ({_proc_error(cached)})", preserved=True)

    unsafe = unsafe_matrix_reason(fc.stdout, fc.stderr, cached.stdout, feature_id)
    if unsafe:
        return skip(unsafe, preserved=True)

    sync, err = _run_step(
        [tasks_binary, "feature", "sync", "--stdin"],
        tasks_dir,
        stdin=fc.stdout,
    )
    if err:
        return skip(err)
    if sync.returncode != 0:
        return skip(f"{tasks_binary} feature sync failed ({_proc_error(sync)})")

    _, err = _feature_result(sync.stdout, "sync")
    if err:
        return skip(f"{tasks_binary} {err}")
    return {"synced": True}


def publish_entry(path, expected, entry, after_publish=None):
    """Publish a complete entry atomically after every ticket is accounted for."""
    return publish_registry(path, expected, append_feature_entry(expected, entry), after_publish)


def apply_plan(plan, registry_path, tasks, log, *, registry_text, tasks_dir=None, registry_root=None):
    """Ensure tickets before publishing so an interrupted run can retry by key."""
    feature = plan["feature"]
    fid = feature["id"]
    targets = plan["targets"]
    if registry_path.read_bytes().decode("utf-8") != registry_text:
        raise RuntimeError("feature registry changed after planning; retry intake")
    server_full_id = None
    surface_assignments = {}
    held = []
    results = []

    for tplan in plan["tickets"]:
        target = tplan["target"]
        dep_server = server_full_id if target != SERVER_TARGET else None
        payload = ticket_payload(feature, tplan, server_full_id=dep_server)
        ensured = ensure_one_ticket(tasks, tplan["key"], payload, log)
        if ensured is None:
            held.append(tplan["key"])
            results.append({**tplan, "status": "held", "dependencies": payload["dependencies"]})
            if target == SERVER_TARGET:
                # Do not wire surface tickets when the server ticket is held.
                break
            continue
        results.append({
            **tplan,
            "status": "reused" if ensured["reused"] else "created",
            "method": ensured["method"],
            "ticketId": ensured["shortId"],
            "fullTicketId": ensured["fullTicketId"],
            "dependencies": payload["dependencies"],
        })
        if target == SERVER_TARGET:
            server_full_id = ensured["fullTicketId"]
        else:
            surface_assignments[target] = ensured["shortId"]

    release_membership = None
    if not held and plan["addToRelease"] and feature.get("release"):
        release_surfaces = set(feature.get("releaseBlock") or {})
        to_add = [
            r["fullTicketId"]
            for r in results
            if r.get("status") in ("created", "reused")
            and r["target"] != SERVER_TARGET
            and r["target"] in release_surfaces
        ]
        release_membership = add_tickets_to_release(tasks, fid, feature["release"], to_add)

    warnings = list(plan["warnings"])
    entry = format_feature_yaml(feature, targets, tickets=surface_assignments)
    matrix_sync = None
    if held:
        warnings.append("registry unchanged; resolve held tickets and retry")
    else:
        effective_tasks_dir = tasks_dir or getattr(tasks, "tasks_dir", None) or str(ROOT)
        effective_root = registry_root or str(ROOT)
        tasks_binary = getattr(tasks, "binary", "corvint-tasks")
        matrix_sync = publish_entry(
            registry_path,
            registry_text,
            entry,
            lambda: sync_feature_matrix(
                effective_tasks_dir, effective_root, tasks_binary=tasks_binary, feature_id=fid
            ),
        )
        if not matrix_sync.get("synced"):
            warnings.append(f"feature matrix sync skipped: {matrix_sync.get('reason', 'unknown error')}")

    return {
        "mode": "apply",
        "feature": feature,
        "warnings": warnings,
        "tickets": results,
        "held": held,
        "releaseMembership": release_membership,
        "matrixSync": matrix_sync,
        "yaml": entry,
    }


def print_dry_run(plan):
    f = plan["feature"]
    print(f"DRY RUN — feature intake: {f['id']}")
    print(f"  area:           {f['area']}")
    print(f"  title:          {f['title']}")
    print(f"  summary:        {f['summary']}")
    print(f"  adr:            {', '.join(f['adr'])}")
    print(f"  priority:       {f['priority']}")
    print(f"  release:        {f['release'] or '(none)'}")
    print(f"  requirementRef: {f['requirementRef']}")
    print(f"  addToRelease:   {'yes' if plan['addToRelease'] else 'no'}")
    if plan["warnings"]:
        print("\nWARNINGS:")
        for w in plan["warnings"]:
            print(f"  ! {w}")
    print("\nTARGET MATRIX:")
    ticket_by_target = {t["target"]: t for t in plan["tickets"]}
    for t in plan["targets"]:
        if t in ticket_by_target:
            tp = ticket_by_target[t]
            dep = f" depends={tp['dependsOnKeys'][0]}" if tp["dependsOnKeys"] else ""
            print(f"  {t:14s} applies      milestone={tp['milestone']:8s} key={tp['key']}{dep}")
        elif t in f["unsupported"]:
            print(f"  {t:14s} unsupported  {f['unsupported'][t]}")
        else:
            print(f"  {t:14s} undecided")
    print("\nPLANNED YAML ENTRY (testing/features.yaml):")
    print(format_feature_yaml(f, plan["targets"]))
    print("\nRe-run with --apply to write testing/features.yaml and ensure tickets.")


def print_apply_summary(result):
    f = result["feature"]
    state = "HELD" if result["held"] else "APPLIED"
    print(f"{state} — feature intake: {f['id']}")
    for w in result["warnings"]:
        print(f"  ! {w}")
    for t in result["tickets"]:
        if t["status"] == "held":
            print(f"  HOLD {t['key']}")
        else:
            dep = f" (depends on {t['dependencies'][0]['ticketId']})" if t.get("dependencies") else ""
            print(f"  {t['key']} -> {t['ticketId']} [{t['status']}, {t['method']}]{dep}")
    rm = result.get("releaseMembership")
    if rm:
        if rm.get("skipped"):
            print(f"  release membership: skipped ({rm['reason']})")
        else:
            print(f"  release {rm['target']}: added {len(rm['added'])} ticket(s)")
    ms = result.get("matrixSync")
    if ms is not None:
        if ms.get("synced"):
            print("  matrix sync: ok")
        else:
            print(f"  matrix sync: skipped ({ms.get('reason', 'unknown error')})")


def parse_args(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--id", required=True, dest="feature_id", help="feature id (lowercase kebab-case)")
    ap.add_argument("--area", required=True, help="feature area (e.g. playback, manage, api)")
    ap.add_argument("--summary", required=True, help="single-line feature summary")
    ap.add_argument("--title", help="optional ticket title base (defaults to humanized id)")
    ap.add_argument("--adr", action="append", help="ADR number(s), comma-separated or repeatable")
    ap.add_argument("--release", help="target release version X.Y or X.Y.Z")
    ap.add_argument("--priority", default="P2", choices=VALID_PRIORITIES, help="ticket priority (default: P2)")
    ap.add_argument("--applies", action="append", help="override inferred targets (comma-separated)")
    ap.add_argument("--include", action="append", help="add target(s) to inferred list (repeatable)")
    ap.add_argument("--exclude", action="append", help="exclude target as TARGET=REASON (repeatable)")
    ap.add_argument("--add-to-release", action="store_true", help="add created surface tickets to release membership")
    ap.add_argument("--apply", action="store_true", help="edit features.yaml and ensure tickets (default: dry run)")
    ap.add_argument("--json", action="store_true", dest="json_out", help="emit JSON plan/result on stdout")
    ap.add_argument("--tasks-dir", default=str(ROOT), help="directory corvint-tasks runs in (holds .taskman)")
    return ap.parse_args(argv)


def main(argv=None, tasks=None):
    args = parse_args(argv)
    registry_path = REGISTRY
    try:
        registry_text = registry_path.read_bytes().decode("utf-8")
        plan = build_plan(
            feature_id=args.feature_id,
            area=args.area,
            summary=args.summary,
            title=args.title,
            adrs=args.adr,
            release=args.release,
            priority=args.priority,
            applies_override=args.applies,
            includes=args.include,
            excludes=args.exclude,
            add_to_release=args.add_to_release,
            registry_text=registry_text,
        )
    except ValueError as exc:
        if args.json_out:
            print(json.dumps({"error": str(exc)}, indent=2))
        else:
            print(f"feature-intake: {exc}", file=sys.stderr)
        return 2

    if not args.apply:
        if args.json_out:
            out = {
                "mode": "dry-run",
                "feature": plan["feature"],
                "warnings": plan["warnings"],
                "tickets": plan["tickets"],
                "addToRelease": plan["addToRelease"],
                "yaml": format_feature_yaml(plan["feature"], plan["targets"]),
            }
            print(json.dumps(out, indent=2))
        else:
            print_dry_run(plan)
        return 0

    log = (lambda msg: print(msg, file=sys.stderr)) if args.json_out else print
    client = tasks if tasks is not None else Tasks(args.tasks_dir)
    result = apply_plan(plan, registry_path, client, log, registry_text=registry_text,
                        tasks_dir=args.tasks_dir, registry_root=ROOT)
    if args.json_out:
        print(json.dumps(result, indent=2))
    else:
        print_apply_summary(result)
    return 1 if result["held"] else 0


if __name__ == "__main__":
    sys.exit(main())
