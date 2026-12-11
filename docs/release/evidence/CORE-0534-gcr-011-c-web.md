# CORE-0534 GCR-011-C-WEB: STRESS pseudo-locale browser gate

Date: 2026-12-11
Status: built; the gate passed once on wsl-lanes (Linux, Chromium) from a pre-rebase snapshot.
It has not yet run on a release head, in the release workflow or on macOS.

## Run

- Command: `AGENT_EVIDENCE_DIR=... script/web-text-expansion-gate.sh` (the body of
  `make web-text-expansion-gate`), with `GOWORK=off`.
- Tree: a `git archive` snapshot of branch `claude/core-0534-s11` on base `b3be7620`
  (`origin/claude/stack-11` at the time), plus the final `e2e/text-expansion.spec.ts`. The
  record's `commit` field names that snapshot's throwaway repository, not a core commit, and its
  `dirty_paths` is 1 for the spec. The branch was then rebased onto `ee1b688d` with no conflicts;
  the gate was not rerun on the rebased head.
- Pseudo bundle SHA-256: `6d7d7051d0149eedbc0a122105bbb38098b9298751fccea0a3ac017dd13e82e0`.
  It was the same in both runs.
- Result: `PASS`, Playwright exit 0, 11 passed in 33.8 s.

| Surface | Route | Result |
|---|---|---|
| browse | `/web/` | passed |
| detail | `/web/media/media-alpha` | passed |
| player | `/web/watch/media-alpha` | passed (the player chrome only; the fixture media was still loading) |
| setup | Library step | passed; the keyed heading and the manifest `DisplayString` rendered at STRESS |
| Console | `/web/console/plugins` | passed |

Fixtures (English arm, `text-expansion` project): the hard-clip negative with its ellipsis
positive, the overlap negative, the non-overlap positive, and the Viewer, Manage and Console
clip-risk checks all passed.

## Oracle calibration

The first run failed all five surfaces. Four were overlap reports against visually hidden
(`sr-only`) text such as star-rating and session-chip labels. The oracle had used unclipped text
boxes and accepted any ancestor as the painted element. It now intersects every box with its
clipping ancestors and requires one of the pair to be the painted element. The fifth was setup,
whose resumed wizard reads plugins from ConsoleConfig rather than Plugins; the spec now appends
its manifest fixture plugin to either real answer. The negative fixtures still fail as required.

## Production build

The gate's normal `vite build` carried no `⟦` marker and no `pseudo-stress` string. A separate
Mac `vite build` showed the same.
