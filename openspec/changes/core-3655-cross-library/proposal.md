# Preserve Library ownership during imports

CORE-3655 prevents a scan from moving files or changing Media in another Library when
the plaintext catalog already holds the same content fingerprint.

## What Changes

- Refuse imports of fingerprints already owned by another Library before writing Media,
  Part membership, or Markers.
- Record the refusal through the scan's existing per-file warning and continue importing
  eligible files, including the remaining Parts of a group.
- Keep the existing fingerprint identity, schema, and encrypted Library planes.
