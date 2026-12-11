# UIFIX-COREWEB-CONSOLE-ROUTE-FIDELITY-1 (CORE-0059)

Desktop (1440x900) captures of every Console route and the route aliases, taken on macOS against the
catalog harness (stubbed transport, fixed clock). `route-operations` and
`alias-playback-cache-lands-operations` show the Playback rendition cache panel that
`/console/operations` now renders (it was orphaned before). `alias-*` files are named
`alias-<from>-lands-<to>`; the four aliases are playback-cache, operations-controls,
capabilities and layout. The header build label shows the dev head.

The `console.operations-jobs` catalog goldens (desktop, mobile) were re-recorded for the new panel.
