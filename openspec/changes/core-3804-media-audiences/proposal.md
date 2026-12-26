# Let an admin choose exactly who can see a Media

Ticket: CORE-3804 (`queue:core:main`). Decision: ADR-0256 (accepted 2026-12-21).

## Why

Access is granted per Library. To let two people see one item, an admin has to make a Library for
it, and there is no way to hide one item from people who have the Library. CORE-3804 asks for this
for photos; the same rule is needed for every kind of Media.

## What Changes

- A new audience setting on a container Entity, a Collection or a Media: "Everyone with library
  access" (the default) or "Only these people". A Library keeps its existing access list.
- People in the audience can use the item without having its Library. Everyone else finds no trace.
- Access Groups: named lists of Profiles and Circle guests that an audience can name.
- "Who can see this" on the item, with a preview of who gains and who loses access.
- A personal Hidden mark that takes Media out of one's own views until Reveal. Managed Profiles and
  Player Profiles cannot use it.
- The shared visibility predicate enforces all of this, and the private-photo leak test covers it.

## Non-goals

- Deny lists, time-limited audiences and per-action permissions such as view but not download.
- Audiences on people, genres, tags or Smart Collections.
- Audiences set by anyone without an Admin Session. Private albums made by other adults
  are a later change (CORE-4973).
- Changing AccessGrant, Collection shares, Mute, Reveal or Encrypted Library unlocking.
- Keeping an item secret from the server's own admin.
- Sending audiences to Origin Nodes or to other servers.

## Failure modes

- A read path skips the shared predicate and leaks an item. A conformance check and the leak test
  must fail.
- A read path knows only Libraries and never shows an admitted item. The leak test's admitted
  viewer must fail.
- A scan or a manager's edit (re-match, unlink, split, merge, purge) widens access. The rule stays
  with the Media, and only an admin can widen it.
- A rule cannot be read. The Media is withheld.
- An older server opens a catalog that has audiences. It must refuse to start.

## Acceptance evidence

- The leak test passes for every read path and byte route on both catalog planes, with an excluded
  viewer, an admitted viewer who lacks the Library, a Hidden item and a control viewer.
- Precedence, revocation and race tests pass.
- Browse and search stay within the time budget recorded in task 1.3 on a large Library.
- Web tests and a rendered check of "Who can see this" in English and French.

## Impact

- `internal/store`: new append-only migrations in both planes, the shared predicate and the callers
  that build a visible-Library list.
- `internal/auth`, `internal/app`: policy rebuilt outside a session, admin mutations, audit, events.
- `internal/web/app`: the audience sheet, Access Groups and "Shared with you".
- Wire: additive fields. Native clients follow in their own repositories.

## Rollback

Every audience can be cleared, which returns the item to Library access. Rolling the binary back
past the migrations requires a catalog backup from before them, because an older server
refuses the newer catalog. Hiding, admission and the web screens land separately, so each can be reverted
without the one before it.
