# Preserve Library ownership during imports

CORE-3655 prevents a scan from moving files or changing Media in another Library when
the plaintext catalog already holds the same content fingerprint or an available file at the same path.

## What Changes

- Refuse imports when another Library owns the fingerprint or occupies the destination path,
  before writing Media, Part membership, or Markers.
- Record the refusal through the scan's existing per-file warning and continue importing
  eligible files, including the remaining Parts of a group.
- Keep the existing fingerprint identity, schema, and encrypted Library planes.
