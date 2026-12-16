#!/usr/bin/env python3
"""Adversarial tests for the rendered public proxy Compose contract."""

from __future__ import annotations

import copy
import unittest

from check_public_proxy_compose import validate


def valid_document() -> dict[str, object]:
    return {
        "services": {
            "beamfall": {
                "environment": {"BEAMFALL_KNOWN_PROXIES": "172.28.90.0/24"},
                "networks": {"beamfall-proxy-net": None},
            },
            "beamfall-proxy": {
                "image": "caddy:2.11.9-alpine@sha256:" + "a" * 64,
                "profiles": ["public-bind"],
                "read_only": True,
                "cap_drop": ["ALL"],
                "cap_add": ["NET_BIND_SERVICE"],
                "security_opt": ["no-new-privileges:true"],
                "tmpfs": ["/tmp:rw,noexec,nosuid,nodev,size=16m,mode=1777"],
                "command": None,
                "entrypoint": None,
                "environment": {"BEAMFALL_PUBLIC_HOST": "beamfall.invalid"},
                "healthcheck": {
                    "test": [
                        "CMD",
                        "caddy",
                        "validate",
                        "--config",
                        "/etc/caddy/Caddyfile",
                        "--adapter",
                        "caddyfile",
                    ]
                },
                "networks": {"beamfall-proxy-net": None},
                "ports": [
                    {"target": 80, "published": "80", "protocol": "tcp"},
                    {"target": 443, "published": "443", "protocol": "tcp"},
                ],
                "volumes": [
                    {
                        "type": "bind",
                        "source": "/checkout/packaging/compose/Caddyfile",
                        "target": "/etc/caddy/Caddyfile",
                        "read_only": True,
                    },
                    {"type": "volume", "source": "beamfall-caddy-data", "target": "/data"},
                    {"type": "volume", "source": "beamfall-caddy-config", "target": "/config"},
                ],
            },
        },
        "networks": {
            "beamfall-proxy-net": {
                "name": "fixture_beamfall-proxy-net",
                "ipam": {"config": [{"subnet": "172.28.90.0/24"}]},
            }
        },
    }


class PublicProxyComposeCheckTest(unittest.TestCase):
    def test_accepts_exact_proxy_contract(self) -> None:
        self.assertEqual(validate(valid_document()), [])

    def test_proxy_version_floor(self) -> None:
        for tag in ("2", "2-alpine", "2.9.9-alpine", "2.10.0-rc.1", "2.10.0"):
            with self.subTest(tag=tag):
                document = valid_document()
                services = document["services"]
                assert isinstance(services, dict)
                services["beamfall-proxy"]["image"] = f"caddy:{tag}@sha256:" + "a" * 64
                self.assertEqual(bool(validate(document)), tag != "2.10.0")

    def test_hardening_on_beamfall_cannot_cover_an_unhardened_proxy(self) -> None:
        document = valid_document()
        services = document["services"]
        assert isinstance(services, dict)
        beamfall = services["beamfall"]
        proxy = services["beamfall-proxy"]
        assert isinstance(beamfall, dict) and isinstance(proxy, dict)
        for field in ("read_only", "cap_drop", "cap_add", "security_opt", "tmpfs", "healthcheck"):
            beamfall[field] = proxy.pop(field)

        errors = validate(document)
        self.assertGreaterEqual(len(errors), 6)
        self.assertTrue(any("root filesystem" in error for error in errors))
        self.assertTrue(any("capability" in error for error in errors))
        self.assertTrue(any("healthcheck" in error for error in errors))

    def test_extra_proxy_attack_surfaces_are_rejected(self) -> None:
        for field, value, expected in (
            ("privileged", True, "privileged"),
            ("network_mode", "host", "host networking"),
            ("pid", "host", "pid"),
            ("devices", ["/dev/sda:/dev/sda"], "devices"),
            ("volumes_from", ["beamfall"], "volumes_from"),
            ("secrets", [{"source": "host-key"}], "secrets"),
        ):
            with self.subTest(field=field):
                document = copy.deepcopy(valid_document())
                services = document["services"]
                assert isinstance(services, dict)
                proxy = services["beamfall-proxy"]
                assert isinstance(proxy, dict)
                proxy[field] = value
                self.assertTrue(any(expected in error for error in validate(document)))

    def test_admin_port_and_extra_mount_are_rejected(self) -> None:
        document = valid_document()
        services = document["services"]
        assert isinstance(services, dict)
        proxy = services["beamfall-proxy"]
        assert isinstance(proxy, dict)
        ports = proxy["ports"]
        mounts = proxy["volumes"]
        assert isinstance(ports, list) and isinstance(mounts, list)
        ports.append({"target": 2019, "published": "2019", "protocol": "tcp"})
        mounts.append({"type": "bind", "source": "/", "target": "/host"})
        errors = validate(document)
        self.assertTrue(any("2019" in error for error in errors))
        self.assertTrue(any("may mount only" in error for error in errors))

    def test_unpinned_image_and_injected_environment_are_rejected(self) -> None:
        document = valid_document()
        services = document["services"]
        assert isinstance(services, dict)
        proxy = services["beamfall-proxy"]
        assert isinstance(proxy, dict)
        proxy["image"] = "caddy:latest"
        environment = proxy["environment"]
        assert isinstance(environment, dict)
        environment["LD_PRELOAD"] = "/data/injected.so"
        errors = validate(document)
        self.assertTrue(any("digest-pinned" in error for error in errors))
        self.assertTrue(any("hostname setting" in error for error in errors))

    def test_proxy_trust_linkage_must_match_the_fixed_network(self) -> None:
        cases = (
            ("missing membership", {}, "172.28.90.0/24", "172.28.90.0/24", "join only"),
            (
                "extra network",
                {"beamfall-proxy-net": None, "attacker-net": None},
                "172.28.90.0/24",
                "172.28.90.0/24",
                "join only",
            ),
            (
                "wrong allowlist",
                {"beamfall-proxy-net": None},
                "172.28.91.0/24",
                "172.28.90.0/24",
                "trust exactly",
            ),
            (
                "wrong subnet",
                {"beamfall-proxy-net": None},
                "172.28.90.0/24",
                "172.28.91.0/24",
                "IPAM",
            ),
        )
        for name, membership, allowlist, subnet, expected in cases:
            with self.subTest(name=name):
                document = valid_document()
                services = document["services"]
                networks = document["networks"]
                assert isinstance(services, dict) and isinstance(networks, dict)
                beamfall = services["beamfall"]
                proxy_network = networks["beamfall-proxy-net"]
                assert isinstance(beamfall, dict) and isinstance(proxy_network, dict)
                beamfall["networks"] = membership
                environment = beamfall["environment"]
                assert isinstance(environment, dict)
                environment["BEAMFALL_KNOWN_PROXIES"] = allowlist
                proxy_network["ipam"] = {"config": [{"subnet": subnet}]}
                self.assertTrue(any(expected in error for error in validate(document)))


if __name__ == "__main__":
    unittest.main()
