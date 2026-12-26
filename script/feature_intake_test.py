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
        return {
            "outcome": "OK",
            "items": [{"ticketId": self._by_key[key], "status": "EXISTING" if reused else "CREATED"}],
        }

    def ticket_dependencies(self, ticket_id):
        return self.dependencies.get(ticket_id, [])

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
        self.expect_err("--add-to-release requires --release", add_to_release=True)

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

    def test_partial_retry_with_new_server_dependency_held(self):
        args = ["--id", "demo", "--area", "photo-backup", "--summary", "Demo.", "--apply", "--json"]
        for supports in (True, False):
            tasks = FakeTasks(supports_ensure=supports)
            with mock.patch.object(fi, "publish_entry", side_effect=InterruptedError):
                with self.assertRaises(InterruptedError):
                    self.run_cli(args, tasks)
            code, out, err = self.run_cli(args + ["--include", "server"], tasks)
            self.assertEqual(code, 1, err)
            self.assertTrue(json.loads(out)["held"])
            self.assertEqual(self.reg.read_text(), REGISTRY)
            self.mock_sync.assert_not_called()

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
            result = fi.ensure_one_ticket(tasks, key, {"title": "Foo"}, logs.append)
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


class MatrixSyncTest(unittest.TestCase):
    def test_sync_feature_matrix_success(self):
        matrix_payload = '{"profile":"taskman-feature-matrix/0","features":[]}\n'
        calls = []

        def fake_run(cmd, **kwargs):
            calls.append((cmd, kwargs))
            if cmd[0] == "go":
                return subprocess.CompletedProcess(cmd, 0, stdout=matrix_payload, stderr="SKIP absent\n")
            return subprocess.CompletedProcess(cmd, 0, stdout='{"outcome":"OK"}', stderr="")

        with mock.patch.object(fi.subprocess, "run", side_effect=fake_run):
            res = fi.sync_feature_matrix("/tasks/dir", "/repo/root")

        self.assertEqual(res, {"synced": True})
        self.assertEqual(len(calls), 2)
        go_cmd, go_kw = calls[0]
        self.assertEqual(go_cmd, ["go", "run", "./cmd/featurecheck", "-matrix-json"])
        self.assertEqual(go_kw["cwd"], "/repo/root")
        self.assertEqual(go_kw["env"]["GOWORK"], "off")
        ct_cmd, ct_kw = calls[1]
        self.assertEqual(ct_cmd, ["corvint-tasks", "feature", "sync", "--stdin"])
        self.assertEqual(ct_kw["cwd"], "/tasks/dir")
        self.assertEqual(ct_kw["input"], matrix_payload)

    def test_sync_feature_matrix_handles_missing_tools_and_errors(self):
        # Missing go binary
        with mock.patch.object(fi.subprocess, "run", side_effect=FileNotFoundError("go")):
            res = fi.sync_feature_matrix("/tasks", "/repo")
        self.assertFalse(res["synced"])
        self.assertIn("go not available", res["reason"])

        # featurecheck non-zero exit
        with mock.patch.object(
            fi.subprocess,
            "run",
            return_value=subprocess.CompletedProcess(["go"], 2, stdout="", stderr="parse error\n"),
        ):
            res = fi.sync_feature_matrix("/tasks", "/repo")
        self.assertFalse(res["synced"])
        self.assertIn("featurecheck -matrix-json failed", res["reason"])
        self.assertIn("parse error", res["reason"])

        # Missing corvint-tasks binary
        def missing_ct(cmd, **kwargs):
            if cmd[0] == "go":
                return subprocess.CompletedProcess(cmd, 0, stdout="{}", stderr="")
            raise FileNotFoundError("corvint-tasks")

        with mock.patch.object(fi.subprocess, "run", side_effect=missing_ct):
            res = fi.sync_feature_matrix("/tasks", "/repo")
        self.assertFalse(res["synced"])
        self.assertIn("corvint-tasks not available", res["reason"])

        # Older corvint-tasks without `feature sync`
        def old_ct(cmd, **kwargs):
            if cmd[0] == "go":
                return subprocess.CompletedProcess(cmd, 0, stdout="{}", stderr="")
            return subprocess.CompletedProcess(
                cmd,
                1,
                stdout='{"outcome":"ERROR","warnings":["unknown feature verb sync"]}',
                stderr="",
            )

        with mock.patch.object(fi.subprocess, "run", side_effect=old_ct):
            res = fi.sync_feature_matrix("/tasks", "/repo")
        self.assertFalse(res["synced"])
        self.assertIn("unknown feature verb sync", res["reason"])


if __name__ == "__main__":
    unittest.main()
