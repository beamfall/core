#!/usr/bin/env bash
# DEC-8 internet-exposure posture gate.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."

fail=0

emit() {
  echo "internet-exposure gate: $1" >&2
  fail=1
}

expected='${BEAMFALL_HTTP_BIND:-127.0.0.1}:${BEAMFALL_HTTP_PORT:-2326}:2326'
for file in packaging/compose/compose.cpu.yml packaging/compose/compose.nvidia.yml packaging/compose/compose.intel-vaapi.yml; do
  if ! grep -Fq "$expected" "$file"; then
    emit "$file must publish Beamfall on loopback by default"
  fi
  if grep -Eq '^[[:space:]]*-[[:space:]]*"\$\{BEAMFALL_HTTP_PORT:-2326\}:2326"' "$file"; then
    emit "$file still contains the old all-interface copy-paste port mapping"
  fi
done

if ! python3 script/check_public_proxy_compose_test.py -q; then
  emit "public proxy rendered-contract adversarial selftest failed"
fi

if ! docker compose version >/dev/null 2>&1; then
  emit "Docker Compose is required to validate the rendered public proxy contract"
else
  compose_render="$(mktemp "${TMPDIR:-/tmp}/beamfall-public-compose.XXXXXX.json")"
  trap 'rm -f "$compose_render"' EXIT
  for hardware in cpu intel-vaapi nvidia; do
    if ! (
      unset BEAMFALL_PUBLIC_HTTP_BIND BEAMFALL_PUBLIC_HTTP_PORT \
        BEAMFALL_PUBLIC_HTTPS_BIND BEAMFALL_PUBLIC_HTTPS_PORT
      # Prove an ambient deployment value cannot widen the shipped overlay's
      # fixed trust boundary. The rendered-contract checker still requires the
      # exact 172.28.90.0/24 proxy bridge below.
      BEAMFALL_KNOWN_PROXIES='0.0.0.0/0' \
      BEAMFALL_IMAGE='ghcr.io/beamfall/core:gate@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa' \
        BEAMFALL_PUBLIC_HOST='beamfall.invalid' docker compose \
        -f "packaging/compose/compose.$hardware.yml" \
        -f packaging/compose/compose.public.yml \
        --profile public-bind config --format json
    ) >"$compose_render"; then
      emit "public $hardware Compose stack must render"
      continue
    fi
    if ! python3 script/check_public_proxy_compose.py "$compose_render"; then
      emit "rendered public $hardware Compose stack violates the proxy contract"
    fi
  done
fi
grep -q 'reverse_proxy beamfall:2326' packaging/compose/Caddyfile ||
  emit "public compose profile must reverse-proxy to the internal Beamfall service"

grep -q 'PublicMetrics[[:space:]]*bool' internal/config/config.go ||
  emit "internal/config/config.go must expose PublicMetrics"
grep -q 'RemoteEnrollmentEnabled:[[:space:]]*false' internal/store/console_config.go ||
  emit "remote enrollment must default to disabled"
grep -q 'TestRemoteEnrollmentDisabledByDefaultRefusesOffLAN' internal/pairing/remote_enrollment_test.go ||
  emit "remote enrollment default-off behavior must have a focused test"
grep -q 'loopbackRemote(r.RemoteAddr)' internal/server/server.go ||
  emit "the unauthenticated loopback-only control must reject non-loopback clients by default"
# GCR-012-H: /metrics no longer decides on proximity at all. A same-host proxy
# that neither declares itself nor adds a hop header is indistinguishable from a
# local client, so the credential is the only non-public path in.
grep -q 'metricsScrapeCredentialAccepted(r)' internal/server/metrics_credential.go ||
  emit "/metrics must require the scrape credential when the public opt-in is unset"
if grep -q 'requestIsLoopback' internal/server/metrics_credential.go; then
  emit "/metrics must not re-admit clients on proximity; the scrape credential is the only non-public path"
fi
grep -q -- '--profile public-bind' docs/security/runbooks/deploy.md ||
  emit "deploy docs must route public exposure through the hardened profile"
grep -q 'Caddy' docs/security/runbooks/deploy.md ||
  emit "deploy docs must describe TLS termination for the hardened profile"
grep -q 'BEAMFALL_PUBLIC_METRICS' docs/security/runbooks/metrics.md docs/security/runbooks/deploy.md docs/operations/runbook.md ||
  emit "metrics docs must mention BEAMFALL_PUBLIC_METRICS"
grep -q -- '--public-metrics' docs/security/runbooks/metrics.md docs/security/runbooks/deploy.md docs/operations/runbook.md ||
  emit "metrics docs must mention --public-metrics"

if [[ "$fail" -ne 0 ]]; then
  echo "==> internet-exposure gate FAILED (DEC-8)" >&2
  exit 1
fi

echo "internet-exposure gate: clean"
