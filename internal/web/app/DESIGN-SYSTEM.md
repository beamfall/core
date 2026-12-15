# Beamfall Web UI Design System

Canonical architecture, component tiers, UX/motion rules, and automated guardrails for `internal/web/app/`.

> **Enforcement:** This specification is backed by `src/components/layout/design-system-conformance.test.ts`,
> `src/components/ui/widget-conformance.test.ts`, and `scripts/check-colour-literals.mjs`.

---

## 1. Four-Tier Component Architecture

Dependencies flow strictly **downward**:

```text
Tier 4 (Area Features)  ──▶  Tier 3 (Chrome & Shared Domain)  ──▶  Tier 2 (Layouts & Feedback)  ──▶  Tier 1 (Atoms)
```

- **Never import upward** (e.g. Tier 1/2/3 must never import from `src/areas/`).
- **Never import sideways across areas** (e.g. `src/areas/manage/` must never import from `src/areas/console/`).
- **Promote on reuse:** Anything used by 2 or more areas MUST be promoted into Tiers 1–3 rather than imported cross-area or duplicated.

### Tier 1 — Atoms (`src/components/ui/`)

Domain-agnostic primitives wrapping Base UI (`src/components/ui/astryx-primitives.ts`) and Tailwind + CSS tokens:

- **Available:** `Button`, `Input`, `Select`, `Textarea`, `Checkbox`, `Switch`, `Tabs`, `Dialog`, `AlertDialog`, `Badge`, `Card`, `Skeleton`, `Tooltip` (`TooltipProvider`, `ActionTooltip`), `Table`, `Tree` (plus `Label`, `Separator`).
- **Planned promotions:** `Segmented` (currently `src/areas/console/Segmented.tsx`), `ConfirmButton` (currently `src/areas/console/ConfirmButton.tsx`).
- **Rules:**
  - Zero domain logic, zero router/API coupling, zero colour literals.
  - Never import `@base-ui/react` directly outside `astryx-primitives.ts` / `tabs.tsx`, and never reintroduce targeted `@radix-ui/react-*` packages or manual roving/focus-traversal widget code (`widget-conformance.test.ts`).

### Tier 2 — Layouts & Feedback (`src/components/layout/`)

Page framing, feedback, and form scaffolding shared across all areas. **Mandatory for all pages.**

- **Available / Target API:**
  - `PageContainer` — canonical page width/padding container with standard widths:
    - `narrow` = `max-w-2xl`
    - `medium` = `max-w-4xl`
    - `wide` = `max-w-7xl`
    - `full` = `w-full`
  - `PageHeader` — standardized page title, subtitle/lead, and right-aligned action slot.
  - `StateView` — loading, empty, and error states with retry action support.
  - `InlineAlert` — semantic `role="alert"` / `role="status"` banner for inline errors, warnings, and notices.
  - `SettingRow` — label, description/help, and right-aligned control row.
  - `FormField` — label, control slot, hint, and accessible error message wiring.
- **Planned:** `DetailHeroLayout`, `Toolbar`.
- **Rules:**
  - Never write ad-hoc `mx-auto flex max-w-*` page wrappers in `src/areas/viewer/pages/` — use `<PageContainer>`.
  - Never write ad-hoc `<p role="alert" className="... text-[var(--state-danger)]">` paragraphs — use `<InlineAlert>` or `<StateView>`.

### Tier 3 — Chrome & Shared Domain (`src/components/chrome/`, `src/components/beamfall/`)

Application chrome, full-page surfaces, and reusable domain-facing widgets:

- **Chrome (`src/components/chrome/`):** persistent `AppShell` layout route, `LibrarySidebar`, `AccountMenu`, `PhoneTabBar`, `SectionMenu`, `SidebarResizer`, `SkipLink`, `ErrorBoundary`.
- **Full-page surfaces (`src/components/beamfall/surface/`):** `PageShell`, `GlassCard`, `SurfaceHeading`, `Field*`, `PrimaryAction` / `SecondaryAction` for unchromed gates (`setup`, `enroll`, `join`, unlock gates).
- **Workbench (`src/components/beamfall/workbench/`):** `ManageSection`, `ManageTable`, `ManageInlineForm`, `ManageField`, `StatusBadge`, `StatusChip`, `DataTable`, `EmptyState`, `ErrorState`, `Fieldset`, `ControlRow`, `PresetSelect`, `TimeOfDaySelect`, `PathPickerField`, `HelpTip`.
- **Shared domain (`src/components/beamfall/`):** `MediaMetadataEditor`, `ProfileAvatar`, `AvatarChooser`, `ProfilePhotoEditor`, `EntityPicker`, `LibraryIconPicker`, `LibraryDelete`, `LibraryRescan`, `ServerActivity`, `CinemaBackdrop`, `QrCode`.

### Tier 4 — Area Features (`src/areas/{viewer,manage,console,setup,slideshow}/`)

Route-specific pages, sections, and area-local hooks (`viewer`, `manage`, `console`, `setup`, `slideshow`, plus `enroll`, `join`, `a11y`).

- **Hard rule:** No area may import UI components from another area.
- **No new `.css` files under `src/areas/`:** Compose Tailwind utilities and Tier 1–3 primitives against design tokens instead of adding area-local stylesheets.
- **No `.mydata*` class borrowing:** `.mydata*` styles belong strictly to `MyDataPage.tsx` (legacy pages are ratcheted out).
- **No raw `<select>` elements in `src/areas/`:** Use Tier 1 `Select` (`@/components/ui/select`) or Tier 3 `PresetSelect` (`@/components/beamfall/workbench`).

---

## 2. Tokens & Styling Rules

- **Single source of colour:** All colour comes from `src/styles/tokens.css`, `src/styles/tokens-preset.css`, `src/styles/theme.css`, and the `@theme inline` bridge in `src/styles/global.css`.
- **Zero colour literals:** `node scripts/check-colour-literals.mjs` fails on hex values, `rgb()`/`hsl()`/`oklch()` literals, CSS named colours, or Tailwind palette classes (`bg-red-500`, `text-white`, etc.) in `.tsx` and `.css`.
- **Theme modes & high contrast:** Support both dark (default) and `[data-theme="light"]`, keep `.bf-media`, `.bf-mini-player`, and `.theme-cinema` dark, and respect `@media (prefers-contrast: more)`.

---

## 3. Standardized UX, Loading & Motion Rules

1. **Persistent `AppShell`:** Keep `AppShell` mounted as the persistent layout route across area and page navigation so sidebar state, scroll context, header controls, and active playback chrome never tear down or flicker.
2. **View Transitions:** Use `withViewTransition` / `supportsViewTransitions` from `src/lib/viewTransitions.ts` for pinned-chrome, directional, and hero transitions. `src/styles/global.css` applies the default `180ms var(--ease-standard)` root transition only inside `@media (prefers-reduced-motion: no-preference)`.
3. **120ms-Delayed Skeletons:** Gate skeleton placeholders behind a `120ms` delay so cached or fast network responses resolve cleanly without a skeleton flash.
4. **Keep Previous Data on Filter / Sort / Search:** When changing filters, sort order, or search queries, retain the previous result set (with subtle pending state if needed) rather than collapsing the viewport to an empty skeleton.
5. **Image Fade-In & `dominantColor`:** Seed image frames with the item's `dominantColor` backdrop when available and reveal the `<img>` via the `data-loaded` attribute on `onLoad` (also checking `img.complete && img.naturalWidth > 0` in the `ref` callback for already-cached images).
6. **React 19 Concurrency & Responsiveness:**
   - Use `useOptimistic` for immediate UI feedback on mutations (toggles, favourites, queue actions).
   - Use `useDeferredValue` and `startTransition` for non-urgent search, filter, and large list/grid updates so typing and pointer input stay responsive.
   - Use `scheduler.yield()` (with safe feature detection) to yield to the main thread during heavy client-side batches.
7. **`prefers-reduced-motion`:** Every JS animation/transition must check `(prefers-reduced-motion: reduce)` (handled automatically by `supportsViewTransitions()`), and every CSS animation/transition must respect `@media (prefers-reduced-motion: reduce)`.

---

## 4. Before Adding UI Checklist

1. **Check Tiers 1–3 first:** Does `src/components/ui/`, `src/components/layout/`, `src/components/chrome/`, or `src/components/beamfall/` already provide the primitive, container, alert, or setting row?
2. **Check boundary direction:** If a component is needed in 2+ areas, promote it to Tier 2 or Tier 3 instead of importing across `src/areas/`.
3. **Frame every page with Tier 2:** Wrap pages in `<PageContainer>` + `<PageHeader>`, use `<StateView>` for loading/empty/error states, and use `<InlineAlert>` for inline alerts.
4. **Use accessible facades:** Use `Select` / `PresetSelect` (no raw `<select>`), Base UI facades in `src/components/ui/`, and semantic CSS tokens (no colour literals, no `.css` files in `src/areas/`, no `.mydata*` classes).
5. **Verify loading & motion:** Delay skeletons by `120ms`, keep previous data on filter/sort, use `data-loaded` + `dominantColor` for artwork, and verify `prefers-reduced-motion`.
6. **Run the checks:**
   - `npx vitest run src/components/layout/design-system-conformance.test.ts src/components/ui/widget-conformance.test.ts`
   - `node scripts/check-colour-literals.mjs`
   - `npx tsc -b --noEmit`
