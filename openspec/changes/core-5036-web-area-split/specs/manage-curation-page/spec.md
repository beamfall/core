## MODIFIED Requirements

### Requirement: The page states its purpose

The item editor SHALL hold these tools in a tab titled "Versions & links" and the tab SHALL say,
before any subject is open, that it shows the files behind an item, links its extras and alternate
editions, and orders the items in a group.

#### Scenario: Manager opens the page

- **WHEN** a manager opens `/manage/curation`, or the Versions & links tab, with no subject open
- **THEN** the tab explains those three jobs and the item picker above it invites a search

### Requirement: Subjects are found by search

The tab SHALL take its subject from the item editor's picker, which searches the catalog and SHALL
NOT require a raw ID or a subject type. An Entity result SHALL open the group view and a Media result
the item view, and the open subject SHALL be kept in the address.

#### Scenario: Manager picks a search result

- **WHEN** the manager searches on this tab and picks a Media result
- **THEN** the item view opens for it and the address is `/manage/items/<id>/versions`

#### Scenario: Reload keeps the subject

- **WHEN** `/manage/items/<id>/versions?as=entity`, or the older `/manage/curation` address with
  `open=<id>&as=entity`, loads
- **THEN** the group view opens for that Entity without a search

### Requirement: No duplicate field editor

The tab SHALL NOT list a subject's fields; an item's fields SHALL be edited in the Details tab of the
same item editor.

#### Scenario: Item view

- **WHEN** an item view is open
- **THEN** the Details tab beside it opens the same item's fields, and the item view shows no fields
  table
