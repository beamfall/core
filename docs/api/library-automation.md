# Library Automation Contract

The Library Automation Contract is a documented, read-only subset of the `/v1`
developer API. Request tools and library automation use it to ask what the
library already holds (ADR-0159 §2). It adds no acquisition: Beamfall does not
search for, download or import anything on a tool's behalf, and ships no client
for an external download manager (ADR-0159 §1). The tool owns its requests and
its downloads; Beamfall answers questions about the library.

Core is domain-agnostic. An external identifier is an opaque `scheme` and
`value` pair, such as `example.db` and `item-7`. Core names no scheme: plugins
attach identifiers and declare which scheme each of their scrapers looks up by.

## Profile

Version 0 is these four reads. Every one accepts a scoped Developer API key with
`read-catalog`, or an enrolled device Session, and is Reveal-filtered and
Profile-bound like every other catalog read.

| Question | Route | Answer |
|---|---|---|
| Which Media carry this identifier? | `GET /v1/media?scheme=&value=` | Up to 20 Media with their identifiers |
| Which Media own the file at this path? | `GET /v1/lookup/path?path=` | Up to 20 Media with their identifiers |
| Is this item, or how much of it, in the library? | `GET /v1/availability?scheme=&value=` or `?mediaID=` | Status, counts and up to 50 present Media |
| What is this Media? | `GET /v1/media/{mediaID}` | One Media with its identifiers |

[`request-tools.md`](request-tools.md) shows how a tool combines these with a
targeted scan and the event stream. [`reference.md`](reference.md) has every
route's full schema. Every request and response shape below is pinned by a
golden corpus in core, `internal/conformance/testdata/library-automation/`,
which `TestGoldenLibraryAutomation` regenerates with `BEAMFALL_UPDATE_GOLDEN=1`.

Media the caller cannot see are left out exactly as absent ones, on every route.
No answer says whether hidden content exists.

## Lookup by path

```http
GET /v1/lookup/path?path=/media/library-main/Example/example.mkv
Authorization: Bearer bfk_...
```

```json
{"media":[{"id":"media-alpha","libraryID":"library-main","title":"Example","externalIDs":[{"scheme":"example.db","value":"item-7"}]}]}
```

`path` must be absolute, as the server sees it; it is cleaned (`..` and
duplicate separators resolved) before matching. Only files still present match:
a file the scanner has marked missing does not. A tool that writes into a path
mapped differently on its own host translates the path first. A file normally
belongs to one Media; duplicate imports can share one until a dedupe pass
resolves them.

## Availability

```http
GET /v1/availability?scheme=example.db&value=container-9
Authorization: Bearer bfk_...
```

```json
{"status":"partial","known":2,"present":1,"media":[{"id":"media-alpha","libraryID":"library-main","title":"Example"}]}
```

Send exactly one form: `scheme` with `value`, or `mediaID`. Anything else is
`400`.

An identifier matches two sets of Media:

- the Media that carry it as an external identifier, and
- the Media whose metadata match came from a plugin scraper whose by-ID lookup
  scheme is that scheme, with the identifier as the matched candidate.

The second set lets an identifier for a container count its member Media, even
though no single member carries the container's identifier. It is the same
scraper-to-scheme mapping the compatibility catalog uses to report container
provider identifiers.

| Field | Meaning |
|---|---|
| `known` | Matched Media in Libraries the caller can see, trashed Media included |
| `present` | Matched Media not in the trash |
| `status` | `unavailable` when `present` is 0, `available` when `present` equals `known`, `partial` otherwise |
| `media` | The present Media, at most 50; the counts cover every match |

Server-side trash is on by default, and a trashed Media is not playable, so it
counts toward `known` but not `present`. A Media purged from the trash is gone
and counts in neither. Neither does a Media in a Library or behind a Reveal
restriction the caller cannot see.

`known` counts only Media the library has imported. Core does not know how many
members a container has upstream, so a container with members never imported
reads `available` when every imported member is present. A tool that needs
completeness compares `present` with its own upstream count.

## Limits of version 0

- No per-group counts within a container, and no file-presence check in the
  availability answer; use the path lookup for a file.
- No write routes. A tool triggers a scan through `POST /v1/scans` with the
  `ingest` scope, outside this profile.
- Scraper candidates are read without a dedicated index, so availability by
  identifier costs a scan of the metadata match table on very large catalogs.

## Compatibility

The profile follows the `/v1` stability promise: within this major version,
routes and fields are only added, and clients ignore fields they do not know.
Changes to the profile are listed below, newest first.

## Changelog

- **v0** (Developer API 1.3.0, CORE-4258): adds `GET /v1/lookup/path` and
  `GET /v1/availability`, and names the profile, which includes the existing
  `GET /v1/media?scheme=&value=` (CORE-1698) and `GET /v1/media/{mediaID}`.
