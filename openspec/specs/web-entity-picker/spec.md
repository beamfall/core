# web-entity-picker Specification

## Purpose
Defines the web picker that lets managers search for a Media, Entity or Collection member by title and pick or edit it, in place of typing a raw id.

## Requirements

### Requirement: Managers pick Media and containers by title

Every web Manage or Console field that identifies a Media item or an Entity SHALL offer a
search-and-pick control instead of a bare id text box. The control SHALL search by title through
the `searchResult` field, list each match with its poster, kind and Library, and give the page the
picked item's id. A field that accepts only Media or only Entities SHALL list only that kind.

#### Scenario: Pick by title

- **WHEN** a manager types part of a title into the field and chooses a listed match
- **THEN** the page receives that match's id and the field shows the match's title, kind and
  Library

#### Scenario: Paste an id

- **WHEN** a manager types or pastes text with no spaces and chooses "Use this ID"
- **THEN** the page receives that text as the id, as the old text box did

#### Scenario: Several items

- **WHEN** a field takes several ids
- **THEN** each pick adds one removable chip, "Use these IDs" splits pasted text on commas and
  spaces, and the page receives the chips' ids in order without duplicates

### Requirement: The picker is an accessible combobox with honest states

The control SHALL expose combobox semantics (labelled input, listbox, options) with arrow-key,
Enter and Escape handling from the shared Astryx primitive. While a search is in flight it SHALL
say it is searching; a query with no matches SHALL say so; a failed search SHALL say search is
unavailable without clearing the typed text.

#### Scenario: Search fails

- **WHEN** the search request fails
- **THEN** the list shows the unavailable message and "Use this ID" still works

### Requirement: A picked item links to where it is edited

A picked item SHALL show an Open link to its viewer detail page and, for Media, an Edit link to
its item editor. In the item editor itself, the header that names the chosen item SHALL show the Open
link, and the Details tab stands in for the Edit link.

#### Scenario: Edit from a pick

- **WHEN** a manager picks a Media item in a field outside the item editor and follows Edit
- **THEN** the item editor opens on Details for that Media id

#### Scenario: Pick in the item editor

- **WHEN** a manager picks a Media item in the item editor
- **THEN** the header names the item and shows Open, and its Details tab edits that Media id
