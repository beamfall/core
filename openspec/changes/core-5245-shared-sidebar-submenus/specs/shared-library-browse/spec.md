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

### Requirement: Freeform sidebar layout

The Viewer SHALL offer a Profile-scoped Freeform layout with no required local, peer or merged library headings. The Profile SHALL be able to place any available library link at the top level or in a personal submenu irrespective of source. A link SHALL retain its exact source and route. Switching layouts SHALL retain both configurations independently.

#### Scenario: Group links from several sources

- **WHEN** the viewer enables Freeform and places local, peer and merged links in the same submenu
- **THEN** the submenu appears with those links and without fixed source headings
- **AND** switching back to the server layout restores its previous settings
