# Web text-expansion release gate (GCR-011-C-WEB)

The real-browser arm of the text-expansion gate the binding spec
[`docs/design/text-expansion-gate.md`](../design/text-expansion-gate.md) requires (ADR-0034
Decision 8). `make gate` keeps the jsdom arm (`src/areas/a11y/text-expansion.test.tsx`); the
release gate runs this one.

## Run it

```sh
make web-text-expansion-gate
```

`make release-gate` runs it after `web-e2e-full`, and the release workflow runs it in the
`web-e2e-full` job, so its record ships in the `release-gate-web-e2e-evidence` artifact.

## What it does

1. **Pseudo build.** `vite build --mode pseudo-stress` into a private temp directory, never
   `internal/web/app-dist`. In that mode `t()` (`src/lib/i18n.tsx`) and `displayString()`
   (`src/lib/display.ts`) pass every keyed and manifest value through `expandText()` at the
   `STRESS` ratio (2.0): accented, padded and bracketed `⟦ … ⟧`. Expansion happens after ICU
   formatting and locale resolution, so placeholders and plural syntax are never touched.
2. **No production switch.** Vite replaces `import.meta.env.MODE` at build time, so the normal
   build folds the check to the plain value and drops the pseudo module. The gate builds the
   normal bundle too and fails if it carries the `⟦` marker. There is no query, storage or
   runtime toggle.
3. **Chromium run.** `script/web-ui-e2e-full.sh --project text-expansion --project
   text-expansion-stress` against a fresh `go build` of the server. The `text-expansion-stress`
   project exists only when `BEAMFALL_WEB_PSEUDO_DIST` names the pseudo bundle; the spec serves
   that bundle in place of the embedded one under `/web/` while the server answers the API and
   sends the shell's real headers (CSP included). Service workers are blocked.
4. **Evidence.** A JSON record in `$AGENT_EVIDENCE_DIR/web-text-expansion-gate/` (default
   `.agent-evidence/`): command, commit, dirty-path count, SHA-256 of the pseudo bundle, the
   five-surface matrix, the fixture results, the Playwright exit status and `PASS`/`FAIL`. A
   surface missing from the report counts as a failure.

## The oracle (`internal/web/app/e2e/text-expansion.spec.ts`)

Each of **browse** (`/web/`), **detail** (`/web/media/media-alpha`), **player**
(`/web/watch/media-alpha`), **setup** (the Library step) and **Console** (`/web/console/plugins`)
must, under the pseudo bundle:

- render bracketed values (the bundle is live) and keep `⟦`/`⟧` balanced in the DOM text and in
  the accessibility tree: no code path sliced a value;
- expose every visible bracketed value in the accessibility tree;
- have no horizontal document overflow;
- have no **unrecoverable clip**: a clipped element passes only when it ellipsizes and carries its
  full value in its accessible name or `title`;
- have no **overlap** between two text runs, or between a text run and an action, where the
  overlap covers over 40% of the smaller box on both axes and one of the pair is painted on top
  at the centre;
- raise no fatal page errors.

Setup is also the positive coverage case for both string paths: its heading is a keyed catalog
string and its library-type row is a manifest `DisplayString` locale map, and both must render at
the `STRESS` expansion.

The English arm in the same spec carries the negative fixtures that prove the oracle fails:
a hard clip with no recovery (beside an ellipsis that keeps its full value in `title` and passes), a
title run under an action and two overprinted lines, plus a laid-out case that must not trip the
overlap check.

## Out of scope

RTL (reserved, ADR-0034 Decision 7) and the native clients, which run their own arms.
