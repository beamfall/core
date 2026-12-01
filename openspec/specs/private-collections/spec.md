# private-collections Specification

## Purpose

Let a Profile keep a static Collection private to itself, with a chosen cover, without leaking that the Collection exists to any other Profile and without widening what Media a viewer can see (CORE-2992).

## Requirements

### Requirement: A Profile can keep a private Collection

A Profile SHALL be able to create a Collection marked private. A private Collection SHALL be
owned by the creating Profile and SHALL support rename, trash, restore, adding and removing
Media, reordering and choosing a cover Media, by its owner only, from any Device role except a
player-bound display. A household Collection SHALL keep requiring a manager Device to edit.

#### Scenario: Viewer device creates a private Collection

- **WHEN** a Profile on a viewer-role Device creates a private Collection in a visible Library
- **THEN** the Collection is created, is reported `private`, and lists for that Profile

#### Scenario: Viewer device cannot create a household Collection

- **WHEN** a Profile on a viewer-role Device creates a Collection that is not private
- **THEN** the request is refused as forbidden and nothing is written

### Requirement: Another Profile never learns a private Collection exists

A private Collection SHALL NOT appear in any other Profile's Collection list, Source feed,
Station seed or Collection read, and every mutation naming it from another Profile SHALL fail
exactly as an unknown Collection id does. A read without a viewer Profile SHALL NOT return a
private Collection.

#### Scenario: Other Profile lists and mutates

- **WHEN** Profile B lists Collections, reads the `collection` Source for Profile A's private
  Collection, or renames, trashes or adds Media to it
- **THEN** the list omits it, the feed is empty and each mutation answers "unknown collection"

### Requirement: A Collection never reveals Media the viewer cannot see

Members and the cover of every Collection SHALL be filtered by the viewer's Library visibility,
Reveal and Sealed state; hidden members are dropped from counts and order, and a hidden cover is
reported empty. Adding Media the viewer cannot see SHALL fail as "media not found".

#### Scenario: Cover in a restricted Library

- **WHEN** a Collection's cover Media becomes invisible to the viewer
- **THEN** the Collection reports no cover and no member count for that Media
