# Preserve multi-Part timeline precision

Ticket CORE-3647.

## Why

Rounding each Part to whole seconds shifts later chapter markers and the grouped Media duration. A Part without embedded chapters also has no navigation marker when another Part has chapters.

## What changes

- Build the grouped Media timeline from each Part's probed duration rounded to the millisecond. Store the precise sum and round the sum once for existing whole-second readers.
- Keep embedded chapter positions relative to their Part. In a mixed group, give each Part without chapters a marker titled `Part N` spanning that Part. Keep the existing title selection when the whole group has no chapters.
- Rebuild legacy timelines on a scan with a prober. A scan that cannot read every Part's duration leaves timeline generation for a later scan.

## Scope and verification

Single-file marker behavior and the published wire shape stay as they are. Verify a 40-Part synthetic timeline, mixed chapter coverage, an unchanged rescan and single-file behavior. To roll back across the schema change, restore the pre-migration Backup Set before starting the prior binary.
