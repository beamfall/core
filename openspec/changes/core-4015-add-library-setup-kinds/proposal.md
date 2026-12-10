# Add a library by how it is set up: files, feeds or a provider

Ticket: CORE-4015 (`queue:core:main`).

## Why

The Console's Create Library dialog shows every type as an identical tile and then always asks for
a server folder. Podcasts are followed from feeds and Live TV reads a provider's playlist and
guide, so "pick a folder" is the wrong first question for them, and the tiles say nothing about
what each type is.

## What Changes

- Web only. The dialog becomes two steps. Step 1 lists types as described cards, grouped "From
  files on this server" and "From the internet or a provider", as one keyboard radio group.
  First-party types that are not installed are shown muted and link to the Plugins page. Step 2
  asks only what that type needs.
- The setup kind comes from what the plugin already declares, using Core's own rules, not a web
  list: `live-source` in the plugin's capabilities means a provider (CORE-3984 form); an importer
  in the `subscriptions` category means a feed library (the rule `feedLibraries` uses); anything
  else is a folder library. Third-party plugins get a generic description for their kind.
- Feed libraries: step 2 takes feed addresses (pasted or found by search) plus the folder episodes
  download to. The library is created with that folder, then each feed is followed; a feed the
  server refuses is reported and the library is kept.
- Live TV stays hidden on App Store and Play hosts.
- Strings in all five locales.

## Why no plugin contract change

Plugins already declare everything the dialog needs (capabilities and importer categories), and
the server already accepts a library without roots. A new declarative field would duplicate those
facts and need a wire bump and consumer repins, so no ADR is needed.

## Non-goals

- Rootless feed libraries. `followFeed` still downloads episodes into the library's first folder;
  a server-managed default download location is a follow-up ticket.
- Native clients' add-library screens.
