## ADDED Requirements

### Requirement: Personal submenus in shared sidebar sections

The Viewer SHALL let a Profile create, name, reorder and remove collapsible submenus in its merged and individual peer library lists. A submenu SHALL contain only links from its section and SHALL preserve the destination, access, visibility and personal label of each link.

#### Scenario: Organize shared library links

- **WHEN** the viewer moves two library links into a named submenu and selects Done
- **THEN** the submenu and its link order persist for that Profile without changing other sections
- **AND** collapsing the submenu conceals its links until it is expanded

#### Scenario: Remove a submenu

- **WHEN** the viewer removes a submenu and selects Done
- **THEN** its links return to the parent section
- **AND** selecting Cancel instead discards the draft
