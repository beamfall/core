# Viewer / Manage / Console area switch and narrow-screen shell navigation

Ticket: CORE-0058 (`queue:core:main`), UIFIX-COREWEB-SHELL-RESPONSIVE-1.

## Why

The design contract (`docs/design/console-information-architecture.md` §2 and the approved
`web-app/console-ia.html` mockup) puts a Viewer · Manage · Console switch in the top bar. Core Web
shipped only a Console icon link on desktop, with Manage reachable from the account menu, so the
areas were not one step apart and the current area was never announced. On phones the Manage rail
also grew without bound when opened and its links were smaller than a touch target.

## What Changes

- AppShell shows the three areas the session can enter as one navigation landmark ("Areas") next
  to the brand, the current one marked with `aria-current` and the contract's raised keyline. It
  replaces the header's Console link. A Profile with only the Viewer sees no switch.
- At phone width the switch folds behind one button that names the current area. It opens a list
  of the areas, closes on Escape (focus back on the button), a press outside or a choice, and is
  open for one route only.
- The open Manage section menu on phones scrolls inside itself, and its links are 44px tall.
- New strings `areaSwitchLabel` and `areaViewer` in `strings/sidebar.ts`, in every shipped locale.

## Non-goals

- No change to page bodies, the Console rail, the account menu or the desktop rail hierarchy.
