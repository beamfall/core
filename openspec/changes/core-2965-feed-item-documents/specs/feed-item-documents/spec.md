## ADDED Requirements

### Requirement: Plugin-declared feed item documents

The subscription poller SHALL fetch, for each catalogued feed item, the documents its Library
plugin's scraper maps to a generic document kind (`chapters` or `transcript`), and SHALL store each
fetched document against the item's Media and kind. Core SHALL NOT name the item elements; they
come from the plugin declaration.

#### Scenario: Mapped transcript is fetched and stored

- **WHEN** a plugin maps kind `transcript` to an item element and a polled item links a WebVTT
  document through it
- **THEN** the document is fetched and stored for that item's Media with kind `transcript`

#### Scenario: Unchanged document is not refetched

- **WHEN** a later poll sees the same document URL for the same item
- **THEN** no fetch is made

#### Scenario: No declaration

- **WHEN** the Library plugin declares no document mapping
- **THEN** no document is fetched

### Requirement: Document fetches stay inside the egress guard

Document fetches SHALL go through the scrape engine's SSRF-checked client, SHALL be capped at
1 MiB for chapters and 4 MiB for transcripts, and one poll SHALL make at most 24 document fetches.

#### Scenario: Oversized document

- **WHEN** a linked transcript exceeds 4 MiB
- **THEN** nothing is stored and the poll does not drop the feed validators for it

#### Scenario: Failed fetch retries

- **WHEN** a document fetch fails for another reason
- **THEN** nothing is stored and the poll drops the feed validators so the next poll retries

#### Scenario: Private address

- **WHEN** a document URL resolves to a private address
- **THEN** the fetch is refused and nothing is stored

### Requirement: Chapters from documents and show notes

A chapters document SHALL become detected Markers with method `chapter-document`, one per titled
chapter not marked `toc: false`. An item description holding two or more ascending timestamps at
line starts SHALL become detected Markers with method `chapter-notes`. The `markers` read SHALL
serve only the chapter Markers of the highest source present: `chapter-document`, then
`chapter-import`, then `chapter-notes`.

#### Scenario: Chapters document

- **WHEN** an item's chapters document lists three titled chapters
- **THEN** `markers` for its Media returns three Markers at their start times

#### Scenario: Show-notes fallback

- **WHEN** an item without a chapters document has a description with lines `00:00 Intro` and
  `05:30 Interview`
- **THEN** `markers` returns two Markers titled `Intro` and `Interview`

#### Scenario: Document beats show notes

- **WHEN** an item has both a chapters document and timestamped show notes
- **THEN** `markers` returns only the `chapter-document` Markers

### Requirement: Transcripts on the wire and in search

A stored transcript document in SRT, WebVTT, JSON `segments[]`, HTML or plain text SHALL be served
by `mediaLyrics` with source `document`, ahead of every other source, timed when the format carries
times. When the mapping names a Media text field the plugin declares, the transcript's plain text
SHALL be written to that field.

#### Scenario: Timed transcript

- **WHEN** an audio item's stored transcript is an SRT document
- **THEN** `mediaLyrics` returns `synced: true`, source `document` and one line per cue with its
  start time

#### Scenario: Searchable text

- **WHEN** the mapping names the plugin's text field `transcript`
- **THEN** that field holds the transcript text without timestamps
