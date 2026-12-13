#!/usr/bin/env python3
"""Tests for release-deploy-manifests.py."""

from __future__ import annotations

import importlib.util
import hashlib
import json
import tempfile
import unittest
import xml.etree.ElementTree as ET
from pathlib import Path


MODULE_PATH = Path(__file__).with_name("release-deploy-manifests.py")
SPEC = importlib.util.spec_from_file_location("release_deploy_manifests", MODULE_PATH)
module = importlib.util.module_from_spec(SPEC)
assert SPEC and SPEC.loader
SPEC.loader.exec_module(module)

DIGEST = "sha256:" + "a" * 64
OTHER_DIGEST = "sha256:" + "b" * 64


class ReleaseDeployManifestsTests(unittest.TestCase):
    def setUp(self) -> None:
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name) / "repo"
        self.out = Path(self.tmp.name) / "out"
        for name, (template, placeholder) in module.TEMPLATES.items():
            path = self.root / template
            path.parent.mkdir(parents=True, exist_ok=True)
            if template.endswith(".xml"):
                path.write_text(
                    f"<Container>\n  <Repository>{placeholder}</Repository>\n</Container>\n",
                    encoding="utf-8",
                )
            else:
                path.write_text(
                    f"services:\n  beamfall:\n    image: {placeholder}\n", encoding="utf-8"
                )

    def render(self, digest: str = DIGEST) -> list[str]:
        return module.render(digest, "v1.2.3", self.out, self.root)

    def verify(self, digest: str = DIGEST) -> list[str]:
        return module.verify(digest, self.out)

    def rebind(self, name: str, content: str) -> None:
        # Rewrite a rendered manifest AND its recorded hash, so the assertion
        # under test is the content policy, not the tamper hash.
        (self.out / name).write_text(content, encoding="utf-8")
        binding_path = self.out / module.BINDING_NAME
        binding = json.loads(binding_path.read_text(encoding="utf-8"))
        binding["manifests"][name]["sha256"] = hashlib.sha256(content.encode()).hexdigest()
        binding_path.write_text(json.dumps(binding), encoding="utf-8")

    def assert_verify_error(self, expected: str, digest: str = DIGEST) -> None:
        errors = self.verify(digest)
        self.assertTrue(
            any(expected in error for error in errors),
            f"missing {expected!r} in {errors!r}",
        )

    def test_render_then_verify_round_trip(self) -> None:
        self.assertEqual([], self.render())
        self.assertEqual([], self.verify())
        pinned = f"{module.IMAGE_REPO}@{DIGEST}"
        for name in module.TEMPLATES:
            self.assertIn(pinned, (self.out / name).read_text(encoding="utf-8"))

    def test_binding_records_release_provenance_identity(self) -> None:
        self.assertEqual([], self.render())
        binding = json.loads((self.out / module.BINDING_NAME).read_text(encoding="utf-8"))
        self.assertEqual(DIGEST, binding["digest"])
        self.assertEqual(f"{module.IMAGE_REPO}@{DIGEST}", binding["image"])
        self.assertEqual("v1.2.3", binding["version"])
        self.assertEqual(sorted(module.TEMPLATES), sorted(binding["manifests"]))

    def test_render_rejects_malformed_digest(self) -> None:
        for digest in ("stable", "sha256:" + "a" * 63, "sha256:" + "A" * 64, ""):
            with self.subTest(digest=digest):
                self.assertTrue(any("malformed image digest" in e for e in self.render(digest)))

    def test_render_fails_closed_on_template_without_placeholder(self) -> None:
        template, _ = module.TEMPLATES["compose.cpu.yml"]
        (self.root / template).write_text(
            "services:\n  beamfall:\n    image: ghcr.io/beamfall/core:stable\n",
            encoding="utf-8",
        )
        errors = self.render()
        self.assertTrue(any("exactly one fail-closed image placeholder" in e for e in errors))

    def test_verify_rejects_wrong_digest(self) -> None:
        self.assertEqual([], self.render())
        self.assert_verify_error("is not the release digest", digest=OTHER_DIGEST)

    def test_verify_rejects_tampered_manifest(self) -> None:
        self.assertEqual([], self.render())
        path = self.out / "compose.cpu.yml"
        path.write_text(path.read_text(encoding="utf-8") + "# tampered\n", encoding="utf-8")
        self.assert_verify_error("does not match its recorded binding hash")

    def test_verify_rejects_tag_rollback(self) -> None:
        self.assertEqual([], self.render())
        self.rebind(
            "compose.cpu.yml",
            "services:\n  beamfall:\n    image: ghcr.io/beamfall/core:stable\n",
        )
        self.assert_verify_error("mutable tag reference")

    def test_verify_rejects_leftover_placeholder(self) -> None:
        self.assertEqual([], self.render())
        self.rebind(
            "unraid-beamfall-core.xml",
            f"<Container>\n  <Repository>{module.UNRAID_PLACEHOLDER}</Repository>\n</Container>\n",
        )
        self.assert_verify_error("leftover fail-closed placeholder")

    def test_verify_rejects_substituted_digest_in_manifest(self) -> None:
        self.assertEqual([], self.render())
        rendered = (self.out / "compose.cpu.yml").read_text(encoding="utf-8")
        self.rebind("compose.cpu.yml", rendered.replace(DIGEST, OTHER_DIGEST))
        self.assert_verify_error("image reference is not the release digest")

    def test_verify_rejects_substituted_binding_digest(self) -> None:
        self.assertEqual([], self.render())
        binding_path = self.out / module.BINDING_NAME
        binding = json.loads(binding_path.read_text(encoding="utf-8"))
        binding["digest"] = OTHER_DIGEST
        binding_path.write_text(json.dumps(binding), encoding="utf-8")
        self.assert_verify_error("binding digest")

    def test_verify_rejects_missing_manifest(self) -> None:
        self.assertEqual([], self.render())
        (self.out / "truenas-docker-compose.yaml").unlink()
        self.assert_verify_error("missing rendered manifest")

    def test_verify_rejects_missing_binding(self) -> None:
        self.assertEqual([], self.render())
        (self.out / module.BINDING_NAME).unlink()
        self.assert_verify_error("cannot read binding manifest")

    def test_cli_render_and_verify_exit_codes(self) -> None:
        argv = ["render", "--digest", DIGEST, "--version", "v1.2.3",
                "--out", str(self.out), "--root", str(self.root)]
        self.assertEqual(0, module.main(argv))
        self.assertEqual(0, module.main(["verify", "--digest", DIGEST, "--dir", str(self.out)]))
        self.assertEqual(
            1, module.main(["verify", "--digest", OTHER_DIGEST, "--dir", str(self.out)])
        )


class RepositoryTemplatesRenderTests(unittest.TestCase):
    """The committed source templates accept any BEAMFALL_IMAGE, so the
    digest guarantee lives in the rendered bundle (CORE-2188)."""

    def test_committed_templates_render_digest_only(self) -> None:
        root = MODULE_PATH.parent.parent
        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp)
            self.assertEqual([], module.render(DIGEST, "v1.2.3", out, root))
            self.assertEqual([], module.verify(DIGEST, out))
            pinned = f"{module.IMAGE_REPO}@{DIGEST}"
            for name in module.TEMPLATES:
                content = (out / name).read_text(encoding="utf-8")
                with self.subTest(name=name):
                    self.assertIn(pinned, content)
                    self.assertNotIn("BEAMFALL_IMAGE", content)
                    self.assertIsNone(module.TAG_REF_RE.search(content))

    def test_unraid_catalog_export_uses_bound_digest_and_public_paths(self) -> None:
        root = MODULE_PATH.parent.parent
        with tempfile.TemporaryDirectory() as tmp:
            bundle, out = Path(tmp) / "bundle", Path(tmp) / "catalog"
            self.assertEqual([], module.render(DIGEST, "v1.2.3", bundle, root))
            self.assertEqual([], module.export_unraid_catalog(DIGEST, bundle, "beamfall/unraid-templates", out, root))
            self.assertEqual([], module.verify(DIGEST, bundle))
            template = ET.parse(out / "beamfall-core.xml").getroot()
            profile = ET.parse(out / "ca_profile.xml").getroot()
            raw = "https://raw.githubusercontent.com/beamfall/unraid-templates/main"
            self.assertEqual(f"{module.IMAGE_REPO}@{DIGEST}", template.findtext("Repository"))
            self.assertEqual(f"{raw}/beamfall-core.xml", template.findtext("TemplateURL"))
            self.assertEqual(f"{raw}/beamfall-icon.png", template.findtext("Icon"))
            self.assertEqual(template.findtext("Icon"), profile.findtext("Icon"))
            self.assertTrue(profile.findtext("Profile", default="").strip())
            self.assertEqual((root / "LICENSE").read_bytes(), (out / "LICENSE").read_bytes())
            self.assertTrue((out / "beamfall-icon.png").read_bytes().startswith(b"\x89PNG\r\n\x1a\n"))
            self.assertTrue(module.export_unraid_catalog(DIGEST, bundle, "beamfall/unraid-templates", out, root))

    def test_unraid_catalog_export_refuses_unbound_template(self) -> None:
        root = MODULE_PATH.parent.parent
        with tempfile.TemporaryDirectory() as tmp:
            bundle, out = Path(tmp) / "bundle", Path(tmp) / "catalog"
            self.assertEqual([], module.render(DIGEST, "v1.2.3", bundle, root))
            template = bundle / "unraid-beamfall-core.xml"
            template.write_text(template.read_text(encoding="utf-8").replace(DIGEST, OTHER_DIGEST), encoding="utf-8")
            errors = module.export_unraid_catalog(DIGEST, bundle, "beamfall/unraid-templates", out, root)
            self.assertTrue(any("binding hash" in error for error in errors))
            self.assertFalse(out.exists())

    def test_unraid_template_can_install_without_gpu_passthrough(self) -> None:
        root = MODULE_PATH.parent.parent
        template = ET.parse(root / "packaging/unraid/beamfall-core.xml").getroot()
        self.assertRegex(template.findtext("Name", default=""), r"^[A-Za-z0-9][A-Za-z0-9_.-]+$")
        for device in template.findall("Config[@Type='Device']"):
            self.assertFalse(device.get("Default") or (device.text or "").strip())

    def test_unraid_catalog_template_meets_community_applications_rules(self) -> None:
        """Structural checks mirroring the CA submission rules (see packaging/unraid/README.md)."""
        root = MODULE_PATH.parent.parent
        with tempfile.TemporaryDirectory() as tmp:
            bundle, out = Path(tmp) / "bundle", Path(tmp) / "catalog"
            self.assertEqual([], module.render(DIGEST, "v1.2.3", bundle, root))
            self.assertEqual([], module.export_unraid_catalog(DIGEST, bundle, "beamfall/unraid-templates", out, root))
            template = ET.parse(out / "beamfall-core.xml").getroot()
        self.assertEqual("Container", template.tag)
        self.assertEqual("2", template.get("version"))
        for field in ("Name", "Repository", "Registry", "Support", "Project", "Overview", "Category", "WebUI",
                      "TemplateURL", "Icon"):
            self.assertTrue(template.findtext(field, default="").strip(), field)
        for field in ("Registry", "Support", "Project", "TemplateURL", "Icon"):
            self.assertTrue(template.findtext(field).startswith("https://"), field)
        self.assertTrue(template.findtext("Icon").endswith(".png"))
        self.assertEqual("false", template.findtext("Privileged"))
        # Category tokens are "Family" or "Family:Sub"; CA rejects unknown families.
        families = {"MediaApp", "MediaServer", "Tools", "Network", "Downloaders", "HomeAutomation", "Backup",
                    "Cloud", "Productivity", "Security", "GameServers", "Other", "Status", "Drivers"}
        for token in template.findtext("Category").split():
            self.assertIn(token.split(":")[0], families, token)
        required = ("Name", "Target", "Default", "Mode", "Description", "Type", "Display", "Required", "Mask")
        seen: set[tuple[str, str]] = set()
        for config in template.findall("Config"):
            with self.subTest(config=config.get("Name")):
                for attribute in required:
                    self.assertIsNotNone(config.get(attribute), attribute)
                self.assertIn(config.get("Type"), {"Port", "Path", "Variable", "Device", "Label"})
                self.assertIn(config.get("Display"), {"always", "always-hide", "advanced", "advanced-hide"})
                key = (config.get("Type"), config.get("Target"))
                self.assertNotIn(key, seen)
                seen.add(key)
        # Media mounts must stay read-only.
        for config in template.findall("Config[@Name='Media Directory']"):
            self.assertEqual("ro", config.get("Mode"))

    def test_compose_templates_use_their_mounted_transcode_scratch(self) -> None:
        root = MODULE_PATH.parent.parent
        for name, (template, _) in module.TEMPLATES.items():
            if name.endswith(".xml"):
                continue
            with self.subTest(name=name):
                content = (root / template).read_text(encoding="utf-8")
                self.assertIn('BEAMFALL_TRANSCODE_TMP: "${BEAMFALL_TRANSCODE_TMP-/transcode}"', content)
                self.assertRegex(content, r'(?m)^\s+- .*:/transcode"?$')


if __name__ == "__main__":
    unittest.main()
