# Console route fidelity and top-bar Admin Session expiry

Ticket: CORE-0059 (`queue:core:main`), UIFIX-COREWEB-CONSOLE-ROUTE-FIDELITY-1. Web only.

## Why

Two Console URLs led to a different feature's page: `/console/layout` (Layout & Navigation,
ADR-0071) redirected to Optional features, and `/console/playback-cache` redirected to Operations,
which no longer rendered the playback cache panel. The Admin Session expiry was enforced but not
shown, so an operator could not see when the Console would relock.

## What Changes

- `/console/layout` is its own Advanced destination. The server has no layout override editor yet,
  so it renders an honest unavailable state with one action, Open profile access
  (`/console/schedules`), where per-Profile Library access is set.
- Operations renders the Playback Rendition Cache panel, so the `playback-cache` alias lands on the
  page that owns it. Every remaining alias targets the page that owns the same purpose.
- `AdminGate` passes its session expiry to a function child. The Console shows it in the top-bar
  actions slot as a status chip: minutes left, seconds in the last minute, amber in the last two
  minutes, the end time as its tooltip. It reschedules only at display boundaries, stops at
  expiry and on unmount, and leaves the top bar when the gate relocks.
- No server, wire contract or shared error component changes.
