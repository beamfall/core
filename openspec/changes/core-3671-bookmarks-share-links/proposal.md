# Media bookmarks and public share links

Ticket: CORE-3671 (`queue:core:main`), core part.

## Why

Listeners want to mark a moment in a long item and come back to it, with a short note, and to send
a friend a link to the item they are hearing. Core has neither. Markers are per-Media and drive
chapter and skip logic, so they cannot hold one Profile's notes. The only stored feed addresses are
the Subscription feed URL and the entry enclosure URL, which can carry private-feed credentials and
are never exposed to every session.

## What Changes

- A Profile-scoped `bookmark` table (events DB 0040): a position and an optional note (1 KiB) on a
  Media, at most 2000 per Profile.
- GraphQL (Session role, own Profile only): `bookmarks(mediaID, limit, offset)` lists one Media's
  bookmarks or, without `mediaID`, every bookmark, newest first, paged; `createBookmark`,
  `updateBookmark` and `deleteBookmark`. An unknown id and another Profile's id give the same
  not-found. The parental ceiling applies to every read and write. Deletes are audited
  (`bookmark.delete`). Bookmarks are part of My Data export and are deleted with the Profile, with
  the Media's history and with orphaned Media.
- The feed parser keeps an item's `<link>` (RSS) or alternate link (Atom). Ingest stores the item
  link and the channel website link, credential-free only (catalog 0193, encrypted library 0039).
- GraphQL `mediaShareLinks(mediaID)`: the feed URL, the website and the item link of a
  feed-catalogued Media, each only when it is a public, credential-free address. Any URL with
  userinfo, a credential-like query parameter, a token-like path segment, a non-http(s) scheme or a
  private, loopback or internal host is null. A private feed (one with stored credentials) exposes
  no feed URL and no enclosure fallback.
- Wire 3.43.0.

## Non-goals

- Client UI (follows after the consumer repins).
- Server-hosted share pages or short links.

## Failure modes

- A note over 1 KiB, a negative or non-finite position, or a Profile at its bookmark cap is refused
  with a client error and writes nothing.
- Media outside the Profile's ceiling reads and writes as unknown.
