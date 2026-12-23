## 0. Before UI edits

- [x] 0.1 Run `make -C <workspace> preview` and record the result. Read `internal/web/app/DESIGN-SYSTEM.md`
      and `internal/web/app/AGENTS.md`
      - 2026-12-18: preview available at `http://beamfall.localhost:8801/web/` (backend f72748d5d, web
        846780ad9), but it hot-reloads a different checkout, not this branch.

## 1. Local flag store (`areas/viewer/lib/photoCull.ts`)

- [x] 1.1 Versioned Profile and Library keys, a per-Profile index, a 20,000-flag bound, and a
      discard-on-corrupt read
      - Implemented in `src/lib/photoCullStore.ts` (it is shared with Profile settings and sign-out),
        with a server segment ahead of Profile and Library so two servers in one browser stay apart.
        A Revealed session's flags are kept in memory only.
      - Review (2026-12-18): flags held in memory are dropped when the session spine reports a
        new Profile or Reveal state or an ended session (`notePhotoCullIdentity`), not on every
        viewer-cache clear, so an admin edit keeps a blocked browser's flags.
- [x] 1.2 Library, Profile and device resets that touch only `beamfall.photoCull.v1.` keys
      - Review (2026-12-18): Library and Profile resets also count the in-memory flags they
        clear; the culling view resets only its own scope (`clearPhotoCullScope`), so a Revealed
        session never deletes the kept record.
      - Review (2026-12-18): `photoCullLibraryCounts` includes in-memory and Revealed flags, so
        Profile settings offers a reset when storage is blocked.
      - Review (2026-12-18): device removal leaves a `cleared` token; a store opened before it
        keeps later flags in memory instead of writing a record back from a stale tab.
- [x] 1.3 Tests: round trip; Profile isolation; corrupt record discarded; blocked or full storage
      falls back to memory with a not-kept flag; each reset's scope, leaving other keys and Profiles
      intact; a cancelled reset removes nothing

## 2. Ratings

- [x] 2.1 Stars to `setRating` (x2, 0 clears) with an optimistic update, revert on error, and a
      per-item in-flight guard
      - Review (2026-12-18): a refused write is announced in the live region with the restored
        state, and "Rating not saved" joins the card's name and the compare pane's status.
- [x] 2.2 Lazy `itemState` reads, at most 4 in flight, cached and dropped on `engagement-changed`
      - Review (2026-12-18): the session's own write echoed back and dropped every rating. Echo
        credits now tell own echoes apart, a foreign change revalidates stale ratings in place,
        and an echo-only membership reload is skipped. Tests: own echo keeps ratings, reads and
        photos; a foreign change keeps the list while re-reading and reloads; echo ledger units.
      - Review (2026-12-18): a failed read is recorded (aborted or superseded reads are not), so
        "Checking ratings" ends with an error and a Retry of only the failed reads; compare asks
        again only when its photos change.
      - Review (2026-12-18): a refused write on a photo whose rating was unknown reads it again
        (a read from before the write asks again when it lands) instead of leaving it unknown.
        That re-read clears an earlier failed read of the photo, which would otherwise skip it.
      - Review (2026-12-18): the error and Retry show for any failed read, including a failed
        re-read of a cached rating, not only while Rated or Unrated is partial.
- [x] 2.3 Tests: 4 then 0 sends 8 then 0; a refused write reverts; overlapping keys send one
      request; odd server ratings round up; invalidation refetches

## 3. Keyboard and filters

- [x] 3.1 Pure `cullKey` reducer for grid, compare and loupe contexts
- [x] 3.2 Filters All, Picks, Rejects, Rated and Unrated, with partial-progress state
      - Review (2026-12-18): a photo the filter hides hands focus to the next shown photo in
        order, or the previous at the end, not the first shown (`focusAfterHide`).
      - Review (2026-12-18): the shortcut sheet names Space, Shift and Escape through catalog
        keys (`keySpace`, `keyShift`, `keyEscape`), not English literals.
      - Review (2026-12-18): the session's loading line waits 120 ms (`useDelayedLoading`), a
        failed first load uses `StateView`, and a failed membership reload keeps the photos with
        an inline error and Retry.
      - Review (2026-12-18): a gallery search, sort or filter change reloads the session in place
        (`queryKey`), keeping the previous photos busy until the new set arrives, not remounting it.
      - Review (2026-12-18): the grid follows the filter through `useDeferredValue`, so the
        control answers first and the previous cards stay (`aria-busy`) until the new set renders.
- [x] 3.3 Tests: every key in each context; the editable-target, IME, Ctrl/Meta and auto-repeat
      guards; digit `code` matching; the partial filter neither shows nor counts unknown items;
      `?` lists only the context's keys; Escape returns focus

## 4. Compare and loupe

- [x] 4.1 Selection limited to 2-4, compare view, shared or per-pane normalised transforms with
      clamping, and Lock toggle semantics
      - Review (2026-12-18): a compare refusal notice clears once the selection is back within 2-4.
      - Review (2026-12-18): opening compare moves focus to pane A's button.
      - Review (2026-12-18): a pane's image follows the artwork loading rule: `dominantColor`
        backdrop, `data-loaded` on load or when already cached, reset when the loupe swaps it.
      - Review (2026-12-18): wheel zoom and drag pan apply to the latest compare state, so
        input that arrives before a render keeps every step.
- [x] 4.2 Option/Alt loupe on B panes, ended by keyup, Escape, blur, hidden page or close
      - Review (2026-12-18): a pointer resting on pane A no longer blocks the loupe; the focused
        B pane takes it.
      - Review (2026-12-18): releasing Alt ends the loupe before the text-field, Ctrl/Meta and
        dialog guards, so focus moving to a search field or the shortcut sheet cannot strand it.
- [x] 4.3 Tests: locked transforms across differing resolutions; unlocked independence; Lock-on
      adopts the focused pane; refusals for 1 and 5 photos; the loupe hold/release and blur,
      visibility and Escape cancel paths restore B with an unchanged transform and no writes

## 5. Privacy reset UI and strings

- [x] 5.1 Photo culling section in Profile settings with confirmed Library and all-Libraries
      resets that report the count
      - Review (2026-12-18): each Library is a `SettingRow` (count as title, Clear as control).
      - Review (2026-12-18): the counts scan the Profile's record keys as well as the index, so
        a record whose index write failed on a full quota is listed and can be cleared.
- [x] 5.2 Device removal clears all culling records before the reload
- [x] 5.3 Strings in every shipped locale, including fr-CA; aria labels and a polite live region
      - Review (2026-12-18): the Picked chip's text uses a new `--direct-ink` role (bg-root dark,
        bg-raised light), 4.5:1 or better on `--state-direct` in both themes; accent-ink was ~3.7:1
        in light. Checked in `border-control.test.ts`.
      - Review (2026-12-18): every counted line (stars, photo count, rating check, compare,
        cleared and per-Library flag counts) uses an ICU plural in every locale, so one photo or
        one flag reads in the singular.
- [x] 5.4 Tests: the reset dialogs (confirm and cancel) and device removal clearing; Storybook
      states for grid, compare, loupe and the shortcut sheet
      - Reset dialog tests (`PhotoCullSettings.test.tsx`), device-clear scope
        (`photoCullStore.test.ts`) and `SignOutButton.test.tsx`.
      - 2026-12-18: `photo-cull.stories.tsx` (CullingGrid, CompareLockedZoom, CompareLoupeHeld,
        ShortcutSheet): `npm test -- storybook-a11y -t photo-cull` runs each `play()` plus axe and
        tabindex checks, 4 passed. `npm run typecheck` passes.

## 6. Verify and land

- [x] 6.1 Web lint, colour-literal check and web conformance tests
      - 2026-12-18: `npm run strings:rerecord`, lint, colour-literal check, build/typecheck and
        vitest (180 passed, 1 skipped across 11 files, including sign-out and conformance) passed
        in earlier runs on this branch, plus 15 isolated Vite Chromium checks.
- [ ] 6.2 Preview check: keyboard-only culling plus the compare and loupe flow, observed directly
      - 2026-12-18: `e2e/photos-timeline.spec.ts` (photos project, self-booted Core, seeded Photos
        Library) passes: Cull toggle in the real gallery, P/X/U flags kept across a reload,
        keyboard ratings read back from the server, every filter, the `?` sheet, locked and unlocked
        compare zoom, and the hold-Alt loupe (screenshot `cull-loupe.png`), 3/3 passed. Codex
        reviewed the automated preview screenshots. A manual pass on the shared preview is still open.
- [x] 6.3 `openspec validate web-photo-culling --strict`
      - 2026-12-18: valid; `openspec validate --all --strict` 410 passed, 0 failed.
- [x] 6.4 `make gate` on the PR head
- [x] 6.5 `openspec archive web-photo-culling` after landing, before completing CORE-4759
