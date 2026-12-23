# manage-sources Specification

## Purpose

Keep file libraries and plugin-provided sources, such as live TV lineups, apart in Manage, so each offers only the controls that apply to it and is set up through its plugin's declared forms.

## Requirements

### Requirement: Console provides a separate Sources destination

Console SHALL expose Sources alongside Libraries in navigation and settings search. Sources SHALL display plugin-declared remote sources and their setup. Libraries SHALL offer file-based libraries and setup. Existing source bookmarks SHALL continue to reach the correct settings. The host and admin restrictions SHALL continue to apply.

#### Scenario: Configure a live source without opening Libraries

- **WHEN** an authorized manager opens Console Sources or follows the Live source action from Manage
- **THEN** they can configure the lineup in Sources and reach the playlist and optional guide without visiting Libraries
- **AND** an existing library bookmark targeting that source resolves to its source settings

#### Scenario: Add to an empty group

- **WHEN** the server has only file libraries and the manager opens Sources
- **THEN** the page offers the permitted source types and excludes file library setup
