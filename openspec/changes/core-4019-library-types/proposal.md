# Plugin-declared library types in core

Tickets: CORE-4019 (host contract) and CORE-4017 (default folder for feed libraries). ADR-0248.

## Why

Adding a library assumes every plugin reads folders. Podcasts follows feeds and Live TV reads a
provider's playlist, so the web app carries per-plugin copy, icons and forms, and a third-party
plugin of the same kind gets none of them. Plugin SDK v0.7.4 lets a plugin declare its library
types (`Bundle.LibraryTypes`), each with a setup kind (`folder`, `feed` or `provider`), folder
bounds and typed setup fields. Core has to expose and enforce those declarations.

## What Changes

- New GraphQL read `libraryTypes`: every library type of every visible plugin, with display name,
  description, icon, group, family scope and setup spec. A plugin built before v0.7.4 gets one
  synthesised folder type (ADR-0248 D6). Suppressed plugins are omitted, and on App Store and Play
  hosts types whose plugin declares a `StoreSensitivity` are omitted (D5).
- `createLibrary` takes an optional `libraryType` and `setup` list. Core resolves the type,
  validates folders and values against its declaration with the SDK validator before anything is
  stored, and refuses with field-keyed reasons that never quote a value.
- After the Library is created core applies the setup by kind:
  - `provider` on a live-source plugin: the `playlist`, `guide`, `headers` and `groups` values are
    written to the existing per-Library live-source secret store. They are never stored in the
    catalogue, logged, echoed or returned.
  - `feed`: core follows every address in the type's `url-list` fields; a feed that cannot be
    followed keeps the Library and is reported by index.
- A feed library created with no folder gets a server-managed folder under the data directory,
  saved as its folder so it shows in the library's details and can be changed later (CORE-4017).
- The ADR-0122 contract registry records the additive GraphQL fields as a minor version.

## Impact

`internal/graph` (library types read, createLibrary), `internal/app` (default feed folder
wiring), GraphQL schema and contract registry. Web rendering lands separately (CORE-4028).
