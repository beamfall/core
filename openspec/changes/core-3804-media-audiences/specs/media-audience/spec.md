## ADDED Requirements

### Requirement: An audience limits Media to named people

An admin SHALL be able to set an audience on a container Entity, a Collection or a Media. An
audience SHALL name Profiles, Access Groups and Circle guest principals. Where no audience applies,
the Library access list SHALL decide, as before. An audience with nobody left in it SHALL admit
nobody. Smart Collections and Entities that are not containers SHALL NOT accept an audience.

#### Scenario: Only two people

- **WHEN** an admin sets a Media's audience to Profiles A and B
- **THEN** A and B can find and play it
- **AND** Profile C, who has the Library, cannot

#### Scenario: Admitted without the Library

- **WHEN** Profile B is in a Media's audience and does not have its Library
- **THEN** B can find and play that Media
- **AND** B sees the names of its containers, people and genres, with only the members B can see
- **AND** the Library's name, its other Media and its counts are not disclosed to B

#### Scenario: Finding shared Media

- **WHEN** B is admitted to Media in a Library B does not have
- **THEN** B's "Shared with you" list includes it

#### Scenario: Guest outside the Circle's limits

- **WHEN** an admin names a Circle guest for Media that their Circle may not carry
- **THEN** the server refuses and the guest is not admitted

#### Scenario: Last named person is deleted

- **WHEN** the only Profile in an audience is deleted
- **THEN** no viewer can see the Media until an admin changes the audience

### Requirement: The narrowest audience decides

An audience an admin set on the Media itself SHALL decide alone. Otherwise a viewer SHALL be included
by every audience on a container or Collection that holds the Media, parents included. Otherwise the
Library access list SHALL decide.

#### Scenario: Two restricted Collections

- **WHEN** a Media is in one Collection for A and B and another for B and C
- **THEN** only B can see it

#### Scenario: One Media opened wider

- **WHEN** a show's audience is A and one episode's audience is A and B
- **THEN** B can see that episode and no other episode of the show

### Requirement: Other access rules still apply

An audience SHALL replace only the Library access-list check. Reveal, Sealed Libraries,
certification limits, enforced filters, access schedules and playback limits SHALL still apply. In a
restricted or Encrypted Library an audience SHALL only hide, never admit a viewer without the Library.

#### Scenario: Age rating

- **WHEN** a managed Profile is in the audience of a Media above its age rating
- **THEN** it cannot play the Media

#### Scenario: Restricted Library

- **WHEN** a Media in a restricted Library names a Profile without that Library
- **THEN** that Profile finds no trace of the Media or the Library

### Requirement: An excluded viewer finds no trace

For a viewer outside the audience, every query, count, suggestion, generated image, notification,
event, export, compatibility API and byte route SHALL behave as if the Media did not exist. A lookup
by id SHALL answer exactly as for an unknown id. The server SHALL enforce this in the shared
visibility predicate and SHALL withhold the Media if the rule or the viewer cannot be resolved.

#### Scenario: Direct lookup

- **WHEN** an excluded viewer requests the Media, its artwork or its stream by id
- **THEN** each response is the same as for an id that never existed

#### Scenario: Counts and containers

- **WHEN** a viewer is excluded from every episode of a show
- **THEN** the show is absent from browse and search
- **AND** no Library, genre or person count includes it

#### Scenario: Export after losing access

- **WHEN** a viewer who played a Media loses access to it and exports their data
- **THEN** the export has no row for that Media
- **AND** the history returns if access does

### Requirement: A rule stays with Media that moves

When a Media leaves a restricted container or Collection in any way, the server SHALL carry its
effective audience with the Media in the same transaction, until an admin clears it. Merged Media, and
merged containers, SHALL keep only the viewers allowed by every source.

#### Scenario: Unlinked by a manager

- **WHEN** a manager without an Admin Session unlinks an episode from a show whose audience is A
- **THEN** only A can see the episode

#### Scenario: Merged shows

- **WHEN** a show whose audience is A is merged into a show without an audience
- **AND** A has the Library
- **THEN** the remaining show's audience is A
- **AND** an episode added later is visible only to A

#### Scenario: Merged shows when the named viewer lacks the Library

- **WHEN** a manager without an Admin Session merges a show whose audience is A into a show without an
  audience
- **AND** A does not have the Library
- **THEN** A cannot see the remaining show's earlier episodes or any episode added later, until an
  admin confirms it

#### Scenario: Re-match

- **WHEN** a Media in a restricted show is re-matched to an unrestricted show
- **THEN** its audience does not change until an admin clears it

#### Scenario: Re-match into a narrower show

- **WHEN** a Media from a show for A and B is re-matched to a show for A
- **THEN** only A can see it

#### Scenario: Removed by hand

- **WHEN** an admin removes a Media from a restricted Collection
- **THEN** the preview asks whether to keep the audience on that Media

### Requirement: A carried rule counts as a container rule

A carried rule SHALL count as a container's audience, not as one set on the Media itself, so a viewer
needs to be included by it and by every container or Collection the Media joins. An audience an admin
set on the Media itself SHALL move with it unchanged and still decide alone.

#### Scenario: Moved to a narrower show

- **WHEN** an episode of a show whose audience is A and B moves to a show whose audience is A
- **THEN** only A can see the episode

#### Scenario: Moved with its own audience

- **WHEN** an episode whose own audience is A and B moves to a show whose audience is A
- **THEN** A and B can see the episode

### Requirement: Only an admin can widen access

For Media already in the catalog, a change made without an Admin Session, by a person or by the
server, SHALL NOT let anyone past an audience or a Library access list that kept them out. This SHALL
hold for every operation, including those added later.

#### Scenario: Split

- **WHEN** a manager without an Admin Session splits a Media whose audience is A
- **THEN** only A can see each resulting Media

### Requirement: An audience survives a purge

When a Media is purged and its file remains, the server SHALL keep the effective audience. When a
scan imports that file again, the server SHALL apply it in the same transaction.

#### Scenario: Purged and scanned again

- **WHEN** a Media whose audience is A is purged from the trash and its file is scanned again
- **THEN** only A can see it, at any point during the scan

### Requirement: Joining a container admits nobody without an admin

When Media already in the catalog joins a container that has an audience, and no Admin Session makes
the change, the audience SHALL hide the Media from people it leaves out and SHALL NOT admit anyone
who could not see the Media before. An admin SHALL be able to confirm the wider access from the
preview. Media first seen by a scan SHALL take its container's audience in full.

#### Scenario: Manager re-matches into a restricted show

- **WHEN** a manager without an Admin Session re-matches a Media to a show whose audience is B
- **AND** B does not have the Library
- **THEN** B cannot see the Media until an admin confirms it
- **AND** nobody outside the show's audience can see it

### Requirement: New Media is held until it is grouped

In a Library with a container audience, new Media SHALL be visible only to an Admin Session until it
has been grouped into its containers.

#### Scenario: New episode of a restricted show

- **WHEN** a scan adds an episode to a show whose audience is A
- **THEN** no other viewer can see the episode at any point during the scan
- **AND** A can see it once it is grouped

### Requirement: Older servers refuse a catalog with audiences

A server that does not support audiences SHALL refuse to open a catalog that has them.

#### Scenario: Rolled-back binary

- **WHEN** an older server starts on a catalog that has audiences
- **THEN** it stops with an error and serves no Media

### Requirement: Audiences cannot be switched off while in use

The server SHALL refuse to switch audiences off while any audience exists.

#### Scenario: Switching off

- **WHEN** an admin tries to switch the feature off while one Media has an audience
- **THEN** the server refuses and every audience still applies

### Requirement: Only an admin changes audiences

Setting an audience and changing an Access Group SHALL require an Admin Session. So SHALL changing
the members or parent of a Collection, deleting it or restoring it, when it or any Collection above
it carries an audience before or after the change. The server SHALL offer a preview naming who gains and who
loses access, and SHALL record the actor, time, target and previous and new audience. Admin status
SHALL NOT make restricted Media appear in the admin's own browse or search.

#### Scenario: Managed Profile

- **WHEN** a managed Profile tries to set an audience
- **THEN** the server refuses and changes nothing

#### Scenario: Collection inside a restricted Collection

- **WHEN** a manager without an Admin Session adds Media to a Collection whose parent has an audience
- **THEN** the server refuses and changes nothing

#### Scenario: Admin outside the audience

- **WHEN** an admin's Profile is not in a Media's audience
- **THEN** the Media is absent from that Profile's browse and search
- **AND** the management screen lists it to the Admin Session as restricted

### Requirement: Removal takes effect on the next check

After a viewer loses access, the server SHALL refuse that viewer's next request for the Media,
including requests with a token issued earlier. Open streams, subscriptions and party sessions SHALL
end within their existing re-check bounds. An Offline Pack SHALL be withdrawn when its device next
connects, and the preview SHALL say that a device that stays offline keeps its copy until then.

#### Scenario: Removed while playing

- **WHEN** a viewer is removed from the audience during playback
- **THEN** playback stops at the next authorization check
- **AND** the old stream token is refused

### Requirement: Shared screens need their own permission

An audience that names a Profile SHALL NOT open the Media on a shared screen, even one running as
that Profile. Ambient display SHALL be a separate choice that is off by default. A Player Profile
SHALL be allowed in its own right.

#### Scenario: Living-room screen

- **WHEN** a Media's audience is Profile A and Ambient display is off
- **THEN** a shared screen running as A does not show it

### Requirement: Only people who gain access are notified

The server SHALL notify a Profile that gains access through an audience. It SHALL NOT notify a
viewer who loses access.

#### Scenario: Audience changed from A to B

- **WHEN** an admin replaces Profile A with Profile B in an audience
- **THEN** B is notified
- **AND** A receives nothing

### Requirement: A Profile can hide Media from itself

A Profile that is neither managed nor a Player Profile SHALL be able to mark Media Hidden. The server
SHALL refuse the mark from a managed Profile or a Player Profile. Until the marking
Profile uses Reveal, Hidden Media SHALL be absent for it from every read path and byte route. The mark SHALL NOT change any
other viewer's access and SHALL NOT admit anyone.

#### Scenario: Hidden photo

- **WHEN** Profile A hides a photo in a shared Library
- **THEN** A does not find it until Reveal is active
- **AND** other viewers with access see it as before

#### Scenario: Player Profile cannot hide Media

- **WHEN** a Player Profile tries to mark Media Hidden
- **THEN** the server refuses
- **AND** the Media stays visible to that Player Profile as before
