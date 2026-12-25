# Identify audiobooks automatically, by title and author or by provider ID

Ticket: CORE-5110 (`queue:core:main`).

## Why

Core registers no match scorer for the Audiobook plugin, so automatic identification skips every
book. Two more gaps sit behind that one. No scraper in the bundle implies a media class, so none is
found for the class the parser gives a book. And an ISBN or ASIN only resolves to a provider's own
record ID, while the server used a carried ID only when it already was the scraper's record ID.

## What Changes

- plugin-audiobook moves to v0.1.31, which adds the scorer and the ISBN and ASIN lookups. It needs
  plugin-sdk v0.7.14, whose two new field types join the rendering-capability vocabulary (1.3.0).
- The composition root registers the scorer. It also gives the scorer the author a search result
  carries, so the right title by another author is not a full match.
- When no scraper of a bundle implies a class, the first searchable one serves every class.
- A provider ID is resolved through any scraper of the item's class that declares the provider, then
  applied through that scraper under its own record ID.
- A plugin may supply provider IDs from a sidecar or embedded tags. They are tried, sidecar first,
  before the ones the parser read from the file name.

## Non-goals

- No change to what an NFO states for an item numbered in a sequence: its ID names that item, so no
  other scraper looks it up as a container.
- No new provider, and no duration or location field is stored yet.

## Failure modes

An ID that resolves to nothing, or a provider that cannot be reached, is logged and the next ID is
tried; when none is left the item is searched for. An ambiguous or low search score queues the item
as Unmatched. A match by ID is pinned like a Fix Match, so a rescan keeps it.

## Rollback

Revert the change. Applied metadata stays and can be replaced with Fix Match.
