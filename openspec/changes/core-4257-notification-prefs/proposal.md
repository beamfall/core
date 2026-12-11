# Per-Profile notification preferences and watchlist arrivals

Ticket: CORE-4257 (`queue:core:main`).

## Why

The inbox and push have a Subscription opt-in, quiet hours and per-follow toggles, but a Profile
cannot choose which kinds of notification reach it. A Profile also has no way to hear that new
Media arrived under something it put on its watchlist.

## What Changes

- A Profile-owned preference matrix over the closed notification kind vocabulary and the two
  deliveries, inbox and push. A missing row means both on, so current behaviour is unchanged.
- Creation honours the inbox choice: a kind turned off for the inbox is not written for that
  Profile. Push honours the push choice. Push carries only an inbox ID, so push needs the inbox.
- Subscription notifications keep their own opt-in, quiet hours and per-follow switches; the matrix
  adds a per-delivery choice on top and does not replace them.
- GraphQL `notificationPreferences` and `setNotificationPreference`, scoped to the calling Profile.
- A `watchlist-arrival` kind: a background pass walks Media inserted since a durable cursor and
  notifies each Profile whose watchlisted container gained ordered children. One notification per
  Profile and container per pass, written in the same catalog transaction that advances the cursor,
  so a restart never repeats it. It is created only for Libraries the Profile may see without
  revealing, under its certification ceiling, and the inbox read re-checks the newest Media.
- Web settings section for the matrix, in English and Canadian French.

## Non-goals

Email or other transports; per-Library or per-item preferences; watchlisted Media (only container
Entities have children); Encrypted Libraries, whose Media never enter the shared catalog.
