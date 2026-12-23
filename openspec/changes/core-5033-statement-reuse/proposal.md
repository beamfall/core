# Reuse prepared SQLite statements on each store connection

Ticket: CORE-5033 (`queue:core:main`)

## Why

Core hands SQL text to the SQLite driver on every call, and the driver parses and plans it again
each time. A library scan runs the same few dozen statements for every file, so preparation was
about a third of its CPU.

## What changes

- Each connection to the catalog, events and encrypted-library databases keeps a small number of
  prepared statements and reuses them when the same SQL runs again. Callers do not change.
- A statement is kept only from its second recent run. Scripts, schema statements, `PRAGMA` and
  very long SQL are never kept, so generated one-off SQL does not fill the cache.
- When a connection is full, it closes its least recently used idle statement. A statement whose
  rows are still open is never reused, reset or closed. Closing the connection closes them all.
- Results, error text, cancellation and corruption detection stay the same.

There is no setting, API or schema change.

## Verification and rollback

Tests run each rule against real SQLite connections. The scan and a mixed read and write load are
measured before and after on the same machine, including memory. Reverting the change restores the
earlier behaviour; nothing is stored on disk.
