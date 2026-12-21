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
- **AND** no other Media, name or count from that Library is disclosed to B

#### Scenario: Last named person is deleted

- **WHEN** the only Profile in an audience is deleted
- **THEN** no viewer can see the Media until an admin changes the audience

### Requirement: The narrowest audience decides

An audience on the Media SHALL decide alone. Otherwise a viewer SHALL be included by every audience
on a container or Collection that holds the Media, parents included. Otherwise the Library access
list SHALL decide.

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

### Requirement: A rule stays with Media that moves

When a Media leaves a restricted container or Collection through a re-match, merge or deletion, the
server SHALL carry its effective audience with the Media in the same transaction, until an admin
clears it. The carried rule SHALL apply together with those of any container or Collection the Media
joins. Merged Media SHALL keep only the viewers allowed by every source.

#### Scenario: Re-match

- **WHEN** a Media in a restricted show is re-matched to an unrestricted show
- **THEN** its audience does not change until an admin clears it

#### Scenario: Re-match into a narrower show

- **WHEN** a Media from a show for A and B is re-matched to a show for A
- **THEN** only A can see it

### Requirement: New Media is held until it is grouped

In a Library with a container audience, new Media SHALL be visible only to an Admin Session until it
has been grouped into its containers.

#### Scenario: New episode of a restricted show

- **WHEN** a scan adds an episode to a show whose audience is A
- **THEN** no other viewer can see the episode at any point during the scan

### Requirement: Older servers refuse a catalog with audiences

A server that does not support audiences SHALL refuse to open a catalog that has them.

#### Scenario: Rolled-back binary

- **WHEN** an older server starts on a catalog that has audiences
- **THEN** it stops with an error and serves no Media

### Requirement: Only an admin changes audiences

Setting an audience, changing an Access Group, and changing the members of a Collection that carries
an audience SHALL require an Admin Session. The server SHALL offer a preview naming who gains and who
loses access, and SHALL record the actor, time, target and previous and new audience. Admin status
SHALL NOT make restricted Media appear in the admin's own browse or search.

#### Scenario: Managed Profile

- **WHEN** a managed Profile tries to set an audience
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

A Profile that is not managed SHALL be able to mark Media Hidden. Hidden Media SHALL be absent from
that Profile's views, search and counts until the Profile uses Reveal. The mark SHALL NOT change any
other viewer's access and SHALL NOT admit anyone.

#### Scenario: Hidden photo

- **WHEN** Profile A hides a photo in a shared Library
- **THEN** A does not find it until Reveal is active
- **AND** other viewers with access see it as before
