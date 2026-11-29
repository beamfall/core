## Why

CORE-3667 adds notifications for new Media in followed Subscriptions. The catalogue
already detects new entries. Listeners need a way to hear about them without opening the app.

## What Changes

- Store independent opt-ins on the Profile and each follow. Both default off.
- Record one inbox event per eligible Profile and Subscription poll, with the newest
  eligible Media as its destination. Keep the inbox event during optional quiet hours and
  suppress its push in the Profile's chosen time zone.
- Send the notification type and opaque inbox event ID through the existing push transports.
  Clients resolve the event with the authenticated, Profile-scoped API.
- Add web settings, browser push registration and navigation on notification click.
  Apple and Android can adopt the payload and lookup in subsequent client changes.
