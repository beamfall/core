# Device upload grants for background photo import

Ticket: CORE-3807 (`queue:core:main`).

## Why

The mobile photo importers upload through the chunked upload and commit routes, which need an
Admin Session. That window lasts 15 minutes, so a long background import stalls until someone
re-elevates on the phone.

## What Changes

- An admin, while in an Admin Session, mints a device upload grant for the session it is using:
  one Library, one folder prefix inside it (for example `Device import`), and a lifetime of up to
  90 days (30 by default). The token is shown once and stored only as a SHA-256 hash.
- A request from that same session, device and Profile that sends the token in
  `X-Beamfall-Upload-Grant` may create, resume, read and commit its own upload sessions without an
  Admin Session. Commits land only under the prefix and always keep both files on a name clash.
  The grant never cancels other sessions, proposes, searches targets, replaces, trashes or deletes.
- Grants are refused for Encrypted and Custodial Libraries, at mint and at every use.
- Admins list grants and revoke any of them. Mint, revoke and every staged session or commit made
  under a grant are written to the activity log.
- New REST routes, private UI class: `POST` and `GET /api/media/upload-grants`,
  `DELETE /api/media/upload-grants/{id}`. No GraphQL or wire contract change.
- Catalog migration 0158 adds the `media_upload_grant` table.
