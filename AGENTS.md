# AGENTS.md — Beamfall Core

The Beamfall media server: a generic, domain-agnostic media platform written from scratch in Go,
licensed under the GNU AGPL v3. Domain behavior (film and TV, music, podcasts, photos, audiobooks,
archives, karaoke) lives in plugins built on
[`github.com/beamfall/plugin-sdk`](https://github.com/beamfall/plugin-sdk).

> **This file is canonical.** `CLAUDE.md` is a symlink to it — edit `AGENTS.md`, never maintain a
> second copy.

> **Documentation:** keep public docs in `README.md`, `CONTEXT.md`, `CONTRIBUTING.md`, `SECURITY.md`,
> `docs/` and this file. When this repo is checked out inside the Beamfall multi-repo workspace, also
> follow `../DOCUMENTATION-GOVERNANCE.md` before adding, moving, or archiving any doc.

Run commands from the Core root unless a section names another directory. Check the
working tree first and preserve unrelated edits. Before editing, check [Corvint context](#corvint-context)
and, for behaviour changes, [OpenSpec](#spec-driven-changes-openspec).

## Layout

- `cmd/beamfall` — the server binary; `cmd/beamfall/bundles.go` lists the compiled-in plugin bundles.
- `internal/` — the modular monolith (app composition root, graph API, store and migrations,
  playback and FFmpeg, ingest, auth, backup, remote access, web UI under `internal/web/app`).
- `internal/conformance` — architecture, vocabulary, wire-contract and golden-corpus enforcement.
  If docs and tests disagree, the tests win.
- `contracts/` — cross-repository contract registry and published artifacts.
- `docs/` — architecture, API, glossary, design, operations and security docs; start at
  [`docs/README.md`](docs/README.md). Vocabulary lives in [`CONTEXT.md`](CONTEXT.md).
- `tools/gate/`, `Makefile`, `.github/workflows/` — gate and CI.

## Build and test

- `go build ./...` and `go test ./...` — use the Go toolchain required by `go.mod` with `GOWORK=off`; no `replace` directives.
- `make web-build` — builds the embedded web UI (run `npm --prefix internal/web/app ci` first).
- `make gate` — the full local gate (gofmt, vet, build, tests including architecture, vocabulary and
  golden checks, plus web lint, build and tests). Run it from a checkout with the sibling client
  repos beside it (`../beamfall-web` and the native repos), or set `BEAMFALL_SIBLINGS_ROOT` to a
  directory that holds them: the feature-coverage ratchet credits web cells from `beamfall-web`, and
  without it a web surface over its unticketed ceiling fails as a missing sibling checkout. Only
  core-only CI (the clean-checkout canary) sets `ALLOW_MISSING_NATIVE_REPOS=1`, which skips that
  ceiling and the native-repo checks, and skips cross-repo wire conformance when no workspace
  registry is found. It can hide a real unticketed regression, and release mode refuses it.

## Hard invariants

1. **The core platform is domain-agnostic.** Domain vocabulary lives in plugins only; the
   vocabulary firewall in `internal/conformance` enforces it.
2. **The wire entity is `Media`.** Domain names such as "Episode" or "Movie" are plugin display
   labels, never schema identifiers.
3. **Plugins contribute data against small fixed vocabularies** (archetypes, artwork slots,
   sections, sources, theme tokens). Plugins never add schema types, query strings or rendering code.
4. **Secrets live in platform secure stores or `0600` files, never in plaintext. No telemetry**
   unless explicitly opt-in and local-first.
5. **Destruction is recoverable by default.** Server-side trash ships on; all deletes route through
   audited server mutations.
6. **No entitlement, licensing or account code in the AGPL server.**
7. **Applied migrations are append-only.** Never edit files under `internal/store/migrate/`; their
   checksums are frozen and verified at startup and in tests.

## Conventions

- Format with `gofmt`; keep `go vet ./...` clean.
- Plugins are consumed as tagged module versions in `go.mod`; an uncommitted `go.work` is fine for
  local cross-repo work.
- Update `internal/conformance` goldens only through their documented regeneration commands.
- **Web UI (`internal/web/app/`):** Read [`internal/web/app/DESIGN-SYSTEM.md`](internal/web/app/DESIGN-SYSTEM.md)
  and [`internal/web/app/AGENTS.md`](internal/web/app/AGENTS.md) before modifying web UI. Reuse
  Tier 1–3 primitives and verify with the web conformance tests and colour-literal check.

## Focused checks

For prose-only changes, review the diff and verify affected links and commands.
For backend changes, build the affected target and run focused package tests.

## Keep the Beamfall feature roadmap current

For Beamfall work across Core and clients, start in Core. Match the affected features and
surfaces in [testing/features.yaml](testing/features.yaml) to `corvint-tasks feature show <id>`
and search for existing work with `corvint-tasks ticket search --requirement feature:<id>`.
Check titles too, since older tickets may lack feature links. Use feature intake for missing
features and reuse the ticket for the same outcome.

As scope changes and before handoff or completion, update the affected Corvint Tasks tickets
with feature references, progress, blockers and verification evidence by surface. Distinguish
previews, merged work and release evidence. A closed ticket alone cannot prove device support.

When coverage changes, update the registry. Verify that all client and shared UI test
sources are present and record the source commits on the ticket. Even a full checkout
can lack newer preview proofs. If inputs are missing, validation fails or a cell disappears
or loses support, preserve the live matrix and resolve the discrepancy before importing.

Refresh the matrix from the Core checkout being measured with `jq` available.
Set `exporter_src` to a clean Core checkout whose `cmd/featurecheck` supports
`-matrix-json` (use the
[verified exporter revision](https://github.com/beamfall/core/tree/387fb2121ce4fc9e2b6e2c868341f2771bae49b7/cmd/featurecheck)
until that flag reaches main). Only the tool is built there. The ratchet and export both
read the current checkout.

```sh
(
  set -eu
  GOWORK=off make coverage-ratchet
  tmp=$(mktemp -d)
  trap 'command rm -f "$tmp/featurecheck" "$tmp/matrix.json" "$tmp/current.json" && rmdir "$tmp"' EXIT
  (cd "$exporter_src" && GOWORK=off go build -o "$tmp/featurecheck" ./cmd/featurecheck)
  "$tmp/featurecheck" -matrix-json >"$tmp/matrix.json"
  corvint-tasks feature list >"$tmp/current.json"
  jq -e --slurpfile current "$tmp/current.json" '
    INDEX(.features[]; .featureId) as $next
    | [$current[0].items[] | .featureId as $id | .surfaces | to_entries[]
       | $next[$id].surfaces[.key].state as $new
       | select($new == null or (.value.state == "supported" and $new != "supported"))
       | "\($id)@\(.key)"]
    | if length == 0 then true else error("Check lost coverage for " + join(", ")) end
  ' "$tmp/matrix.json" >/dev/null
  corvint-tasks feature sync --stdin <"$tmp/matrix.json"
  corvint-tasks feature list --summary
)
```

Read back the affected feature states and ticket references. Report stale links or a failed
refresh on the owning ticket. Ticket-only updates need no reimport.

## Corvint context

Before editing, read `corvint context --path <path>` or `corvint impact <path>...`; before choosing tests,
run `corvint affected --base <origin/main sha>`. If coverage is incomplete, inspect the
changed paths, widen the checks and report remaining uncertainty. Inspect selected
commands before running them.

`corvint test --base <sha>` runs that set with the
commands declared in `.corvint/test-commands.json`. **Iterate** with `make gate-affected
[BASE=<sha>]`: that `corvint test` set (a `FALLBACK` prints its reason and runs the full Go suite),
then `make gate-preflight`; BASE defaults to the merge-base with main. **Verify:** `make gate` (a
`gate-affected` or narrowed `corvint test` PASS is not a gate PASS).

`.corvint/test-read-scopes.json` lists packages whose tests read nothing in the repo beyond their own
directory and the paths given, so unrelated changes skip them. A test there that starts reading another
repo path needs that path declared. Declare a package first, then check it with
`CORVINT_SRC=<corvint checkout> script/test-read-scopes.sh [package-dir...]`; the confined half needs
Linux.

## Spec-driven changes (OpenSpec)

New or changed behaviour needs an OpenSpec change in `openspec/changes/<id>/` committed before the
code: `proposal.md` (naming the `CORE` ticket), the spec delta and `tasks.md`. A fix that restores
an existing requirement or ADR cites it instead. Tickets stay the work queue; `tasks.md` is a
checklist. Existing ADRs and `docs/` stay canonical; do not backfill specs. Run
`openspec validate --all --strict` before review. When only the archive and gate tasks are left, run
`openspec archive <id> --yes`, validate again and commit, before the final review and gate, so the
archive lands in the same PR. If a change spans several PRs, archive it in the last one. Agent
commands are generated per checkout with `openspec update`.

## Contributing and license

- Licensed under the GNU AGPL v3 (`LICENSE`). Preserve license headers and third-party notices
  (`NOTICE`); trademark use is covered by `TRADEMARKS.md`.
- External contributions need an accepted Beamfall Contributor License Agreement first: see
  `CONTRIBUTING.md` and `CLA.md`. Report vulnerabilities as described in `SECURITY.md`, not in
  public issues.
