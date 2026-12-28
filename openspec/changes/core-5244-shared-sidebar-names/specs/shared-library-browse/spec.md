## ADDED Requirements

### Requirement: Personal names for shared sidebar links

The Viewer SHALL let a Profile set or clear a personal display name for a peer or merged library link from its sidebar editor. The name SHALL preserve the link destination, owner name and merge membership.

#### Scenario: Save a name and reorder a link

- **WHEN** the viewer edits a name, reorders the link, and selects Done
- **THEN** the Profile's sidebar shows the new label and order after reload
- **AND** other Profiles continue to see their own labels and order

#### Scenario: Restore a default name

- **WHEN** the viewer clears the edited name and selects Done
- **THEN** the link uses its current default name
- **AND** selecting Cancel instead discards the draft
