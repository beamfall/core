#!/usr/bin/env python3
"""Validate the rendered public proxy service, not YAML-shaped text."""

from __future__ import annotations

import json
import re
import sys
from pathlib import Path
from typing import Any


PROXY_SERVICE = "beamfall-proxy"
PROXY_NETWORK = "beamfall-proxy-net"
PROXY_SUBNET = "172.28.90.0/24"


def validate(document: Any) -> list[str]:
    errors: list[str] = []
    services = document.get("services") if isinstance(document, dict) else None
    if not isinstance(services, dict):
        return ["rendered Compose document has no services object"]

    proxy = services.get(PROXY_SERVICE)
    if not isinstance(proxy, dict):
        return [f"rendered Compose document has no services.{PROXY_SERVICE} object"]

    def exact(field: str, expected: Any, message: str) -> None:
        if proxy.get(field) != expected:
            errors.append(message)

    image = proxy.get("image")
    if not isinstance(image, str) or re.fullmatch(
        r"caddy:2\.[1-9][0-9]+\.[0-9]+(?:-alpine)?@sha256:[0-9a-f]{64}", image
    ) is None:
        errors.append("public proxy image must be a digest-pinned Caddy 2.10 or newer 2.x image")

    exact("profiles", ["public-bind"], "public proxy must require only the public-bind profile")
    exact("read_only", True, "public proxy root filesystem must be read-only")
    exact("cap_drop", ["ALL"], "public proxy must drop every Linux capability")
    exact("cap_add", ["NET_BIND_SERVICE"], "public proxy may add only NET_BIND_SERVICE")
    exact(
        "security_opt",
        ["no-new-privileges:true"],
        "public proxy must prohibit privilege escalation",
    )
    exact(
        "tmpfs",
        ["/tmp:rw,noexec,nosuid,nodev,size=16m,mode=1777"],
        "public proxy must have only bounded, non-executable /tmp scratch",
    )

    if proxy.get("privileged") is True:
        errors.append("public proxy must not be privileged")
    for field in (
        "configs",
        "devices",
        "device_cgroup_rules",
        "ipc",
        "pid",
        "secrets",
        "volumes_from",
    ):
        if proxy.get(field):
            errors.append(f"public proxy must not set {field}")
    if proxy.get("network_mode") == "host":
        errors.append("public proxy must not use host networking")
    if proxy.get("command") is not None or proxy.get("entrypoint") is not None:
        errors.append("public proxy must retain the pinned image command and entrypoint")
    environment = proxy.get("environment")
    if (
        not isinstance(environment, dict)
        or set(environment) != {"BEAMFALL_PUBLIC_HOST"}
        or not isinstance(environment.get("BEAMFALL_PUBLIC_HOST"), str)
        or not environment["BEAMFALL_PUBLIC_HOST"].strip()
    ):
        errors.append("public proxy may receive only its non-empty public hostname setting")

    expected_healthcheck = [
        "CMD",
        "caddy",
        "validate",
        "--config",
        "/etc/caddy/Caddyfile",
        "--adapter",
        "caddyfile",
    ]
    healthcheck = proxy.get("healthcheck")
    if (
        not isinstance(healthcheck, dict)
        or healthcheck.get("test") != expected_healthcheck
        or healthcheck.get("disable") is True
    ):
        errors.append("public proxy healthcheck must validate its effective Caddyfile")

    ports = proxy.get("ports")
    if not isinstance(ports, list):
        errors.append("public proxy must publish only HTTP 80 and HTTPS 443")
    else:
        exposed = {
            (port.get("target"), str(port.get("published")), port.get("protocol", "tcp"))
            for port in ports
            if isinstance(port, dict)
        }
        if exposed != {(80, "80", "tcp"), (443, "443", "tcp")}:
            errors.append(
                "public proxy must publish only TCP 80 and 443 (never administration port 2019)"
            )

    mounts = proxy.get("volumes")
    mount_contract: dict[str, tuple[str, str | None, bool]] = {}
    if isinstance(mounts, list):
        for mount in mounts:
            if not isinstance(mount, dict) or not isinstance(mount.get("target"), str):
                continue
            mount_contract[mount["target"]] = (
                str(mount.get("type", "")),
                str(mount["source"]) if mount.get("source") is not None else None,
                bool(mount.get("read_only", False)),
            )
    expected_mounts = {
        "/etc/caddy/Caddyfile": ("bind", "*/packaging/compose/Caddyfile", True),
        "/data": ("volume", "beamfall-caddy-data", False),
        "/config": ("volume", "beamfall-caddy-config", False),
    }
    if set(mount_contract) != set(expected_mounts):
        errors.append(
            "public proxy may mount only its Caddyfile and the /data and /config state volumes"
        )
    else:
        for target, (expected_type, expected_source, expected_read_only) in expected_mounts.items():
            actual_type, actual_source, actual_read_only = mount_contract[target]
            if actual_type != expected_type or actual_read_only != expected_read_only:
                errors.append(f"public proxy mount {target} has the wrong type or write policy")
            source_matches = actual_source == expected_source
            if expected_source is not None and expected_source.startswith("*/"):
                source_matches = bool(actual_source and actual_source.endswith(expected_source[1:]))
            if expected_source is not None and not source_matches:
                errors.append(f"public proxy mount {target} must use {expected_source}")

    networks = proxy.get("networks")
    if not isinstance(networks, dict) or set(networks) != {PROXY_NETWORK}:
        errors.append("public proxy must attach only to the fixed proxy network")

    beamfall = services.get("beamfall")
    if not isinstance(beamfall, dict):
        errors.append("rendered Compose document has no services.beamfall object")
    else:
        beamfall_networks = beamfall.get("networks")
        if not isinstance(beamfall_networks, dict) or set(beamfall_networks) != {PROXY_NETWORK}:
            errors.append("Beamfall must join only the fixed proxy network")
        beamfall_environment = beamfall.get("environment")
        if (
            not isinstance(beamfall_environment, dict)
            or beamfall_environment.get("BEAMFALL_KNOWN_PROXIES") != PROXY_SUBNET
        ):
            errors.append("Beamfall must trust exactly the fixed proxy subnet")

    top_networks = document.get("networks")
    proxy_network = top_networks.get(PROXY_NETWORK) if isinstance(top_networks, dict) else None
    ipam = proxy_network.get("ipam") if isinstance(proxy_network, dict) else None
    if not isinstance(ipam, dict) or ipam.get("config") != [{"subnet": PROXY_SUBNET}]:
        errors.append("proxy network IPAM must pin exactly the declared trusted subnet")
    return errors


def main(argv: list[str]) -> int:
    if len(argv) != 2:
        print(f"usage: {Path(argv[0]).name} RENDERED-COMPOSE.json", file=sys.stderr)
        return 2
    try:
        with Path(argv[1]).open(encoding="utf-8") as source:
            document = json.load(source)
    except (OSError, json.JSONDecodeError) as exc:
        print(f"public proxy compose check: cannot read rendered Compose JSON: {exc}", file=sys.stderr)
        return 2

    errors = validate(document)
    for error in errors:
        print(f"public proxy compose check: {error}", file=sys.stderr)
    return 1 if errors else 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
