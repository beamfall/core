# Bound interactive search queries

Ticket: CORE-0189 (`queue:core:main`); public tracking issue #189.

## Why

Library browse already rejects query text over 200 characters, but the sibling global, semantic,
operator, directory, party-guest and upload-target search surfaces accepted up to the enclosing
HTTP request limit. Oversized text could therefore amplify FTS expression construction, fuzzy
ranking across candidate windows, semantic embedding, or upstream directory work.

## What changes

- Apply one 200-Unicode-character budget to every interactive search boundary before backend work.
- Cover generic media and Entity search, actor/studio/category-style operator Entity lookup,
  keyword and semantic search, addressed source search, metadata identification, feed directory
  search, party guest search and upload-target search.
- Keep internal migration and import matching unchanged; those trusted paths do not accept a
  network query and may legitimately derive longer text from metadata.

## Verification and rollback

Focused Graph, server and shared-validator tests prove the boundary and that directory search is
not invoked after refusal. Reverting restores the prior permissive behavior without data changes.
