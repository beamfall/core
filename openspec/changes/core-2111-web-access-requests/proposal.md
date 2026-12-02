# Web client surface for per-title access requests

Ticket: CORE-2111 (`queue:core:main`).

## Why

ADR-0113 and the server (`requestAccess`, `pendingAccessRequests`, `resolveAccessRequest`,
`accessGrantsForProfile`, `revokeAccessGrant`) are shipped, but the web client has no way for a
managed Profile to ask, nor for an adult to answer. The web cell of `access-request-grant` was
the gap.

## What Changes

- A managed Profile that opens a Locked item sees "Ask a parent" in place of Play, then the
  waiting, soft-denied or withdrawn state.
- The Console Profiles access editor lists a managed Profile's pending requests with Grant and
  Deny, above the existing access exceptions with Revoke.
- No server change. Strings are localized in all five catalogs.

## Impact

Web viewer media detail, Console Profiles access section, web string catalogs.
