## Why
CORE-5170 enables external services to publish notifications without admin credentials, access to device push tokens or read access to a Profile.

## What Changes
- Add service registration and publication to the versioned developer API.
- Let an administrator approve an exact destination and event type on the local server.
- Validate a time-bound service credential when recording a notification in the shared inbox.

## Impact
One additive catalog migration, public API documentation, two admin routes and focused authorization tests. Expiring or revoking access stops future publishing and preserves items already accepted.
