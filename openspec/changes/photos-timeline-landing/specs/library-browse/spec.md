## ADDED Requirements

### Requirement: A Timeline Library lands on its Timeline

In a Library whose plugin has a Timeline, the web viewer SHALL list the Timeline as the Library's
first pivot, ahead of Recommended, and the sidebar SHALL open the Library on it unless the viewer
last used another pivot of that Library.

#### Scenario: First visit opens the Timeline

- **WHEN** a viewer who has not opened a photos Library before picks it in the sidebar
- **THEN** the Library opens on its Timeline, listed as the first pivot

#### Scenario: A remembered pivot wins

- **WHEN** a viewer last left a photos Library on Recommended and picks it in the sidebar again
- **THEN** the Library opens on Recommended

#### Scenario: Scrub within the budget

- **WHEN** a viewer drags the date rail of a photos Library to a month and releases
- **THEN** that month's first item is on screen within 300 ms
