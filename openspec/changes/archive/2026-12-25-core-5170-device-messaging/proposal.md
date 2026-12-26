## Why

Core account notifications cannot currently reach one particular device. CORE-5170 requests a shared, profile-scoped transport for user messages and informational events.

## What Changes

- List eligible destinations for an enrolled session and accept a message or an inert named event addressed to its profile or a single enrolled device.
- Apply the same audience to inbox reads, read state, live invalidations and push delivery. Add per-kind preferences and enforce expiry, idempotency and source limits.
- Persist bounded push retries alongside the message. Only advertise usable transports for registration.
