## Why
CORE-4565 lets a household browse the production and development libraries from a single web client while keeping each server authoritative (ADR-0165 and ADR-0215).

## What Changes
- Add an opt-in paired Viewer adapter with authenticated transport and short-lived Circle authorization for live catalog and playback.
- Add combined and per-server browsing, search, source choice and recognizable avatars.
- Limit preview access to the enrolled profile and explicitly shared public libraries. No database sharing, new wire fields or production migrations.
