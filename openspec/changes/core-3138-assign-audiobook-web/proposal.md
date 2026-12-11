# Assign media (web console): audiobook series, credits and Parts

Ticket: CORE-3138 (`queue:core:main`). Builds on CORE-3126 (Assign dialog and source picker),
CORE-3131 (audiobook bundle) and CORE-3137 (combine, split and reorder Parts mutations).

## Why

A manager fixing an audiobook needs more than a metadata match. The book has to sit in its
series at the right number (often fractional, such as 4.5), carry its author and narrator, and
have its folders joined into one book with the Parts in playback order. The server already
offers each of these writes; the web console has no controls for them.

## What Changes

- The item metadata page gains a "Book details" section for an adult manager on an item in an
  audiobook Library, with Series, Credits and Parts tabs.
- Series: pick or create a series and set the book's number. The number is normalised the way
  audiobook hydration does ("04.50" becomes "4.5", sort order 4500) and written with
  `setMediaRelation` on `contains-book`; remove with `removeMediaRelation`.
- Credits: pick or create a person and add an author, narrator or translator role on
  `credited-on`, merging roles for a person already credited; remove one role at a time.
- Parts: drag or arrow-reorder Parts and save with `reorderParts`, split selected Parts into a
  new book with `splitMedia` (at least one Part stays), and combine other books into this one
  with `combineMedia`. Each Parts write offers Undo through `undoBatch`.
- The activity feed labels `media.parts_edit`.
- Strings in en, fr, de, es and pt. No wire contract change.
