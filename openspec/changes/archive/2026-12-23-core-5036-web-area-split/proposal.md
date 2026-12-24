# Server and Content each own their own tasks

Ticket: CORE-5036, `queue:core:main`.

## Why

The web app has two admin areas, Console and Manage, and both hold settings. Libraries and Sources
have a page in each. Navigation, feed settings and a Profile's PIN sit in the content area, six pages
each ask for the same item again, and several Console pages are thousands of pixels long. Neither
name says what its area is for. The owner chose this split on 2026-12-23.

## What Changes

- Console is named **Server** and Manage is named **Content**, in all five languages. The `/console`
  and `/manage` addresses stay.
- Library and source setup lives only in Server. The on-disk folder tools that existed only on
  Manage › Libraries become Content › Folders, still open to a manager without the admin password.
- Navigation and the server-wide feed settings move to Server › Library.
- Restrictions moves to Server › Access. Each person's own Restrictions PIN, entry PIN and subtitle
  languages are in their Profile settings, so no one needs Server access for their own.
- Switch profile is only in the profile menu. Convert leaves the menu until Core can start a
  conversion.
- Edit item, Artwork, Markers, Field locks, Entity lookup and Versions & links become one item editor
  with tabs. The chosen item stays chosen when the tab changes.
- Long Server pages fold secondary sections. Device-join settings and session lengths move from
  Playback & sign-in to the Access page. Audiobook health becomes part of Library health.
- Every retired address redirects to the page that now does the task.

## Impact

Web app only, with `docs/design/console-information-architecture.md` amended to match. No wire,
storage or server permission change. Navigation and feed settings are still allowed to a manager by
the server, but their pages now need the owner and the admin password.
