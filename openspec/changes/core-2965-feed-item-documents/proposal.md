# Feed item documents: chapters and transcripts

Ticket: CORE-2965 (`queue:core:main`), with the server half of CORE-3669.

## Why

Feed items often link a chapters document and one or more transcript documents, and many carry
chapter timestamps in their show notes. Beamfall ignores all of it: subscribed items play with no
chapters, no transcript and nothing to search inside the spoken text.

## What changes

- A plugin's scraper can declare document mappings: for a generic document kind (`chapters` or
  `transcript`), the item element that links the document, the attributes holding its URL and
  media type, and optionally the plugin Media text field that receives the transcript's plain
  text. Core names no feed vocabulary; the element names are plugin data. The declaration is
  read through the `ScraperExtensions` seam until the plugin SDK release that carries it is
  pinned.
- After each catalogued poll, the subscription poller resolves those links per item and fetches
  each new document through the scrape engine's SSRF gate with a per-kind size cap (chapters
  1 MiB, transcripts 4 MiB), at most 24 fetches per poll. A document whose URL is unchanged is
  not fetched again.
- Fetched documents are stored per Media and kind in a new catalog table, `media_document`.
- A chapters document (JSON `chapters[]` with `startTime`, `title`, optional `endTime` and `toc`)
  becomes detected Markers with method `chapter-document`.
- An item whose description holds two or more ascending timestamps at line starts (`00:00 Intro`,
  `1:02:03 - Topic`) gets detected Markers with method `chapter-notes`.
- When one Media carries chapters from several sources, the `markers` read serves only the
  highest: `chapter-document`, then embedded chapters (`chapter-import`), then `chapter-notes`.
- A transcript document (SRT, WebVTT, JSON `segments[]`, HTML or plain text) is parsed into timed
  lines. `mediaLyrics` serves it with source `document` ahead of other sources, so the existing
  follow-along view shows it with seek on tap. Its plain text is written into the declared Media
  text field, so a plugin that marks that field searchable makes it searchable.
- Wire contract: `mediaLyrics.source` gains the value `document`. No schema shape changes.

## Non-goals

- Client viewers beyond the existing web lyrics panel and chapter list.
- Person, funding, season and episode mappings: those are plugin field maps (plugin-podcasts).
- Fetching documents for Encrypted Libraries (they refuse Subscriptions).

## Failure modes

- A fetch over its cap is logged and skipped until the feed is next fetched in full. Any other
  failed fetch is logged and the poll drops the feed validators so the next poll retries. A document that parses to nothing is kept (so it is not
  refetched every poll) and produces no Markers or lines.
- Untitled chapters and chapters marked `toc: false` are skipped.
