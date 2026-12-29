## ADDED Requirements

### Requirement: Sidebar customization controls open on demand

The expanded Viewer sidebar and its drawer SHALL expose one Sidebar settings control when the signed-in Profile can edit the sidebar. The control SHALL open the existing layout and organization tools. It SHALL start closed, and closing it SHALL leave the browsing links and the saved layout in place. Existing connection recovery actions SHALL remain accessible.

#### Scenario: A viewer wants to organize the sidebar

- **WHEN** the Profile opens the Viewer sidebar
- **THEN** the usual navigation remains available and Profile edit and reorder controls are hidden
- **WHEN** the Profile opens Sidebar settings
- **THEN** the applicable layout, reorder, and group editors become available
