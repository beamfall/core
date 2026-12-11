# PLUGREV0926-WEB-FOCUS-TOKEN-1 (CORE-0202)

Screening on stack-10: the Viewer card halo and shell glow named in the ticket are already gone
(removed by the CORE-1117 restyle). `[data-register="viewer"] .bf-card:focus-visible .bf-poster`
draws `outline: 2px solid var(--focus-ring)` and `[data-register="viewer"] .bf-shell` is a flat
`var(--bg-root)`. The gap was the lint, added here as `internal/web/app/src/styles/amber-lint.test.ts`.

- Allowlist: empty. No raw amber/gold literal exists outside `tokens*.css`; amber roles use `--state-warning`.
- Red: with `box-shadow: ... oklch(82% 0.145 92 / 18%)` appended to a Viewer `.bf-card:focus-visible` rule, `npx vitest run src/styles/amber-lint.test.ts` exits 1 (offender named).
- Green: final tree, same command, exit 0.
- Not run: visual-parity Playwright, `verify:build`, before/after screenshots (no CSS changed, so no golden can move).
