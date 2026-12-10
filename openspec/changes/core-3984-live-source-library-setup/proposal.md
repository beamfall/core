# Set up a Live TV library from the Create Library dialog

Ticket: CORE-3984 (`queue:core:main`).

## Why

The web Create Library dialog asks a Live TV library for a server folder, but a live-source
plugin reads its lineup from an address the owner enters (ADR-0244 D6). Nothing in Core writes the
live-source secret the executable's provider reads, so a Live TV library could not be set up from
any client.

## What Changes

- New manager-only (Admin Session) GraphQL pair: `setLiveSourceConfig(libraryID, playlistURL,
  guideURL, headers, groups)` stores the settings in the platform secret store under the
  Library's live-source secret ref and queues a guide refresh; `liveSourceConfig(libraryID)`
  answers only whether settings are saved. Neither returns, logs nor echoes a value in an error.
- Only `http` and `https` addresses with a host and no user name or password are accepted.
  Headers are sent to the playlist's server, and to the guide only when it shares the playlist's
  origin.
- A Library bound to a plugin that declares `live-source` takes no folders: `createLibrary` and
  `setLibraryRoots` refuse roots for it.
- Web: for such a plugin the Create Library dialog asks for the playlist address, an optional
  guide address, optional headers and an optional group filter instead of a folder, and library
  settings can replace them later. Strings ship in all five locales.
- Additive wire change: client-core-wire 3.25.0.

## Non-goals

- Reading saved values back to a client.
- Removing the secret when a library is purged (follow-up ticket).
- Native clients' setup screens.
