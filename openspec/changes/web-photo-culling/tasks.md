## 0. Before UI edits

- [ ] 0.1 Run `make -C <workspace> preview` and record the result. Read `internal/web/app/DESIGN-SYSTEM.md`
      and `internal/web/app/AGENTS.md`

## 1. Local flag store (`areas/viewer/lib/photoCull.ts`)

- [ ] 1.1 Versioned Profile and Library keys, a per-Profile index, a 20,000-flag bound, and a
      discard-on-corrupt read
- [ ] 1.2 Library, Profile and device resets that touch only `beamfall.photoCull.v1.` keys
- [ ] 1.3 Tests: round trip; Profile isolation; corrupt record discarded; blocked or full storage
      falls back to memory with a not-kept flag; each reset's scope, leaving other keys and Profiles
      intact; a cancelled reset removes nothing

## 2. Ratings

- [ ] 2.1 Stars to `setRating` (x2, 0 clears) with an optimistic update, revert on error, and a
      per-item in-flight guard
- [ ] 2.2 Lazy `itemState` reads, at most 4 in flight, cached and dropped on `engagement-changed`
- [ ] 2.3 Tests: 4 then 0 sends 8 then 0; a refused write reverts; overlapping keys send one
      request; odd server ratings round up; invalidation refetches

## 3. Keyboard and filters

- [ ] 3.1 Pure `cullKey` reducer for grid, compare and loupe contexts
- [ ] 3.2 Filters All, Picks, Rejects, Rated and Unrated, with partial-progress state
- [ ] 3.3 Tests: every key in each context; the editable-target, IME, Ctrl/Meta and auto-repeat
      guards; digit `code` matching; the partial filter neither shows nor counts unknown items;
      `?` lists only the context's keys; Escape returns focus

## 4. Compare and loupe

- [ ] 4.1 Selection limited to 2-4, compare view, shared or per-pane normalised transforms with
      clamping, and Lock toggle semantics
- [ ] 4.2 Option/Alt loupe on B panes, ended by keyup, Escape, blur, hidden page or close
- [ ] 4.3 Tests: locked transforms across differing resolutions; unlocked independence; Lock-on
      adopts the focused pane; refusals for 1 and 5 photos; the loupe hold/release and blur,
      visibility and Escape cancel paths restore B with an unchanged transform and no writes

## 5. Privacy reset UI and strings

- [ ] 5.1 Photo culling section in Profile settings with confirmed Library and all-Libraries
      resets that report the count
- [ ] 5.2 Device removal clears all culling records before the reload
- [ ] 5.3 Strings in every shipped locale, including fr-CA; aria labels and a polite live region
- [ ] 5.4 Tests: the reset dialogs (confirm and cancel) and device removal clearing; Storybook
      states for grid, compare, loupe and the shortcut sheet

## 6. Verify and land

- [ ] 6.1 Web lint, colour-literal check and web conformance tests
- [ ] 6.2 Preview check: keyboard-only culling plus the compare and loupe flow, observed directly
- [ ] 6.3 `openspec validate web-photo-culling --strict`
- [ ] 6.4 `make gate` on the PR head
- [ ] 6.5 `openspec archive web-photo-culling` after landing, before completing CORE-4759
