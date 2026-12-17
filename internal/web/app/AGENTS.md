# AGENTS.md — `internal/web/app/`

Follow the [Core instructions](../../../AGENTS.md) for repository-wide checks.
Run the web checks below from `internal/web/app/`.

1. **Read [`DESIGN-SYSTEM.md`](DESIGN-SYSTEM.md) first.** Follow the 4-tier architecture (`ui/` → `layout/` → `chrome/` & `beamfall/` → `areas/`), strict downward dependencies, and UX/loading/motion rules.
2. **Reuse Tier 1–3 primitives before writing new markup or CSS.**
   - Frame pages with Tier 2 (`PageContainer`, `PageHeader`, `StateView`, `InlineAlert`, `SettingRow`, `FormField`) and use Tier 1 (`src/components/ui/`) or Tier 3 (`src/components/beamfall/`) controls.
   - Never add cross-area imports under `src/areas/`, new `.css` files under `src/areas/`, raw `<select>` elements, `.mydata*` classes outside `MyDataPage.tsx`, or raw colour literals.
   - If you clean up a legacy file listed in `src/components/layout/design-system-conformance.test.ts`, remove it from that allowlist in the same change.
3. **Verify every change:**
   - `npx vitest run src/components/layout/design-system-conformance.test.ts src/components/ui/widget-conformance.test.ts`
   - `node scripts/check-colour-literals.mjs`
   - `npx tsc -b --noEmit` and `npx biome check .`
