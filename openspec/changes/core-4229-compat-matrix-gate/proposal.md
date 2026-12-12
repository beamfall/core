# Compat matrix as a blocking release gate

Ticket: CORE-4229 (`queue:core:main`), GCR-005-E.

## Why

ADR-0161 section 3 makes the device compat matrix part of the release gate. The per-path transcode
suite and probe-truthfulness test exist, but no matrix artifact is checked by `make release-gate`.

## What Changes

- `docs/release/compat-matrix.json` lists the tier-1 devices: blocking emulator and web-engine smoke
  devices and checklist panels, with the smoke checks ADR-0161 names.
- `script/compat-matrix-check.py` validates the matrix, and a release's results when
  `COMPAT_MATRIX_RESULTS` names a file. `make release-gate` runs it through `compat-matrix-check`.
- `script/compat-matrix-check_test.sh` proves each refusal and runs in the support orchestration tests.

Limit: with no results file the gate checks the matrix structure only. Release prep supplies results.
