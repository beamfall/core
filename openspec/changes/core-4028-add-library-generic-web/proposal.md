# Web Console renders Add a library from plugin-declared types

Ticket: CORE-4028. ADR-0248. Builds on CORE-4019 (`libraryTypes`, typed `createLibrary`).

## Why

The Console's Add a library flow hard-codes which plugins exist, what each is called, how it is
described, which icon it shows and which form it needs. Podcasts and Live TV need bespoke forms,
and a third-party plugin of the same kind gets none. The owner asked that "the plugins should
define their details and whats needed". Core now serves each plugin's declared library types.

## What Changes

- Step 1 lists `libraryTypes` as described cards grouped by `group` (local, remote), with the
  plugin's icon, name and description. The web app keeps no per-type copy, icons or kind tables.
- Step 2 renders the type's setup generically: a folder picker bounded by `folders.min/max`, and
  one renderer per field type (text, url, url-list with optional importer search, text-list,
  select, toggle, header-list). Secret fields are write-only inputs that are never prefilled.
- The host keeps one lead sentence per setup kind (folder, feed, provider); those are host UI
  strings.
- Refusals from core (`{field, index, code}`) show on their field, and on the list item for an
  index. Feed addresses core could not follow keep the Library: the flow shows the saved Library
  read-only and offers to retry the refused addresses against that Library.
- A failed `libraryTypes` read shows an error with retry; the flow never falls back to another
  setup. Store-host filtering is the server's (ADR-0248 D5); the web app does not hide types.
- The hard-coded tables, per-type strings, `FeedSourceFields` and the bespoke live-source form in
  the add flow are removed.

## Impact

Web only: `internal/web/app/src/areas/console/sections/`, `src/lib/libraryTypes.ts`,
`src/strings/`. No wire change beyond CORE-4019.
