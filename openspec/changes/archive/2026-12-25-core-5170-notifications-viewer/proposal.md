## Why

CORE-5170. The viewer needs a way to send information to another device or the active profile
and to open private browser alerts for the notification kinds Core delivers.

## What Changes

- Offer a message and informational event composer in Notifications.
- Expose preferences and browser push registration and handle opaque inbox alerts.

## Impact

Affects the embedded viewer and service worker. Core authenticates requests and controls destinations.
