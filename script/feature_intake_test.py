#!/usr/bin/env python3
"""Focused tests for script/feature-intake.py. No live store access."""
import fcntl
import importlib.util
import os
import threading
from concurrent.futures import ThreadPoolExecutor
import io
import json
import pathlib
import re
import subprocess
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

SCRIPT = pathlib.Path(__file__).resolve().parent / "feature-intake.py"
spec = importlib.util.spec_from_file_location("feature_intake", SCRIPT)
fi = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fi)

REGISTRY = """\
# Beamfall feature-coverage registry

schemaVersion: 1

targets: [server, web, tvos, androidtv, iphone, ipad, androidmobile, macos, windows]

fullParity: [web, macos, windows]

features:
  - id: existing-feature
    area: playback
    summary: Existing playback feature.
    adr: ["0001"]
    applies: [server, web]
    status: planned

# Evidence — GATE-TEST (2026-08-21)
# Command: make coverage-ratchet
"""


MALFORMED_REGISTRIES = (
    ("invalid status", lambda t: t.replace("status: planned", "status: typo", 1), "invalid status"),
    ("missing summary", lambda t: re.sub(r"    summary:.*\n", "", t, count=1), "missing required field(s): summary"),
    ("missing status", lambda t: re.sub(r"    status:.*\n", "", t, count=1), "missing required field(s): status"),
    ("empty applies", lambda t: re.sub(r"    applies:.*\n", "    applies: []\n", t, count=1), "missing required field(s): applies"),
    ("duplicate applies", lambda t: re.sub(r"    applies: \[(\w+)", r"    applies: [\1, \1", t, count=1), "duplicate applies"),
    ("duplicate schemaVersion", lambda t: t.replace("schemaVersion: 1\n", "schemaVersion: 1\nschemaVersion: 1\n", 1), "schemaVersion"),
    ("indented schemaVersion", lambda t: t.replace("features:\n", "features:\n  schemaVersion: 2\n", 1), "schemaVersion"),
    ("duplicate graphql field", lambda t: t.replace("    status: planned\n", "    status: planned\n    graphql: [switchProfile, switchProfile]\n", 1), "duplicate graphql field"),
    ("unbracketed graphql", lambda t: t.replace("    status: planned\n", "    status: planned\n    graphql: switchProfile\n", 1), "graphql must be a one-line flow list"),
    ("spaced tickets header", lambda t: t.replace("    status: planned\n", "    status: planned\n    tickets :\n      web: CORE-1\n", 1), "no space before the colon"),
    ("spaced unsupported header", lambda t: t.replace("    status: planned\n", "    status: planned\n    unsupported :\n      web: Reason\n", 1), "no space before the colon"),
)


LEADING_UNICODE_SPACES = ("\u00a0", "\u3000", "\u2003", "\u202f")


class FakeTasks:
    """In-memory mock of fi.Tasks covering ensure, create fallback, and release membership."""

    def __init__(
        self,
        supports_ensure=True,
        existing=None,
        dupes=None,
        intake_tickets=(),
        release_revision=3,
    ):
        self.supports_ensure = supports_ensure
        self.existing = dict(existing or {})
        self.dupes = list(dupes or [])
        self.intake_tickets = set(intake_tickets)
        self.release_revision = release_revision
        self.ensures = []
        self.creates = []
        self.release_shows = []
        self.release_adds = []
        self._by_key = {}
        self.dependencies = {}
        self.records = {}
        self.show_calls = []
        self._seq = 9000

    def _next_id(self):
        self._seq += 1
        return f"ticket:core:main:CORE-{self._seq}"

    def ensure(self, key, payload):
        self.ensures.append((key, payload))
        if not self.supports_ensure:
            return {
                "codes": ["MALFORMED"],
                "outcome": "ERROR",
                "warnings": ["unknown ticket verb `ensure`; run `corvint-tasks help`"],
            }
        reused = key in self._by_key
        if not reused:
            self._by_key[key] = self._next_id()
            self.dependencies[self._by_key[key]] = payload["dependencies"]
            self.records[self._by_key[key]] = dict(payload)
        return {
            "outcome": "OK",
            "items": [{"ticketId": self._by_key[key], "status": "EXISTING" if reused else "CREATED"}],
        }

    def ticket_record(self, ticket_id):
        self.show_calls.append(ticket_id)
        if ticket_id in self.records:
            return self.records[ticket_id]
        title = next((m[2] for ms in self.existing.values() for m in ms if m[0] == ticket_id), None)
        # Every stored ticket carries a priority; pre-existing ones use the CLI default.
        return {"title": title, "priority": "P2", "dependencies": self.dependencies.get(ticket_id, [])}

    def ticket_key(self, ticket_id):
        return next((key for key, tid in self._by_key.items() if tid == ticket_id), None)

    def tickets_with_key(self, key):
        if key in self.existing:
            return self.existing[key]
        return []

    def is_intake_ticket(self, ticket_id):
        return ticket_id in self.intake_tickets

    def create(self, request_id, payload, not_duplicate_of=()):
        self.creates.append((request_id, payload, tuple(not_duplicate_of)))
        if self.dupes and not not_duplicate_of:
            return {
                "outcome": "ERROR",
                "codes": ["DUPLICATE_ID"],
                "warnings": [f"DUPLICATE_ID: similar to {', '.join(self.dupes)}"],
            }
        tid = self._next_id()
        for line in payload["body"].splitlines():
            if line.startswith("Ledger key: "):
                key = line.split("Ledger key: ", 1)[1].strip()
                self._by_key[key] = tid
                self.dependencies[tid] = payload["dependencies"]
                self.records[tid] = dict(payload)
                self.existing[key] = [(tid, "OPEN", payload["title"])]
                break
        return {"outcome": "OK", "items": [{"ticketId": tid}]}

    def release_show(self, release):
        self.release_shows.append(release)
        return {"outcome": "OK", "items": [{"release": {"name": release, "revision": self.release_revision}}]}

    def release_membership_add(self, request_id, release, expected_revision, ticket_ids):
        self.release_adds.append((request_id, release, expected_revision, list(ticket_ids)))
        return {"outcome": "OK", "items": []}


class InferenceTest(unittest.TestCase):
    def plan(self, **kw):
        defaults = dict(
            feature_id="offline-downloads",
            area="playback",
            summary="Offline media downloads.",
            title=None,
            adrs=["0240"],
            release=None,
            priority="P2",
            applies_override=None,
            includes=None,
            excludes=None,
            add_to_release=False,
            registry_text=REGISTRY,
        )
        defaults.update(kw)
        return fi.build_plan(**defaults)

    def test_viewer_area_applies_all_targets(self):
        for area in ("playback", "browse", "a11y", "ux", "assets", "transport",
                     "plugin", "auth", "reveal", "l10n", "privacy", "client", "photos"):
            p = self.plan(area=area)
            self.assertEqual(
                p["feature"]["applies"],
                ["server", "web", "tvos", "androidtv", "iphone", "ipad", "androidmobile", "macos", "windows"],
                area,
            )
            self.assertEqual(p["feature"]["unsupported"], {})

    def test_manager_area_excludes_tv_and_phone(self):
        for area in ("manage", "console", "ops", "backup", "workflow", "onboarding", "ingest"):
            p = self.plan(area=area)
            self.assertEqual(p["feature"]["applies"], ["server", "web", "ipad", "macos", "windows"], area)
            self.assertEqual(
                sorted(p["feature"]["unsupported"]),
                ["androidmobile", "androidtv", "iphone", "tvos"],
                area,
            )

    def test_web_only_area_cites_owner_decision_for_full_parity(self):
        for area in ("marketing", "account"):
            p = self.plan(area=area)
            self.assertEqual(p["feature"]["applies"], ["web"], area)
            self.assertIn("(owner 2026-11-18)", p["feature"]["unsupported"]["macos"])
            self.assertIn("(owner 2026-11-18)", p["feature"]["unsupported"]["windows"])
            self.assertNotIn("server", p["feature"]["unsupported"])
            self.assertTrue(any("owner 2026-11-18" in w for w in p["warnings"]))

    def test_web_only_area_include_server_or_native_clears_inferred_exclusions(self):
        for area, inc, want_applies in (
            ("account", ["server"], ["server", "web"]),
            ("marketing", ["macos"], ["web", "macos"]),
        ):
            p = self.plan(area=area, includes=inc)
            self.assertEqual(p["feature"]["applies"], want_applies, (area, inc))
            self.assertEqual(p["feature"]["unsupported"], {}, (area, inc))
            self.assertFalse(any("owner 2026-11-18" in w for w in p["warnings"]), (area, inc))

        # Explicit exclusions still apply on top, with fullParity requiring an owner decision.
        p_non_parity = self.plan(area="account", includes=["server"], excludes=["tvos=No TV."])
        self.assertEqual(p_non_parity["feature"]["applies"], ["server", "web"])
        self.assertEqual(p_non_parity["feature"]["unsupported"], {"tvos": "No TV."})

        with self.assertRaisesRegex(ValueError, "owner decision"):
            self.plan(area="account", includes=["server"], excludes=["macos=No desktop."])

        p_parity = self.plan(
            area="account",
            includes=["server"],
            excludes=["macos=Desktop deferred (owner 2026-12-28)."],
        )
        self.assertEqual(p_parity["feature"]["applies"], ["server", "web"])
        self.assertEqual(
            p_parity["feature"]["unsupported"],
            {"macos": "Desktop deferred (owner 2026-12-28)."},
        )

    def test_mobile_only_area(self):
        p = self.plan(area="photo-backup")
        self.assertEqual(p["feature"]["applies"], ["iphone", "androidmobile"])
        self.assertEqual(p["feature"]["unsupported"], {})

    def test_server_only_area(self):
        for area in ("api", "integration"):
            p = self.plan(area=area)
            self.assertEqual(p["feature"]["applies"], ["server"])
            self.assertEqual(p["feature"]["unsupported"], {})
            self.assertEqual(len(p["tickets"]), 1)
            self.assertEqual(p["tickets"][0]["target"], "server")

    def test_unknown_area_defaults_to_server_plus_full_parity_with_warning(self):
        p = self.plan(area="experimental")
        self.assertEqual(p["feature"]["applies"], ["server", "web", "macos", "windows"])
        self.assertTrue(any("experimental" in w for w in p["warnings"]))

    def test_include_and_exclude_modify_inferred_targets(self):
        p = self.plan(
            area="manage",
            includes=["iphone"],
            excludes=["ipad=Desktop and web only for this workflow."],
        )
        self.assertIn("iphone", p["feature"]["applies"])
        self.assertNotIn("iphone", p["feature"]["unsupported"])
        self.assertNotIn("ipad", p["feature"]["applies"])
        self.assertEqual(
            p["feature"]["unsupported"]["ipad"],
            "Desktop and web only for this workflow.",
        )

    def test_applies_override_clears_inferred_unsupported(self):
        p = self.plan(area="manage", applies_override=["server,web"])
        self.assertEqual(p["feature"]["applies"], ["server", "web"])
        self.assertEqual(p["feature"]["unsupported"], {})

    def test_release_block_omits_parked_windows_for_1_0(self):
        p = self.plan(area="playback", release="1.0")
        self.assertNotIn("server", p["feature"]["releaseBlock"])
        self.assertNotIn("windows", p["feature"]["releaseBlock"])
        self.assertEqual(p["feature"]["releaseBlock"]["web"], "1.0")
        by_target = {t["target"]: t for t in p["tickets"]}
        self.assertEqual(by_target["web"]["milestone"], "v1-0")
        self.assertEqual(by_target["windows"]["milestone"], "post-1-0")

    def test_release_block_includes_windows_for_post_1_0(self):
        p = self.plan(area="playback", release="1.1")
        self.assertEqual(p["feature"]["releaseBlock"]["windows"], "1.1")
        by_target = {t["target"]: t for t in p["tickets"]}
        self.assertEqual(by_target["windows"]["milestone"], "post-1-0")


class ValidationTest(unittest.TestCase):
    def expect_err(self, pattern, **kw):
        defaults = dict(
            feature_id="new-feature",
            area="playback",
            summary="A summary.",
            title=None,
            adrs=["0240"],
            release=None,
            priority="P2",
            applies_override=None,
            includes=None,
            excludes=None,
            add_to_release=False,
            registry_text=REGISTRY,
        )
        defaults.update(kw)
        with self.assertRaisesRegex(ValueError, pattern):
            fi.build_plan(**defaults)

    def test_rejects_invalid_id(self):
        for bad in ("BadCase", "has_underscore", "-leading", "trailing-", "double--dash", "has space"):
            self.expect_err("invalid feature id", feature_id=bad)

    def test_rejects_duplicate_id(self):
        self.expect_err("duplicate feature id", feature_id="existing-feature")

    def test_rejects_unknown_target(self):
        self.expect_err("unknown target", applies_override=["server,linux"])
        self.expect_err("unknown target", includes=["visionos"])
        self.expect_err("unknown target", excludes=["visionos=Not planned."])

    def test_rejects_server_in_unsupported(self):
        self.expect_err("not a surface", excludes=["server=Client only."])

    def test_rejects_full_parity_exclusion_without_owner_decision(self):
        self.expect_err("owner decision", excludes=["macos=No desktop."])
        self.expect_err("owner decision", excludes=["windows=Later (owner 2026)."])
        # Dated owner decision passes.
        p = fi.build_plan(
            feature_id="new-feature",
            area="playback",
            summary="A summary.",
            title=None,
            adrs=["0240"],
            release=None,
            priority="P2",
            applies_override=None,
            includes=None,
            excludes=["windows=Deferred (owner 2026-12-25)."],
            add_to_release=False,
            registry_text=REGISTRY,
        )
        self.assertEqual(p["feature"]["unsupported"]["windows"], "Deferred (owner 2026-12-25).")

    def test_rejects_overlap_between_applies_and_unsupported(self):
        self.expect_err("both --include and --exclude", includes=["tvos"], excludes=["tvos=No TV."])
        self.expect_err("both applies and unsupported", applies_override=["server,tvos"], excludes=["tvos=No TV."])

    def test_rejects_invalid_release(self):
        self.expect_err("invalid --release", release="v1.0")
        self.expect_err("invalid --release", release="1")
        self.expect_err("invalid --release", release="1.0\n")
        self.expect_err("invalid --release", release="\uff11.\uff10")
        self.expect_err("invalid --release", release="\u0661.\u0660")
        self.expect_err("--add-to-release requires --release", add_to_release=True)

    def test_rejects_trailing_newline_in_id_and_area(self):
        self.expect_err("invalid feature id", feature_id="new-feature\n")
        self.expect_err("invalid area", area="playback\n")

    def test_rejects_line_separators_and_c0_controls_in_summary_title_and_exclude(self):
        unsafe = (
            "\n", "\r", "\v", "\f", "\x1c", "\x1d", "\x1e", "\x85", "\u2028", "\u2029",
            "\x00", "\x08", "\x1b", "\x1f",
        )
        for ch in unsafe:
            text = f"First{ch}Second"
            with self.subTest(ch=repr(ch)):
                self.expect_err(r"\A--summary must be single-line\Z", summary=text)
                self.expect_err(r"\A--title must be single-line\Z", title=text)
                self.expect_err(
                    r"\A--exclude reason for 'tvos' must be single-line\Z",
                    excludes=[f"tvos={text}"],
                )

    def test_allows_tab_and_valid_unicode_in_summary_title_and_exclude(self):
        for text in ("First\tSecond", "First\t# note", "Café — résumé 日本語 🎬"):
            with self.subTest(text=text):
                p = fi.build_plan(
                    feature_id="new-feature",
                    area="playback",
                    summary=text,
                    title=text,
                    adrs=["0240"],
                    release=None,
                    priority="P2",
                    applies_override=None,
                    includes=None,
                    excludes=[f"tvos={text}"],
                    add_to_release=False,
                    registry_text=REGISTRY,
                )
                self.assertEqual(p["feature"]["summary"], text)
                self.assertEqual(p["feature"]["title"], text)
                self.assertEqual(p["feature"]["unsupported"]["tvos"], text)

    def test_safe_request_id_respects_64_byte_limit(self):
        long_key = "feature:" + "a" * 80 + ":androidmobile"
        rid = fi.safe_request_id(long_key)
        self.assertLessEqual(len(rid.encode("utf-8")), 64)
        self.assertEqual(rid, fi.safe_request_id(long_key))
        short_key = "feature:offline-downloads:tvos"
        self.assertEqual(fi.safe_request_id(short_key), short_key)


class YamlAndCliTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.reg = pathlib.Path(self.tmp.name) / "features.yaml"
        self.reg.write_text(REGISTRY)
        self._orig_registry = fi.REGISTRY
        fi.REGISTRY = self.reg
        self._sync_patcher = mock.patch.object(fi, "sync_feature_matrix", return_value={"synced": True})
        self.mock_sync = self._sync_patcher.start()

    def tearDown(self):
        self._sync_patcher.stop()
        fi.REGISTRY = self._orig_registry
        self.tmp.cleanup()

    def run_cli(self, argv, tasks=None):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = fi.main(argv, tasks=tasks)
        return code, out.getvalue(), err.getvalue()

    def test_rejects_trailing_newline_and_unicode_release_before_side_effects(self):
        base = ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--apply"]
        cases = (
            (["--id", "demo\n", "--area", "playback", "--summary", "Demo.", "--apply"], "invalid feature id"),
            (["--id", "demo", "--area", "playback\n", "--summary", "Demo.", "--apply"], "invalid area"),
            (base + ["--release", "1.0\n"], "invalid --release"),
            (base + ["--release", "\uff11.\uff10"], "invalid --release"),
        )
        for argv, want_err in cases:
            with self.subTest(argv=argv):
                self.reg.write_text(REGISTRY)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(argv, tasks)
                self.assertEqual(code, 2)
                self.assertIn(want_err, err)
                self.assertEqual(self.reg.read_text(), REGISTRY)
                self.assertFalse(tasks.ensures)
                self.assertFalse(tasks.creates)
                self.mock_sync.assert_not_called()

    def test_rejects_unicode_separators_and_c0_before_side_effects(self):
        base = ["--id", "demo", "--area", "playback"]
        cases = (
            (base + ["--summary", "First\u2028Second", "--apply"], "--summary must be single-line"),
            (base + ["--summary", "Demo.", "--title", "First\u2029Second", "--apply"], "--title must be single-line"),
            (
                base + ["--summary", "Demo.", "--exclude", "tvos=First\u2028Second", "--apply"],
                "--exclude reason for 'tvos' must be single-line",
            ),
            (base + ["--summary", "First\x85Second", "--apply"], "--summary must be single-line"),
            (base + ["--summary", "First\x0bSecond", "--apply"], "--summary must be single-line"),
            (base + ["--summary", "First\x00Second", "--apply"], "--summary must be single-line"),
        )
        for argv, want_err in cases:
            with self.subTest(argv=argv):
                self.reg.write_text(REGISTRY)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(argv, tasks)
                self.assertEqual(code, 2)
                self.assertIn(want_err, err)
                self.assertEqual(self.reg.read_text(), REGISTRY)
                self.assertFalse(tasks.ensures)
                self.assertFalse(tasks.creates)
                self.mock_sync.assert_not_called()

    def test_malformed_registry_refused_before_any_write(self):
        args = ["--id", "shape-new", "--area", "api", "--summary", "Shape.", "--apply"]
        for name, mutate, want in MALFORMED_REGISTRIES:
            with self.subTest(case=name):
                text = mutate(REGISTRY)
                self.assertNotEqual(text, REGISTRY)
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(args, tasks)
                self.assertEqual(code, 2)
                self.assertIn(want, err)
                self.assertEqual(self.reg.read_text(), text)
                self.assertFalse(tasks.ensures or tasks.creates or tasks.release_adds)
                self.mock_sync.assert_not_called()

    def test_valid_graphql_with_inline_comment_is_preserved(self):
        text = REGISTRY.replace("    status: planned\n", "    status: planned\n    graphql: [switchProfile, listProfiles] # fields\n", 1)
        self.reg.write_text(text)
        code, _, err = self.run_cli(["--id", "gql-new", "--area", "api", "--summary", "Gql.", "--apply"], FakeTasks())
        self.assertEqual(code, 0, err)
        self.assertIn("    graphql: [switchProfile, listProfiles] # fields\n", self.reg.read_text())

    def test_unicode_space_cannot_fake_an_owner_decision(self):
        args = ["--id", "owner-new", "--area", "api", "--summary", "Owner.", "--apply"]

        def registry(entry):
            return REGISTRY.replace("    status: planned\n", f"    status: planned\n    unsupported:\n{entry}\n", 1)

        for name, entry in (("NBSP before comment", "      macos:\u00a0# (owner 2026-12-29)"),
                            ("ideographic space", "      macos:\u3000# (owner 2026-12-29)")):
            with self.subTest(refused=name):
                text = registry(entry)
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(args, tasks)
                self.assertEqual(code, 2)
                self.assertIn("has no reason", err)
                self.assertEqual(self.reg.read_text(), text)
                self.assertFalse(tasks.ensures or tasks.creates or tasks.release_adds)
                self.mock_sync.assert_not_called()
        for name, entry in (("plain", "      macos: Later (owner 2026-12-29) # note"),
                            ("quoted", '      macos: "Later (owner 2026-12-29)" # note'),
                            ("unicode space in value", "      macos:\u00a0Later (owner 2026-12-29)")):
            with self.subTest(accepted=name):
                self.reg.write_text(registry(entry))
                code, _, err = self.run_cli(args, FakeTasks())
                self.assertEqual(code, 0, err)

    def test_leading_unicode_space_on_a_structural_line_refused(self):
        args = ["--id", "lead-new", "--area", "api", "--summary", "Lead.", "--apply"]
        for space in LEADING_UNICODE_SPACES:
            for name, text in (
                ("decision header", REGISTRY.replace("    status: planned\n", f"    status: planned\n    {space}unsupported:\n      macos: Later\n", 1)),
                ("tickets header", REGISTRY.replace("    status: planned\n", f"    status: planned\n    {space}tickets:\n      web: CORE-1\n", 1)),
                ("status", REGISTRY.replace("    status: planned", f"    {space}status: typo", 1)),
                ("applies", REGISTRY.replace("    applies: [server, web]", f"    {space}applies: [server, web]", 1)),
                ("block entry", REGISTRY.replace("    status: planned\n", f"    status: planned\n    unsupported:\n    {space}  macos: Later\n", 1)),
            ):
                with self.subTest(space=hex(ord(space)), line=name):
                    self.reg.write_text(text)
                    self.mock_sync.reset_mock()
                    tasks = FakeTasks()
                    code, _, err = self.run_cli(args, tasks)
                    self.assertEqual(code, 2)
                    self.assertIn("non-canonical leading whitespace", err)
                    self.assertEqual(self.reg.read_text(), text)
                    self.assertFalse(tasks.ensures or tasks.creates or tasks.release_adds)
                    self.mock_sync.assert_not_called()

    def test_embedded_separator_refused_before_any_write(self):
        args = ["--id", "sep-new", "--area", "api", "--summary", "Sep.", "--apply"]
        for name, sep in (("CR", "\r"), ("VT", "\x0b"), ("FF", "\x0c"), ("NEL", "\x85"), ("LS", "\u2028")):
            with self.subTest(separator=name):
                text = REGISTRY.replace("fullParity: [web, macos, windows]",
                                        "fullParity: [web, macos, windows]" + sep + "# owner note", 1)
                self.reg.write_bytes(text.encode())
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(args, tasks)
                self.assertEqual(code, 2)
                self.assertIn("line separator featurecheck does not split on", err)
                self.assertEqual(self.reg.read_bytes(), text.encode())
                self.assertFalse(tasks.ensures or tasks.creates or tasks.release_adds)
                self.mock_sync.assert_not_called()
        for name, eol in (("LF", "\n"), ("CRLF", "\r\n")):
            with self.subTest(eol=name):
                self.reg.write_bytes(REGISTRY.replace("\n", eol).encode())
                code, _, err = self.run_cli(args, FakeTasks())
                self.assertEqual(code, 0, err)

    def test_scanner_target_mismatch_refused_before_any_write(self):
        args = ["--id", "scanner-new", "--area", "api", "--summary", "Scanner.", "--apply"]
        unknown = REGISTRY.replace("windows]", "windows, bogus] # commented", 1)
        missing = REGISTRY.replace("androidtv, iphone", "iphone", 1).replace("windows]", "windows] # commented", 1)
        for name, text, want in (("unknown", unknown, "unknown: bogus"), ("missing", missing, "missing: androidtv")):
            with self.subTest(case=name):
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(args, tasks)
                self.assertEqual(code, 2)
                self.assertIn("registry targets do not match scanner targets", err)
                self.assertIn(want, err)
                self.assertEqual(self.reg.read_text(), text)
                self.assertFalse(tasks.ensures or tasks.creates or tasks.release_adds)
                self.mock_sync.assert_not_called()
        with self.subTest(case="valid commented"):
            self.reg.write_text(REGISTRY.replace("windows]", "windows] # commented", 1))
            code, _, err = self.run_cli(args, FakeTasks())
            self.assertEqual(code, 0, err)
            self.assertIn("  - id: scanner-new\n", self.reg.read_text())

    def test_scanner_targets_come_from_the_real_scanner_source(self):
        real = (fi.ROOT / "testing" / "features.yaml").read_text()
        fi.check_scanner_targets(fi.parse_registry_meta(real)[0], fi.SCANNER_SOURCE)
        with tempfile.TemporaryDirectory() as directory:
            garbled = pathlib.Path(directory) / "main.go"
            garbled.write_text("package main\n")
            for source in (garbled, garbled.with_name("absent.go")):
                with self.subTest(source=source.name), self.assertRaisesRegex(ValueError, "scanner targets"):
                    fi.check_scanner_targets(["server"], source)

    def test_comment_cannot_hide_parity_or_duplicate_id(self):
        args = ["--id", "example", "--area", "manage", "--summary", "Demo.", "--apply"]
        for comment in ("", " # policy", " # only parity"):
            text = REGISTRY.replace("windows]", "windows]" + comment).replace(
                "existing-feature", "existing-feature" + comment)
            if comment == " # only parity":
                text = text.replace("windows]" + comment, "windows]", 1)
            self.reg.write_text(text)
            tasks = FakeTasks()
            code, _, err = self.run_cli(args + ["--exclude", "macos=Deferred"], tasks)
            self.assertEqual(code, 2)
            self.assertIn("owner decision", err)
            code, _, err = self.run_cli(["--id", "existing-feature", *args[2:]], tasks)
            self.assertEqual(code, 2)
            self.assertIn("duplicate feature id", err)
            self.assertEqual(self.reg.read_text(), text)
            self.assertFalse(tasks.ensures)

    def test_malformed_registry_metadata_rejected(self):
        base = REGISTRY.replace("fullParity: [web, macos, windows]", "")
        for bad in ("fullParity: web", "fullParity: [web,,windows]", "fullParity: [web]junk",
                    "fullParity: [bogus]", "fullParity: [web, web]", "fullParity: [server]",
                    "targets: [web]", "  - id: existing-feature extra"):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                fi.parse_registry_meta(base + bad)

    def test_unsupported_key_syntax_fails_before_ticket_creation(self):
        for key in ("fullParity", "targets", "id"):
            for quoted in (f'"{key}"', f"'{key}'"):
                with self.subTest(key=quoted):
                    text = REGISTRY.replace(key + ":", quoted + ":")
                    self.reg.write_text(text)
                    tasks = FakeTasks()
                    code, _, _ = self.run_cli([
                        "--id", "demo", "--area", "manage", "--summary", "Demo.", "--apply",
                    ], tasks)
                    self.assertEqual(code, 2)
                    self.assertEqual(self.reg.read_text(), text)
                    self.assertFalse(tasks.ensures)
        self.assertEqual(fi.parse_registry_meta(REGISTRY.replace("\n", "\r\n")), fi.parse_registry_meta(REGISTRY))

    def test_non_horizontal_whitespace_in_lists_fails_before_side_effects(self):
        cases = (
            ("targets", "targets: [server, web\u00a0, macos, windows]", "targets: [server, web, tvos, androidtv, iphone, ipad, androidmobile, macos, windows]"),
            ("fullParity", "fullParity: [web\u00a0, macos, windows]", "fullParity: [web, macos, windows]"),
            ("fullParity-nbsp-only", "fullParity: [\u00a0]", "fullParity: [web, macos, windows]"),
        )
        for label, bad_line, orig_line in cases:
            with self.subTest(case=label):
                text = REGISTRY.replace(orig_line, bad_line)
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, _ = self.run_cli([
                    "--id", "demo", "--area", "manage", "--summary", "Demo.", "--apply",
                ], tasks)
                self.assertEqual(code, 2)
                self.assertEqual(self.reg.read_text(), text)
                self.assertFalse(tasks.ensures)
                self.assertFalse(tasks.creates)
                self.mock_sync.assert_not_called()
        tabbed = (
            REGISTRY
            .replace(
                "targets: [server, web, tvos, androidtv, iphone, ipad, androidmobile, macos, windows]",
                "targets:\t[\tserver\t,\tweb\t,\ttvos\t,\tandroidtv\t,\tiphone\t,\tipad\t,\tandroidmobile\t,\tmacos\t,\twindows\t]\t",
            )
            .replace("fullParity: [web, macos, windows]", "fullParity:\t[\tweb\t,\tmacos\t,\twindows\t]\t")
        )
        self.assertEqual(fi.parse_registry_meta(tabbed), fi.parse_registry_meta(REGISTRY))
        empty_tabbed = REGISTRY.replace("fullParity: [web, macos, windows]", "fullParity: [\t]")
        self.assertEqual(fi.parse_registry_meta(empty_tabbed)[1], [])

    def test_interrupted_intake_requires_matching_server_links(self):
        args = ["--id", "demo", "--area", "photo-backup", "--summary", "Demo.", "--apply", "--json"]
        server = ["--include", "server"]
        for native in (True, False):
            # Native ensure may find a ticket after the initial search missed it.
            # The fallback finds the old body marker in the search itself.
            for first, retry in ((server, []), ([], server), ([], []), (server, server)):
                with self.subTest(native=native, first=first, retry=retry):
                    self.reg.write_text(REGISTRY)
                    self.mock_sync.reset_mock()
                    tasks = FakeTasks(supports_ensure=native)
                    with mock.patch.object(fi, "publish_entry", side_effect=InterruptedError):
                        with self.assertRaises(InterruptedError):
                            self.run_cli(args + first, tasks)
                    code, out, err = self.run_cli(args + retry, tasks)
                    data = json.loads(out)
                    if first != retry:
                        self.assertEqual(code, 1, err)
                        self.assertEqual(data["held"], ["feature:demo:iphone", "feature:demo:androidmobile"])
                        self.assertEqual(self.reg.read_text(), REGISTRY)
                        self.mock_sync.assert_not_called()
                    else:
                        self.assertEqual(code, 0, err)
                        self.assertEqual([t["status"] for t in data["tickets"]], ["reused"] * (3 if retry else 2))
                        self.assertIn("  - id: demo\n", self.reg.read_text())
                        self.mock_sync.assert_called_once()

    def test_interrupted_retry_verifies_target_release(self):
        base = ["--id", "demo", "--area", "photo-backup", "--summary", "Demo.", "--apply", "--json",
                "--add-to-release"]
        server = ["--include", "server"]
        for native in (True, False):
            for first, retry, ok in (("1.0", "2.0", False), ("1.0", "1.0", True),
                                     ("1.0", None, False), (None, "1.0", False)):
                for extra in ([], server):
                    with self.subTest(native=native, first=first, retry=retry, extra=extra):
                        self.reg.write_text(REGISTRY)
                        self.mock_sync.reset_mock()
                        tasks = FakeTasks(supports_ensure=native)

                        def argv(rel):
                            return base[:-1] + (["--release", rel, "--add-to-release"] if rel else []) + extra

                        with mock.patch.object(fi, "publish_entry", side_effect=InterruptedError):
                            with self.assertRaises(InterruptedError):
                                self.run_cli(argv(first), tasks)
                        tasks.show_calls.clear()
                        tasks.release_adds.clear()
                        code, out, err = self.run_cli(argv(retry), tasks)
                        if ok:
                            self.assertEqual(code, 0, err)
                            self.assertEqual(len(tasks.show_calls), len(set(tasks.show_calls)))
                            self.assertIn("  - id: demo\n", self.reg.read_text())
                            self.mock_sync.assert_called_once()
                        else:
                            self.assertEqual(code, 1, err)
                            self.assertTrue(json.loads(out)["held"])
                            self.assertEqual(self.reg.read_text(), REGISTRY)
                            self.mock_sync.assert_not_called()
                            self.assertEqual(tasks.release_adds, [])

    def test_interrupted_retry_holds_changed_or_missing_priority(self):
        def argv(priority):
            return ["--id", "demo", "--area", "playback", "--summary", "A", "--apply", "--json",
                    "--release", "1.0", "--add-to-release", "--priority", priority]

        for native in (True, False):
            for name, mutate, retry, ok in (
                ("changed", None, "P0", False),
                ("missing", lambda r: r.pop("priority"), "P3", False),
                ("matched", None, "P3", True),
            ):
                with self.subTest(native=native, case=name):
                    self.reg.write_text(REGISTRY)
                    self.mock_sync.reset_mock()
                    tasks = FakeTasks(supports_ensure=native)
                    with mock.patch.object(fi, "publish_entry", side_effect=InterruptedError):
                        with self.assertRaises(InterruptedError):
                            self.run_cli(argv("P3"), tasks)
                    tasks.release_adds.clear()
                    if mutate:
                        for record in tasks.records.values():
                            mutate(record)
                    stored = {tid: dict(r) for tid, r in tasks.records.items()}
                    code, out, err = self.run_cli(argv(retry), tasks)
                    if ok:
                        self.assertEqual(code, 0, err)
                        self.assertIn("  - id: demo\n", self.reg.read_text())
                        self.mock_sync.assert_called_once()
                    else:
                        self.assertEqual(code, 1, err)
                        self.assertTrue(json.loads(out)["held"])
                        self.assertEqual(self.reg.read_text(), REGISTRY)
                        self.mock_sync.assert_not_called()
                        self.assertEqual(tasks.release_adds, [])
                    # A retry never rewrites a stored ticket's priority.
                    self.assertEqual({tid: r.get("priority") for tid, r in tasks.records.items()},
                                     {tid: r.get("priority") for tid, r in stored.items()})

    def test_interrupted_retry_verifies_intake_owned_scope(self):
        def argv(area="playback", summary="A", *extra):
            return ["--id", "demo", "--area", area, "--summary", summary, "--apply", "--json",
                    "--release", "1.0", "--add-to-release", *extra]

        def interrupted(native, *extra):
            self.reg.write_text(REGISTRY)
            self.mock_sync.reset_mock()
            tasks = FakeTasks(supports_ensure=native)
            with mock.patch.object(fi, "publish_entry", side_effect=InterruptedError):
                with self.assertRaises(InterruptedError):
                    self.run_cli(argv("playback", "A", *extra), tasks)
            tasks.release_adds.clear()
            return tasks

        changes = {
            "area": argv("browse", "A"),
            "summary": argv("playback", "B"),
            "area and summary": argv("browse", "B"),
            "adr": argv("playback", "A", "--adr", "0001"),
        }
        for native in (True, False):
            for name, retry in changes.items():
                with self.subTest(native=native, change=name):
                    tasks = interrupted(native)
                    code, out, err = self.run_cli(retry, tasks)
                    self.assertEqual(code, 1, err)
                    self.assertTrue(json.loads(out)["held"])
                    self.assertEqual(self.reg.read_text(), REGISTRY)
                    self.mock_sync.assert_not_called()
                    self.assertEqual(tasks.release_adds, [])

            with self.subTest(native=native, change="unrelated notes, labels, dependencies"):
                tasks = interrupted(native)
                for tid, record in tasks.records.items():
                    record["body"] += "\nHuman note: Summary mentions A elsewhere."
                    record["labels"] = [*record["labels"], "human-label"]
                    record["dependencies"] = [
                        *record["dependencies"],
                        {"gateId": None, "obligation": "COMPLETED", "ticketId": "ticket:core:main:CORE-1"},
                    ]
                code, out, err = self.run_cli(argv(), tasks)
                self.assertEqual(code, 0, err)
                self.assertIn("  - id: demo\n", self.reg.read_text())
                self.mock_sync.assert_called_once()

            with self.subTest(native=native, change="missing scope line"):
                tasks = interrupted(native)
                for record in tasks.records.values():
                    record["body"] = record["body"].replace("Summary: A", "Summary:")
                code, out, err = self.run_cli(argv(), tasks)
                self.assertEqual(code, 1, err)
                self.assertEqual(self.reg.read_text(), REGISTRY)

            with self.subTest(native=native, change="extra requirementRefs on server and surface"):
                tasks = interrupted(native, "--include", "server")
                for record in tasks.records.values():
                    record["requirementRefs"] = [*record["requirementRefs"], "feature:unrelated"]
                code, out, err = self.run_cli(argv("playback", "A", "--include", "server"), tasks)
                self.assertEqual(code, 0, err)
                self.assertIn("  - id: demo\n", self.reg.read_text())
                self.mock_sync.assert_called_once()

            for target in ("server", "iphone"):
                for kind, value in (
                    ("empty", []),
                    ("missing", None),
                    ("malformed-dict", [{"bad": 1}]),
                    ("malformed-str", "feature:demo"),
                ):
                    with self.subTest(native=native, target=target, ref_change=kind):
                        tasks = interrupted(native, "--include", "server")
                        tid = tasks._by_key[f"feature:demo:{target}"]
                        if value is None:
                            tasks.records[tid].pop("requirementRefs", None)
                        else:
                            tasks.records[tid]["requirementRefs"] = value
                        code, out, err = self.run_cli(argv("playback", "A", "--include", "server"), tasks)
                        self.assertEqual(code, 1, err)
                        self.assertTrue(json.loads(out)["held"])
                        self.assertEqual(self.reg.read_text(), REGISTRY)
                        self.mock_sync.assert_not_called()
                        self.assertEqual(tasks.release_adds, [])

    def test_duplicate_override_requires_consistent_intake_marker(self):
        tasks = fi.Tasks(self.tmp.name)
        key = "feature:demo:server"
        marker = f"Ledger key: {key}"
        for record, allow in (
            ({"body": marker}, True),
            ({"externalKey": key, "body": "Manual ticket"}, False),
            ({"externalKey": "feature:other:server", "body": marker}, False),
        ):
            response = {"outcome": "OK", "items": [{"ticketId": "ticket:core:main:CORE-9001", "record": record}]}
            with self.subTest(record=record), mock.patch.object(tasks, "run", return_value=response):
                self.assertEqual(tasks.is_intake_ticket("CORE-9001"), allow)
                self.assertFalse(tasks.is_intake_ticket("CORE-9002"))

    def test_surface_retry_validates_persisted_dependency_identity(self):
        key = "feature:demo:iphone"
        surface = "ticket:core:main:CORE-9002"
        dep = "ticket:core:main:CORE-9001"
        manual = "ticket:core:main:CORE-9003"
        payload = {"title": "Demo (iPhone)", "dependencies": []}
        tasks = fi.Tasks(self.tmp.name)

        def shown(tid, record):
            return {"outcome": "OK", "items": [{"ticketId": tid, "record": record}]}

        def resolve(dependencies, response):
            records = {
                surface: shown(surface, {"title": payload["title"], "dependencies": dependencies}),
                dep: response,
                manual: shown(manual, {"body": "Manual prerequisite."}),
            }

            def show(cmd):
                self.assertEqual(cmd[:2], ["ticket", "show"])
                return records[cmd[2]]

            with mock.patch.object(tasks, "tickets_with_key", return_value=[(surface, "OPEN", payload["title"])]), \
                 mock.patch.object(tasks, "run", side_effect=show):
                logs = []
                result = fi.ensure_one_ticket(tasks, key, payload, logs.append)
                if not result:
                    self.assertTrue(logs[0].startswith(f"HOLD {key}:"), logs)
                return result

        for bad in (None, ["bad"], [{}], [{"ticketId": ""}], [{"ticketId": f" {dep} "}]):
            with self.subTest(dependencies=bad):
                self.assertIsNone(resolve(bad, None))

        links = [{"ticketId": manual}, {"ticketId": dep}]
        server = "feature:demo:server"
        for bad in (
            {"outcome": "ERROR"}, {"outcome": "OK", "items": []},
            shown(manual, {"body": ""}), shown(dep, None), shown(dep, {}),
            shown(dep, {"body": 123}), shown(dep, {"externalKey": ["bad"]}),
            shown(dep, {"externalKey": " feature:other:server "}),
            shown(dep, {"body": "Ledger key: "}),
            shown(dep, {"externalKey": "feature:other:server", "body": "Ledger key: feature:third:server"}),
            shown(dep, {"body": "Ledger key: feature:a:server\nLedger key: feature:b:server"}),
            shown(dep, {"externalKey": server, "body": "Edited body"}),
            shown(dep, {"body": f"Ledger key: {server}\nServer ticket."}),
        ):
            with self.subTest(response=bad):
                self.assertIsNone(resolve(links, bad))

        other = "feature:other:server"
        for record in ({"body": "Manual prerequisite."}, {"externalKey": other, "body": f"Ledger key: {other}"}):
            with self.subTest(unrelated=record):
                self.assertTrue(resolve(links, shown(dep, record))["reused"])

    def test_dry_run_does_not_modify_registry_or_call_tasks(self):
        tasks = FakeTasks()
        code, out, err = self.run_cli([
            "--id", "offline-downloads",
            "--area", "manage",
            "--summary", "Offline downloads for managers.",
            "--adr", "0240",
            "--release", "1.0",
        ], tasks=tasks)
        self.assertEqual(code, 0, err)
        self.assertEqual(self.reg.read_text(), REGISTRY)
        self.assertEqual(tasks.ensures, [])
        self.assertIn("DRY RUN", out)
        self.assertIn("feature:offline-downloads:server", out)
        self.assertIn("depends=feature:offline-downloads:server", out)

    def test_dry_run_json_output(self):
        code, out, _ = self.run_cli([
            "--id", "offline-downloads",
            "--area", "api",
            "--summary", "Server-only API.",
            "--json",
        ])
        self.assertEqual(code, 0)
        data = json.loads(out)
        self.assertEqual(data["mode"], "dry-run")
        self.assertEqual(data["feature"]["requirementRef"], "feature:offline-downloads")
        self.assertEqual(data["feature"]["applies"], ["server"])
        self.assertEqual(data["tickets"][0]["key"], "feature:offline-downloads:server")

    def test_apply_with_ensure_wires_server_dependency_and_release_membership(self):
        tasks = FakeTasks(supports_ensure=True, release_revision=7)
        code, out, err = self.run_cli([
            "--id", "offline-downloads",
            "--area", "manage",
            "--summary", "Offline downloads for managers.",
            "--adr", "0240",
            "--release", "1.0",
            "--add-to-release",
            "--apply",
            "--json",
        ], tasks=tasks)
        self.assertEqual(code, 0, err)
        data = json.loads(out)
        self.assertEqual(data["mode"], "apply")
        self.assertEqual(data["held"], [])

        # Server created first.
        self.assertEqual(tasks.ensures[0][0], "feature:offline-downloads:server")
        server_payload = tasks.ensures[0][1]
        self.assertEqual(server_payload["dependencies"], [])
        self.assertEqual(server_payload["requirementRefs"], ["feature:offline-downloads"])
        self.assertEqual(server_payload["labels"], ["feature-intake", "manage", "server", "surface-ledger"])

        server_full_id = data["tickets"][0]["fullTicketId"]
        # Every non-server surface depends on the full server ticket ID.
        for key, payload in tasks.ensures[1:]:
            self.assertEqual(
                payload["dependencies"],
                [{"gateId": None, "obligation": "COMPLETED", "ticketId": server_full_id}],
                key,
            )
            self.assertEqual(payload["requirementRefs"], ["feature:offline-downloads"])
            self.assertIn("feature-intake", payload["labels"])
            self.assertIn("surface-ledger", payload["labels"])

        # Release membership gets only non-server, non-parked release tickets (web, ipad, macos).
        self.assertEqual(len(tasks.release_adds), 1)
        _, rel_target, rel_rev, rel_ids = tasks.release_adds[0]
        self.assertEqual(rel_target, "1.0")
        self.assertEqual(rel_rev, 7)
        self.assertEqual(len(rel_ids), 3)
        self.assertNotIn(server_full_id, rel_ids)

        # YAML preserves DECISION_ORDER, excludes server from decision blocks, and stays before trailing comments.
        updated = self.reg.read_text()
        self.assertIn("  - id: offline-downloads\n", updated)
        self.assertLess(updated.index("  - id: offline-downloads"), updated.index("# Evidence — GATE-TEST"))
        self.assertLess(updated.index("    unsupported:"), updated.index("    tickets:"))
        self.assertLess(updated.index("    tickets:"), updated.index("    release:"))
        self.assertNotIn("      server:", updated)
        self.assertIn("      web: CORE-9002\n", updated)
        self.assertIn("      windows: CORE-9005\n", updated)
        self.assertIn('      web: "1.0"\n', updated)

    def test_legacy_exact_key_reuses_closed_and_holds_conflicts(self):
        key, tid = "feature:foo:web", "ticket:core:main:CORE-9012"
        for matches, reuse in [
            ([(tid, "CLOSED", "Foo")], True),
            ([(tid, "OPEN", "Different")], False),
            ([(tid, "OPEN", "Foo"), ("ticket:core:main:CORE-9013", "CLOSED", "Foo")], False),
        ]:
            tasks = FakeTasks(supports_ensure=False, existing={key: matches})
            logs = []
            result = fi.ensure_one_ticket(tasks, key, {"title": "Foo", "priority": "P2"}, logs.append)
            self.assertEqual(tasks.creates, [])
            if reuse:
                self.assertTrue(result["reused"])
                self.assertEqual(result["fullTicketId"], tid)
            else:
                self.assertIsNone(result)
                self.assertTrue(logs[0].startswith("HOLD "))

    def test_interruption_then_upgrade_reuses_closed_legacy_ticket(self):
        tasks = FakeTasks(supports_ensure=False)
        args = ["--id", "upgrade-demo", "--area", "manage", "--summary", "Upgrade.", "--apply", "--json"]
        create = tasks.create

        def lost_reply(*args, **kwargs):
            create(*args, **kwargs)
            raise KeyboardInterrupt

        with mock.patch.object(tasks, "create", lost_reply), self.assertRaises(KeyboardInterrupt):
            self.run_cli(args, tasks=tasks)
        self.assertEqual(self.reg.read_text(), REGISTRY)
        key = "feature:upgrade-demo:server"
        ticket, _, title = tasks.existing[key][0]
        tasks.existing[key] = [(ticket, "CLOSED", title)]
        tasks._by_key.clear()  # Legacy create did not set externalKey.
        tasks.ensures.clear()
        tasks.supports_ensure = True
        code, out, err = self.run_cli(args, tasks=tasks)
        self.assertEqual(code, 0, err)
        results = json.loads(out)["tickets"]
        self.assertEqual(results[0]["fullTicketId"], ticket)
        self.assertEqual(results[0]["status"], "reused")
        self.assertNotIn(key, [k for k, _ in tasks.ensures])
        self.assertTrue(all(r["dependencies"][0]["ticketId"] == ticket for r in results[1:]))

    def test_conflicting_external_key_and_marker_hold_without_writes(self):
        key = "feature:upgrade-demo:server"
        legacy = {"ticketId": "ticket:core:main:CORE-0001", "title": "Demo",
                  "record": {"body": "Ledger key: " + key}}
        native = {"ticketId": "ticket:core:main:CORE-0002", "title": "Demo",
                  "record": {"externalKey": key}}
        tasks = fi.Tasks(self.tmp.name)

        def search(args, **kwargs):
            self.assertEqual(args[:2], ["ticket", "search"])
            return {"outcome": "OK", "items": [legacy] if "--text" in args else [native]}

        with mock.patch.object(tasks, "run", search):
            self.assertIsNone(fi.ensure_one_ticket(tasks, key, {"title": "Demo"}, lambda _: None))

        legacy["record"]["externalKey"] = "feature:other:server"
        with mock.patch.object(tasks, "run", search):
            self.assertIsNone(fi.ensure_one_ticket(tasks, key, {"title": "Demo"}, lambda _: None))

    def test_competing_writers_lock_registry_directory_until_replace(self):
        start = threading.Barrier(2)
        original = pathlib.Path.replace

        def verify_lock(staged, target):
            directory = os.open(target.parent, os.O_RDONLY)
            try:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(directory, fcntl.LOCK_EX | fcntl.LOCK_NB)
            finally:
                os.close(directory)
            return original(staged, target)

        def publish(name):
            start.wait(timeout=5)
            try:
                fi.publish_entry(self.reg, REGISTRY, "  - id: " + name)
            except RuntimeError as exc:
                self.assertIn("registry changed", str(exc))
                return None
            return name

        with mock.patch.object(pathlib.Path, "replace", verify_lock), ThreadPoolExecutor(2) as pool:
            winners = [name for name in pool.map(publish, ["alpha", "beta"]) if name]
        self.assertEqual(len(winners), 1)
        self.assertEqual(self.reg.read_text(), fi.append_feature_entry(REGISTRY, "  - id: " + winners[0]))

    def test_retry_after_lost_ensure_response(self):
        args = ["--id", "intake-retry", "--area", "manage", "--summary", "Retry.", "--apply", "--json"]
        tasks = FakeTasks()
        original = tasks.ensure

        def interrupted(key, payload):
            response = original(key, payload)
            if key.endswith(":web"):
                raise KeyboardInterrupt
            return response

        with mock.patch.object(tasks, "ensure", interrupted), self.assertRaises(KeyboardInterrupt):
            self.run_cli(args, tasks=tasks)
        self.assertEqual(len(tasks._by_key), 2)
        self.assertEqual(self.reg.read_text(), REGISTRY)
        self.mock_sync.assert_not_called()
        code, out, err = self.run_cli(args, tasks=tasks)
        self.assertEqual(code, 0, err)
        tickets = json.loads(out)["tickets"]
        self.assertEqual([r["status"] for r in tickets], ["reused", "reused", "created", "created", "created"])
        self.assertEqual(tickets[1]["dependencies"][0]["ticketId"], "ticket:core:main:CORE-9001")
        self.assertEqual(self.reg.read_text().count("      web: CORE-9002"), 1)
        self.assertEqual(len(tasks._by_key), 5)

    def test_retry_preserves_concurrent_registry_edit(self):
        args = ["--id", "retry-edit", "--area", "api", "--summary", "Retry.", "--apply", "--json"]
        tasks = FakeTasks(supports_ensure=False)
        original = tasks.create
        concurrent = REGISTRY + "# Concurrent registry edit\n"

        def concurrent_edit(*args, **kwargs):
            result = original(*args, **kwargs)
            self.reg.write_text(concurrent)
            return result

        with mock.patch.object(tasks, "create", concurrent_edit), self.assertRaisesRegex(RuntimeError, "registry changed"):
            self.run_cli(args, tasks=tasks)
        self.assertEqual(self.reg.read_text(), concurrent)
        self.mock_sync.assert_not_called()
        code, out, err = self.run_cli(args, tasks=tasks)
        self.assertEqual(code, 0, err)
        self.assertEqual(json.loads(out)["tickets"][0]["status"], "reused")
        self.assertEqual(len(tasks.creates), 1)
        self.assertIn("# Concurrent registry edit", self.reg.read_text())

    def test_lf_to_crlf_concurrent_edit_is_rejected_byte_exact(self):
        args = ["--id", "eol-edit", "--area", "api", "--summary", "Eol.", "--apply", "--json"]
        tasks = FakeTasks(supports_ensure=False)
        original = tasks.create
        crlf = REGISTRY.replace("\n", "\r\n").encode()

        def concurrent_edit(*args, **kwargs):
            result = original(*args, **kwargs)
            self.reg.write_bytes(crlf)
            return result

        with mock.patch.object(tasks, "create", concurrent_edit), self.assertRaisesRegex(RuntimeError, "registry changed"):
            self.run_cli(args, tasks=tasks)
        self.assertEqual(self.reg.read_bytes(), crlf)
        self.mock_sync.assert_not_called()

    def test_apply_preserves_crlf_registry(self):
        crlf = REGISTRY.replace("\n", "\r\n")
        self.reg.write_bytes(crlf.encode())
        code, _, err = self.run_cli(["--id", "crlf-new", "--area", "api", "--summary", "Crlf.", "--apply"],
                                    tasks=FakeTasks())
        self.assertEqual(code, 0, err)
        data = self.reg.read_bytes()
        self.assertTrue(data.startswith(crlf.encode()[:200]))
        self.assertIn(b"  - id: crlf-new\r\n", data)
        self.assertNotIn(b"\n", data.replace(b"\r\n", b""))

    def test_retry_after_lost_release_response(self):
        args = ["--id", "release-retry", "--area", "manage", "--summary", "Retry.",
                "--release", "1.0", "--add-to-release", "--apply", "--json"]
        tasks = FakeTasks()
        with mock.patch.object(tasks, "release_membership_add", side_effect=KeyboardInterrupt) as add:
            with self.assertRaises(KeyboardInterrupt):
                self.run_cli(args, tasks=tasks)
        members = add.call_args.args[-1]
        self.assertEqual(len(members), 3)
        self.assertEqual(self.reg.read_text(), REGISTRY)
        observed = {"outcome": "OK", "items": [{"revision": "4", "ticketIds": members}]}
        with mock.patch.object(tasks, "release_show", return_value=observed):
            code, out, err = self.run_cli(args, tasks=tasks)
        self.assertEqual(code, 0, err)
        self.assertEqual(tasks.release_adds, [])
        self.assertTrue(json.loads(out)["releaseMembership"]["skipped"])
        self.assertIn("      web: CORE-9002", self.reg.read_text())

    def test_apply_fallback_to_ticket_create_and_idempotent_rerun(self):
        tasks = FakeTasks(supports_ensure=False)
        code, _, err = self.run_cli([
            "--id", "offline-downloads",
            "--area", "photo-backup",
            "--summary", "Background camera downloads.",
            "--adr", "0045",
            "--apply",
        ], tasks=tasks)
        self.assertEqual(code, 0, err)
        self.assertEqual(len(tasks.ensures), 2)  # Attempted ensure first.
        self.assertEqual(len(tasks.creates), 2)  # Fell back to create for iphone, androidmobile.
        self.assertEqual(tasks.creates[0][0], "feature:offline-downloads:iphone")
        self.assertEqual(tasks.creates[1][0], "feature:offline-downloads:androidmobile")
        self.assertEqual(tasks.creates[0][1]["dependencies"], [])

        # Re-running the fallback helper directly reuses the open ticket without creating duplicates.
        res = fi.ensure_one_ticket(
            tasks,
            "feature:offline-downloads:iphone",
            tasks.creates[0][1],
            lambda _: None,
        )
        self.assertTrue(res["reused"])
        self.assertEqual(res["shortId"], "CORE-9001")
        self.assertEqual(len(tasks.creates), 2)

        # CLI refuses duplicate feature id on second intake run.
        code2, _, err2 = self.run_cli([
            "--id", "offline-downloads",
            "--area", "photo-backup",
            "--summary", "Background camera downloads.",
            "--adr", "0045",
            "--apply",
        ], tasks=tasks)
        self.assertEqual(code2, 2)
        self.assertIn("duplicate feature id", err2)

    def test_apply_fallback_overrides_only_intake_duplicates_and_holds_others(self):
        tasks_own = FakeTasks(
            supports_ensure=False,
            dupes=["ticket:core:main:CORE-0200"],
            intake_tickets=["ticket:core:main:CORE-0200"],
        )
        code, _, err = self.run_cli([
            "--id", "dup-own",
            "--area", "api",
            "--summary", "Server API.",
            "--apply",
        ], tasks=tasks_own)
        self.assertEqual(code, 0, err)
        self.assertEqual(tasks_own.creates[-1][2], ("ticket:core:main:CORE-0200",))

        self.reg.write_text(REGISTRY)
        tasks_other = FakeTasks(
            supports_ensure=False,
            dupes=["ticket:core:main:CORE-0200", "ticket:core:main:CORE-0300"],
            intake_tickets=["ticket:core:main:CORE-0200"],
        )
        code2, out2, _ = self.run_cli([
            "--id", "dup-other",
            "--area", "manage",
            "--summary", "Manager feature.",
            "--apply",
        ], tasks=tasks_other)
        self.assertEqual(code2, 1)
        self.assertIn("HOLD feature:dup-other:server", out2)
        # No surface tickets created when server ticket was held.
        self.assertEqual(len(tasks_other.creates), 1)
        self.assertEqual(self.reg.read_text(), REGISTRY)

    def test_record_tickets_excludes_server(self):
        updated = fi.record_tickets(
            REGISTRY,
            {"existing-feature": {"server": "CORE-0001", "web": "CORE-0002"}},
            fi.parse_registry_meta(REGISTRY)[0],
        )
        self.assertNotIn("      server:", updated)
        self.assertIn("      web: CORE-0002\n", updated)

    def test_record_tickets_commented_layout_is_idempotent(self):
        text = REGISTRY.replace("  - id: existing-feature\n", "  - id: existing-feature  # note\n")
        targets = fi.parse_registry_meta(text)[0]
        adds = {"existing-feature": {"server": "CORE-1", "web": "CORE-2"}}
        block = "    tickets:  # c\n      # keep\n      macos: CORE-3\n"
        for lead in ("", "    # lead\n\n"):
            with self.subTest(lead=lead):
                seeded = text.replace(
                    "    status: planned\n", "    status: planned\n" + lead + block + "\n      # tail\n", 1)
                once = fi.record_tickets(seeded, adds, targets)
                self.assertEqual(once.count("    tickets:"), 1)
                self.assertIn("    tickets:  # c\n      # keep\n      web: CORE-2\n      macos: CORE-3\n\n      # tail\n", once)
                self.assertIn("# lead" if lead else "# note", once)
                self.assertNotIn("server: CORE-1", once)
                self.assertEqual(fi.record_tickets(once, adds, targets), once)

    def test_record_tickets_refuses_inline_tickets(self):
        bad = REGISTRY.replace("  - id: existing-feature\n", "  - id: existing-feature\n    tickets: {web: CORE-1}\n")
        with self.assertRaises(ValueError):
            fi.record_tickets(bad, {"existing-feature": {"web": "CORE-2"}}, fi.parse_registry_meta(REGISTRY)[0])

    def test_schema_version_rejected_before_mutation(self):
        for text in (
            REGISTRY.replace("schemaVersion: 1\n", ""),
            REGISTRY.replace("schemaVersion: 1", "# schemaVersion: 1"),
            REGISTRY.replace("schemaVersion: 1", "schemaVersion: 2"),
            REGISTRY.replace("schemaVersion: 1", "schemaVersion: x"),
        ):
            with self.subTest(text=text[:60]):
                self.reg.write_text(text)
                tasks = FakeTasks()
                code, out, err = self.run_cli(
                    ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--apply"], tasks=tasks)
                self.assertEqual(code, 2)
                self.assertIn("schemaVersion", err)
                self.assertEqual(tasks.creates, [])
                self.mock_sync.assert_not_called()
                self.assertEqual(self.reg.read_text(), text)

    def test_malformed_decision_blocks_rejected_before_side_effects(self):
        cases = (
            (
                REGISTRY.replace("    status: planned\n", "    status: planned\n    tickets: {web: CORE-123}\n"),
                "must be a block",
            ),
            (
                REGISTRY.replace(
                    "    status: planned\n",
                    "    status: planned\n    tickets:\n      web: CORE-1\n    tickets:\n      macos: CORE-2\n",
                ),
                "more than one tickets block",
            ),
            *(
                (
                    REGISTRY.replace(
                        "    status: planned\n",
                        f"    status: planned\n    {name}:\n      # comment only\n",
                    ),
                    f"empty {name} block",
                )
                for name in ("unsupported", "tickets", "release", "distributions")
            ),
        )
        for text, want_err in cases:
            with self.subTest(want_err=want_err):
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(
                    ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--apply"], tasks=tasks)
                self.assertEqual(code, 2)
                self.assertIn(want_err, err)
                self.assertEqual(tasks.ensures, [])
                self.assertEqual(tasks.creates, [])
                self.mock_sync.assert_not_called()
                self.assertEqual(self.reg.read_text(), text)

    def test_noncanonical_decision_header_indentation_rejected_before_side_effects(self):
        cases = (
            "      unsupported:\n        macos: Deferred\n",
            "  unsupported:\n    macos: Deferred\n",
            "   tickets:\n      web: CORE-1\n",
            "     tickets:\n      web: CORE-1\n",
            "      release:\n        web: 1.0\n",
            "  distributions:\n      web: [direct]\n",
            "      tickets: {web: CORE-1}\n",
        )
        for block in cases:
            text = REGISTRY.replace("    status: planned\n", "    status: planned\n" + block)
            with self.subTest(block=block):
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(
                    ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--apply"], tasks=tasks)
                self.assertEqual(code, 2)
                self.assertRegex(err, r"4 spaces|unsupported registry layout near")
                self.assertEqual(tasks.ensures, [])
                self.assertEqual(tasks.creates, [])
                self.mock_sync.assert_not_called()
                self.assertEqual(self.reg.read_text(), text)
                with self.assertRaises(ValueError):
                    fi.record_tickets(text, {}, fi.parse_registry_meta(text)[0])
                with self.assertRaisesRegex(ValueError, "4 spaces"):
                    fi.validate_decisions(text, *fi.parse_registry_meta(text)[:2])

        # Legitimate deeper entries in existing decision blocks and valid comments are preserved.
        valid_text = REGISTRY.replace(
            "    status: planned\n",
            "    status: planned\n"
            "      # unsupported: comment only\n"
            "    unsupported:\n"
            "      # comment inside block\n"
            "        macos: Deferred (owner 2026-12-29)\n",
        )
        self.assertEqual(fi.record_tickets(valid_text, {}, fi.parse_registry_meta(valid_text)[0]), valid_text)
        fi.validate_decisions(valid_text, *fi.parse_registry_meta(valid_text)[:2])

    def _decision_cases(self):
        def with_block(block):
            return REGISTRY.replace("    status: planned\n", "    status: planned\n" + block)
        return (
            (with_block("    tickets:\n      web: CORE-1\n      web: CORE-2\n"), "duplicate tickets surface"),
            (with_block("    release:\n      web: 1.0\n      web: 1.1\n"), "duplicate release surface"),
            (with_block("    unsupported:\n      web: no\n      web: nope\n"), "duplicate unsupported surface"),
            (with_block("    tickets:\n      web: broken\n"), "not a ticket ID"),
            (with_block("    tickets:\n      web: core-1\n"), "not a ticket ID"),
            (with_block("    tickets:\n      web: \"CORE-1\\n\"\n"), "not a ticket ID"),
            (with_block("    tickets:\n      web: # only comment\n"), "not a ticket ID"),
            (with_block("    tickets:\n      web: 'CORE-1\n"), "not a ticket ID"),
        )

    def test_duplicate_surface_and_invalid_ticket_rejected_before_side_effects(self):
        for text, want_err in self._decision_cases():
            with self.subTest(text=text[-60:]):
                self.reg.write_text(text)
                self.mock_sync.reset_mock()
                tasks = FakeTasks()
                code, _, err = self.run_cli(
                    ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--apply"], tasks=tasks)
                self.assertEqual(code, 2)
                self.assertIn(want_err, err)
                self.assertEqual(tasks.ensures, [])
                self.assertEqual(tasks.creates, [])
                self.mock_sync.assert_not_called()
                self.assertEqual(self.reg.read_text(), text)
                with self.assertRaises(ValueError):
                    fi.record_tickets(text, {}, fi.parse_registry_meta(text)[0])

    def test_commented_fake_owner_refused_before_side_effects(self):
        args = ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--apply"]
        fake = REGISTRY.replace("    status: planned\n", "    status: planned\n    unsupported:\n      macos: Later # (owner 2026-12-29)\n", 1)
        self.reg.write_text(fake)
        self.mock_sync.reset_mock()
        tasks = FakeTasks()
        code, _, err = self.run_cli(args, tasks=tasks)
        self.assertEqual(code, 2)
        self.assertIn("owner decision", err)
        self.assertEqual((tasks.ensures, tasks.creates), ([], []))
        self.mock_sync.assert_not_called()
        self.assertEqual(self.reg.read_text(), fake)
        ok = fake.replace("Later # (owner", '"Later (owner').replace("2026-12-29)", '2026-12-29)"', 1)
        fi.validate_decisions(ok, *fi.parse_registry_meta(ok)[:2])

    def test_valid_ticket_value_formats_accepted(self):
        values = ("CORE-1", '"CORE-1"', "'CORE-1'", "CORE-1  # note", '"CORE-1" # note', '"CORE\\x2d1"', '"\\u0043ORE-1"')
        for value in values:
            with self.subTest(value=value):
                text = REGISTRY.replace("    status: planned\n", f"    status: planned\n    tickets:\n      web: {value}\n")
                self.assertEqual(fi.record_tickets(text, {}, fi.parse_registry_meta(text)[0]), text)

    def test_valid_commented_decision_block_retained_on_apply(self):
        commented_block = (
            "    # lead comment\n"
            "    tickets:  # inline comment\n"
            "      # keep me\n"
            "      web: CORE-123\n"
        )
        text = REGISTRY.replace("    status: planned\n", "    status: planned\n" + commented_block)
        self.reg.write_text(text)
        tasks = FakeTasks()
        code, _, err = self.run_cli(
            ["--id", "demo", "--area", "playback", "--summary", "Demo.", "--adr", "0240", "--apply"], tasks=tasks)
        self.assertEqual(code, 0, err)
        self.assertTrue(tasks.ensures)
        updated = self.reg.read_text()
        self.assertIn(commented_block, updated)
        self.assertIn("  - id: demo\n", updated)

    def test_apply_records_matrix_sync_success_and_non_fatal_failure(self):
        tasks = FakeTasks(supports_ensure=True)
        code, out, err = self.run_cli([
            "--id", "sync-ok",
            "--area", "api",
            "--summary", "Sync succeeds.",
            "--adr", "0240",
            "--apply",
            "--json",
        ], tasks=tasks)
        self.assertEqual(code, 0, err)
        data = json.loads(out)
        self.assertEqual(data["matrixSync"], {"synced": True})
        self.assertFalse(any("matrix sync" in w for w in data["warnings"]))
        self.mock_sync.assert_called_once()

        self.reg.write_text(REGISTRY)
        self.mock_sync.reset_mock()
        self.mock_sync.return_value = {"synced": False, "reason": "unknown feature verb sync"}
        code2, out2, err2 = self.run_cli([
            "--id", "sync-warn",
            "--area", "api",
            "--summary", "Sync fails softly.",
            "--adr", "0240",
            "--apply",
            "--json",
        ], tasks=tasks)
        self.assertEqual(code2, 0, err2)
        data2 = json.loads(out2)
        self.assertEqual(data2["matrixSync"], {"synced": False, "reason": "unknown feature verb sync"})
        self.assertTrue(any("feature matrix sync skipped: unknown feature verb sync" in w for w in data2["warnings"]))

    def _assert_dir_locked(self, locked):
        fd = os.open(self.reg.parent, os.O_RDONLY)
        try:
            if locked:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
            else:
                fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
                fcntl.flock(fd, fcntl.LOCK_UN)
        finally:
            os.close(fd)

    def test_apply_cli_holds_directory_lock_during_sync_and_releases_on_error(self):
        def ok_sync(*args, **kwargs):
            self._assert_dir_locked(True)
            return {"synced": True}

        self.mock_sync.side_effect = ok_sync
        code, _, err = self.run_cli(
            ["--id", "lock-ok", "--area", "api", "--summary", "Ok.", "--apply"],
            tasks=FakeTasks(),
        )
        self.assertEqual(code, 0, err)
        self._assert_dir_locked(False)

        def fail_sync(*args, **kwargs):
            self._assert_dir_locked(True)
            raise RuntimeError("sync boom")

        self.mock_sync.side_effect = fail_sync
        with self.assertRaisesRegex(RuntimeError, "sync boom"):
            self.run_cli(
                ["--id", "lock-err", "--area", "api", "--summary", "Err.", "--apply"],
                tasks=FakeTasks(),
            )
        self._assert_dir_locked(False)

    def test_stale_publication_skips_callback(self):
        stale = REGISTRY + "# stale edit\n"
        self.reg.write_text(stale)
        cb = mock.Mock()
        with self.assertRaisesRegex(RuntimeError, "registry changed"):
            fi.publish_entry(self.reg, REGISTRY, "  - id: stale-feature", after_publish=cb)
        cb.assert_not_called()
        self.assertEqual(self.reg.read_text(), stale)


def feature_entries(features):
    return [
        {
            "featureId": fid,
            "surfaces": {
                t: cell if isinstance(cell, dict) else {"state": cell}
                for t, cell in surfaces.items()
            },
        }
        for fid, surfaces in features.items()
    ]


def matrix_json(features, /, **changes):
    names = sorted({t for surfaces in features.values() for t in surfaces})
    return json.dumps({
        "profile": "taskman-feature-matrix/0",
        "targets": names,
        "features": feature_entries(features),
        **changes,
    })


def feature_list_json(features, **changes):
    return json.dumps({
        "profile": "taskman-command-result/0",
        "command": ["feature", "list"],
        "outcome": "OK",
        "page": None,
        "items": feature_entries(features),
        **changes,
    })


RATCHET_CMD = ["go", "run", "./cmd/featurecheck", "-ratchet", "testing/feature-coverage-ratchet.json"]
MATRIX_CMD = ["go", "run", "./cmd/featurecheck", "-matrix-json"]
LIST_CMD = ["corvint-tasks", "feature", "list"]
SYNC_CMD = ["corvint-tasks", "feature", "sync", "--stdin"]


class MatrixSyncTest(unittest.TestCase):
    def run_sync(
        self,
        new_out,
        cached,
        *,
        matrix_stderr="",
        feature_id=None,
        ratchet_rc=0,
        ratchet_stderr="",
        matrix_rc=0,
        list_rc=0,
        list_stderr="",
        sync_rc=0,
        sync_out=feature_list_json({}, command=["feature", "sync"]),
    ):
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append((cmd, kwargs))
            if cmd == RATCHET_CMD:
                return subprocess.CompletedProcess(cmd, ratchet_rc, stdout="", stderr=ratchet_stderr)
            if cmd == MATRIX_CMD:
                return subprocess.CompletedProcess(cmd, matrix_rc, stdout=new_out, stderr=matrix_stderr)
            if cmd == LIST_CMD:
                return subprocess.CompletedProcess(cmd, list_rc, stdout=cached, stderr=list_stderr)
            if cmd == SYNC_CMD:
                return subprocess.CompletedProcess(cmd, sync_rc, stdout=sync_out, stderr="")
            raise AssertionError(f"unexpected subprocess command: {cmd!r}")

        with mock.patch.object(fi.subprocess, "run", side_effect=fake_run):
            res = fi.sync_feature_matrix("/tasks/dir", "/repo/root", feature_id=feature_id)
        return res, calls

    def assert_skipped(self, res, calls, text):
        self.assertFalse(res["synced"])
        self.assertIn(text, res["reason"])
        self.assertIn("cache preserved", res["reason"])
        self.assertEqual([c for c, _ in calls if c == SYNC_CMD], [])

    def test_complete_sync_checks_ratchet_exact_cli_and_sync_payload(self):
        cached = feature_list_json(
            {"a": {"server": {"state": "supported"}, "web": {"state": "planned", "ticketId": "CORE-4322"}}}
        )
        new = matrix_json(
            {"a": {"server": "supported", "web": "supported"}, "b": {"server": "planned", "web": "planned"}}
        )
        res, calls = self.run_sync(
            new,
            cached,
            matrix_stderr="featurecheck: sibling beamfall-web @ abc1234\n",
            feature_id="b",
        )
        self.assertEqual(res, {"synced": True})
        self.assertEqual([cmd for cmd, _ in calls], [RATCHET_CMD, MATRIX_CMD, LIST_CMD, SYNC_CMD])
        for cmd, kw in calls[:2]:
            self.assertEqual(kw["cwd"], "/repo/root", cmd)
            self.assertEqual(kw["env"]["GOWORK"], "off", cmd)
        self.assertEqual(calls[2][1]["cwd"], "/tasks/dir")
        self.assertEqual(calls[3][1]["cwd"], "/tasks/dir")
        self.assertEqual(calls[3][1]["input"], new)

    def test_empty_cached_feature_list_allows_initial_sync(self):
        new = matrix_json({"a": {"server": "planned", "web": "planned"}})
        res, calls = self.run_sync(new, feature_list_json({}), feature_id="a")
        self.assertEqual(res, {"synced": True})
        self.assertEqual([cmd for cmd, _ in calls], [RATCHET_CMD, MATRIX_CMD, LIST_CMD, SYNC_CMD])

    def test_ratchet_failure_skips_before_export_list_or_sync(self):
        res, calls = self.run_sync(
            matrix_json({"a": {"server": "supported"}}),
            feature_list_json({"a": {"server": "supported"}}),
            ratchet_rc=1,
            ratchet_stderr="featurecheck: missing sibling checkout:\n  web: sibling root(s) not found: ../beamfall-web\n",
        )
        self.assert_skipped(res, calls, "coverage ratchet failed")
        self.assertIn("../beamfall-web", res["reason"])
        self.assertEqual([cmd for cmd, _ in calls], [RATCHET_CMD])

    def test_incomplete_matrix_diagnostic_and_skip_stderr_preserve_cache(self):
        cached = feature_list_json({"a": {"web": {"state": "supported", "ticketId": "CORE-4322"}}})
        new = matrix_json({"a": {"web": "supported"}})
        for stderr in (
            "featurecheck: incomplete matrix export; absent scan roots: ../beamfall-apple-ui, ../beamfall-web\n",
            "SKIP /x/beamfall-apple-mobile-tv: root absent, tvos unassessable\n",
        ):
            with self.subTest(stderr=stderr):
                res, calls = self.run_sync(new, cached, matrix_stderr=stderr)
                self.assert_skipped(res, calls, "incomplete scan roots")

    def test_invalid_matrix_or_feature_list_responses_preserve_cache(self):
        valid_new = matrix_json({"a": {"server": "supported"}})
        valid_cached = feature_list_json({"a": {"server": "supported"}})

        single = {"a": {"server": "planned"}}
        duplicate = feature_entries(single) * 2
        bad_matrices = [
            "", "not json", "{}",
            matrix_json(single, profile="other"),
            matrix_json(single, targets=["server", "server"]),
            matrix_json(single, features=[]),
            matrix_json({"a": {"server": "bogus"}}),
            matrix_json(single, targets=["server", "web"]),
            matrix_json({"a": {"server": "planned", "web": "planned"}}, targets=["server"]),
            matrix_json(single, features=duplicate),
        ]
        for bad in bad_matrices:
            with self.subTest(bad_matrix=bad[:60]):
                res, calls = self.run_sync(bad, valid_cached)
                self.assert_skipped(res, calls, "")

        bad_lists = [
            ("invalid json", "garbage"),
            ("wrong profile matrix doc", matrix_json({"a": {"server": "supported"}})),
            ("error outcome", feature_list_json({}, outcome="ERROR", warnings=["store locked"])),
            ("wrong command", feature_list_json({}, command=("ticket", "list"))),
            ("truncated page", feature_list_json({}, page={"truncated": True})),
            ("malformed page", feature_list_json({}, page="bad")),
            ("items not list", feature_list_json({}, items={})),
            ("empty surfaces", feature_list_json({"a": {}})),
            ("invalid state", feature_list_json({"a": {"web": {"state": "unknown"}}})),
            ("duplicate featureId", feature_list_json({}, items=duplicate)),
        ]
        for label, bad in bad_lists:
            with self.subTest(bad_list=label):
                res, calls = self.run_sync(valid_new, bad)
                self.assert_skipped(res, calls, "")

        # Non-zero exit from `corvint-tasks feature list` preserves cache.
        res, calls = self.run_sync(
            valid_new,
            feature_list_json({}, outcome="ERROR", warnings=["unknown feature verb list"]),
            list_rc=1,
        )
        self.assert_skipped(res, calls, "unknown feature verb list")

    def test_missing_feature_surface_or_support_loss_preserves_cache(self):
        res, calls = self.run_sync(
            matrix_json({"a": {"server": "planned"}}),
            feature_list_json({"a": {"server": "planned"}, "b": {"server": "planned"}}),
        )
        self.assert_skipped(res, calls, "feature b would disappear")

        res, calls = self.run_sync(
            matrix_json({"a": {"server": "planned"}}),
            feature_list_json({"a": {"server": "planned", "web": "planned"}}),
        )
        self.assert_skipped(res, calls, "surface web of a would disappear")

        res, calls = self.run_sync(
            matrix_json({"a": {"server": "planned"}}),
            feature_list_json({}),
            feature_id="new",
        )
        self.assert_skipped(res, calls, "new feature new is missing")

        res, calls = self.run_sync(
            matrix_json({"a": {"web": "planned"}}),
            feature_list_json({"a": {"web": {"state": "supported", "ticketId": "CORE-4322"}}}),
        )
        self.assert_skipped(res, calls, "supported cell a/web would be lost")

    def test_sync_requires_successful_command_envelope(self):
        for response in (
            "", "not json", "null", "{}", '{"outcome":"OK"}', feature_list_json({}),
            feature_list_json({}, command=["feature", "sync"], profile="wrong"),
            feature_list_json({}, command=["feature", "sync"], items=None),
        ):
            with self.subTest(response=response):
                res, calls = self.run_sync(
                    matrix_json({"a": {"server": "planned"}}), feature_list_json({}), sync_out=response,
                )
                self.assertEqual(calls[-1][0], SYNC_CMD)
                self.assertFalse(res["synced"])
                self.assertNotIn("cache preserved", res["reason"])

    def test_handles_missing_tools_and_sync_errors(self):
        with mock.patch.object(fi.subprocess, "run", side_effect=FileNotFoundError("go")):
            res = fi.sync_feature_matrix("/tasks", "/repo")
        self.assertFalse(res["synced"])
        self.assertIn("go not available", res["reason"])

        res, calls = self.run_sync("", feature_list_json({}), matrix_rc=2, matrix_stderr="parse error\n")
        self.assert_skipped(res, calls, "featurecheck -matrix-json failed (parse error)")
        self.assertEqual([cmd for cmd, _ in calls], [RATCHET_CMD, MATRIX_CMD])

        def missing_ct(cmd, **kwargs):
            if cmd == RATCHET_CMD:
                return subprocess.CompletedProcess(cmd, 0, stdout="", stderr="")
            if cmd == MATRIX_CMD:
                return subprocess.CompletedProcess(cmd, 0, stdout=matrix_json({"f1": {"server": "planned"}}), stderr="")
            raise FileNotFoundError("corvint-tasks")

        with mock.patch.object(fi.subprocess, "run", side_effect=missing_ct):
            res = fi.sync_feature_matrix("/tasks", "/repo")
        self.assertFalse(res["synced"])
        self.assertIn("corvint-tasks not available", res["reason"])

        res, _ = self.run_sync(
            matrix_json({"f1": {"server": "planned"}}),
            feature_list_json({}),
            sync_rc=1,
            sync_out='{"outcome":"ERROR","warnings":["unknown feature verb sync"]}',
        )
        self.assertFalse(res["synced"])
        self.assertIn("unknown feature verb sync", res["reason"])

        res, _ = self.run_sync(
            matrix_json({"f1": {"server": "planned"}}),
            feature_list_json({}),
            sync_rc=0,
            sync_out='{"outcome":"ERROR","warnings":["write refused"]}',
        )
        self.assertFalse(res["synced"])
        self.assertIn("write refused", res["reason"])


class OwnerDateAndYamlTest(unittest.TestCase):
    def test_owner_regex_rejects_fullwidth_digits(self):
        self.assertTrue(fi.OWNER_DECISION_RE.search("n/a (owner 2026-01-02)"))
        self.assertIsNone(fi.OWNER_DECISION_RE.search("n/a (owner \uff12\uff10\uff12\uff16-01-02)"))

    def test_yaml_scalar_quotes_tab_before_hash(self):
        value = "no web (owner 2026-01-02)\t# note"
        out = fi.yaml_scalar(value)
        self.assertTrue(out.startswith('"'))
        self.assertEqual(json.loads(out), value)
        self.assertEqual(fi.yaml_scalar("plain reason (owner 2026-01-02)"), "plain reason (owner 2026-01-02)")

    def test_ticket_id_grammar_and_duplicate_extraction(self):
        self.assertEqual(fi.short_id("CORE-123"), "CORE-123")
        self.assertEqual(fi.short_id("ticket:core:main:CORE-123"), "CORE-123")
        self.assertEqual(
            fi.extract_ticket_ids({"items": [{"ticketId": "ticket:core:main:CORE-123"}]}),
            ("ticket:core:main:CORE-123", "CORE-123"),
        )
        bad_short = ("CORE-\uff11\uff12\uff13", "CORE-\u0661\u0662\u0663", "CORE-123\n", "CORE-123x", "xCORE-123")
        bad_full = (
            "ticket:core:main:CORE-\uff11\uff12\uff13",
            "ticket:core:main:CORE-\u0661\u0662\u0663",
            "ticket:core:main:CORE-123\n",
            "ticket:core:main:CORE-123x",
            "x ticket:core:main:CORE-123",
        )
        for token in bad_short + bad_full:
            with self.subTest(token=token):
                self.assertIsNone(fi.SHORT_TICKET_ID_RE.fullmatch(token))
                self.assertIsNone(fi.FULL_TICKET_ID_RE.fullmatch(token))
                with self.assertRaises(ValueError):
                    fi.short_id(token)
                with self.assertRaises(ValueError):
                    fi.extract_ticket_ids({"items": [{"ticketId": token}]})

        result = {
            "items": [{"ticketId": "ticket:core:main:CORE-101"}, *({"ticketId": t} for t in bad_full)],
            "warnings": [
                'similar to (ticket:core:main:CORE-101), [CORE-202]; "CORE-303". '
                "ignore CORE-\uff14\uff10\uff14 ticket:core:main:CORE-\uff15\uff10\uff15 "
                "CORE-606\nCORE-707x xCORE-808 CORE-909.txt "
                "ticket:core:main:CORE-111x foo/ticket:core:main:CORE-222",
            ],
        }
        self.assertEqual(
            fi.duplicate_matches(result),
            ["CORE-202", "CORE-303", "CORE-606", "ticket:core:main:CORE-101"],
        )


if __name__ == "__main__":
    unittest.main()
