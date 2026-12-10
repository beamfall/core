# Console on a phone: session controls in one row above the section title

Ticket: CORE-4060 (`queue:core:main`).

## Why

At phone width every Console section started with three stacked rows before its title: the "Show
advanced settings" switch, the "Console unlocked" status line and the "Lock Console" button. At
390x844 the section title sat at about 272px, roughly a third of the way down the first screen. On
desktop and tablet these controls sit at the foot of the section rail and cost nothing. The top-bar
Admin Session badge (CORE-0059) already shows on every width that the Console is unlocked.

## What Changes

- Below 768px (where the section rail folds behind its menu button) the rail's session bar is one
  row: the advanced switch, then Lock Console, wrapping only at the narrowest widths.
- The "Console unlocked" status line is visually hidden there but stays in the accessibility tree;
  the top-bar badge shows the session visually.
- From 768px up the rail is unchanged.
- No new strings.
