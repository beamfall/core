# DESAUDIT0927-CWEB-VISUAL-CANON-1 (CORE-0291)

Base: `claude/core-0289-s11` (de89255d9). The ticket's "cyan accent" wording is superseded by the
2026-12-09 owner decision: the accent is gold (the Moonfin reference), carried by `--accent` and
`--focus-ring`. No cyan was added.

## CWEB-15, side stripes over 1px: fixed

- Already gone at the base: `console.css`, `manage.css` and `Operations.tsx` carry no stripe.
- Remaining stripe: the active chapter row in `media-detail.css` used a 3px left border. It is now a
  1px full border plus a tinted surface.
- Proof: new `src/styles/side-stripe-lint.test.ts` fails on any side border wider than 1px in CSS or a
  `border-l-N` utility in TSX. Before the change it reported `media-detail.css :: border-left: 3px`;
  after, it passes. One reviewed exception is the 2px chevron in `console.css` (`.console-nav-summary::after`).

## CWEB-16, brand accent split: already built, declined for cyan

- Tokens already express the accent as `--accent` / `--focus-ring` (gold, `tokens.css`), and no chrome
  rule outside the token files carries a raw hue-92 literal (`amber-lint.test.ts`, CORE-0202, enforces
  it). The cyan reconciliation is declined on the owner's 2026-12-09 gold decision.

## CWEB-18, Console Operations: fixed

- Completed jobs no longer offer Retry (failed and canceled still do). Progress bars were already
  limited to live work (CORE-2352).
- The low-power mode chip is neutral instead of the saturated iris pill.
- The four governor tiles are now one compact status row (`role=group`, "Governor status").
- Proof: three new tests in `OperationsControls.test.tsx` (compact row, neutral chip, no Retry on a
  completed job) failed before the change and pass after.
- Capture (Console, Operations, Resource governor open, 1280px, dark, muted self-booted dev-seeded
  server): before shows four bordered tiles and a purple low-power pill; after shows one hairline-ruled
  row and a grey chip. Primary actions: the card keeps its one filled action, "Compact events now".

## CWEB-24, setup brand mark: already built

- `PageShell` (`components/beamfall/surface/index.tsx`) renders the beam mark and the wordmark asset.
  A capture of `/web/setup` on a fresh server shows the mark, not a "B" tile. Covered by
  `surface/index.test.tsx` ("renders the brand bar").

## Checks

vitest (console, styles, viewer pages), `tsc --noEmit` and biome on the touched files pass.
