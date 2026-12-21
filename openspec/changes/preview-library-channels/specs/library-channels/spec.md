## ADDED Requirements

### Requirement: Try a library channel
The development viewer SHALL offer a clock-based schedule from a selected visible library and play through the authenticated Beamfall player without changing the saved queue or watch history.

#### Scenario: Join live
- **WHEN** a viewer tunes a channel
- **THEN** the viewer reloads authorized items, excludes locked or untimed items and starts the current programme at the live offset

#### Scenario: Change identity
- **WHEN** the active profile or reveal state changes
- **THEN** the viewer discards the prior lineup and playback

### Requirement: Custom schedules and shared time axis
The development viewer SHALL show visible library presets and the profile's custom channels on a common clock. Managers may save a named repeating channel using the existing channel mutations, a visible library, optional plugin grouping and ordering policy.

#### Scenario: Filter before scheduling
- **WHEN** a viewer chooses a grouping value in the editor
- **THEN** only eligible items matching that value are scheduled and the viewer can preview the result before saving

#### Scenario: Browse and tune
- **WHEN** the viewer moves the guide forward and tunes a row
- **THEN** the guide shows upcoming programmes at their scheduled times and playback joins the current programme using a fresh authorized read

#### Scenario: Edit
- **WHEN** a manager edits a supported private channel and reloads the guide
- **THEN** the saved channel retains the new name, filter and order without changing unrelated channels

### Requirement: Plugin-controlled selection
The viewer SHALL consult the Virtual Channels provider using the source plugin's media classes and capabilities before listing presets or offering custom sources.

#### Scenario: Independent live lineup
- **WHEN** the provider excludes a library or marks it manual only
- **THEN** no preset appears and excluded sources are unavailable for channel creation

### Requirement: Recursive folder channels
A manager SHALL be able to start a channel definition from a catalog folder and include playable videos below it. This selection must not expand to the whole library if the folder becomes unavailable.

#### Scenario: Nested archive
- **WHEN** the viewer tunes a folder channel
- **THEN** resolve visible videos via the authorized folder listing including nested folders, without duplicate IDs, hidden media or sibling folders

#### Scenario: One channel per subfolder
- **WHEN** a manager saves the separate channels option
- **THEN** each direct child folder with videos yields a named channel including its own descendants, and refresh discovers new child folders

### Requirement: Profile-aware programme selection
The guide SHALL default each ordered video container to the profile's Next Up selection and allow a per-container Any episode override shared by that profile's channels. It SHALL preserve library, grouping and folder restrictions and leave playback history unchanged.

#### Scenario: Follow an ordered container
- **WHEN** eligible children belong to an ordered video container
- **THEN** schedule only its in-progress or next child under the viewer's normal Next Up rules and do not advance the profile when the channel rolls over

#### Scenario: Independent viewing
- **WHEN** the viewer selects Any episode for a container
- **THEN** choose from its eligible children regardless of progress and retain that choice when the guide reloads

### Requirement: Automatic viewing order
The preview SHALL use source plugin guidance for a numbered container unless the profile overrides it. Missing guidance SHALL keep Next Up. Automatic selection SHALL NOT write preferences.

#### Scenario: Override and restore
- **WHEN** a viewer explicitly chooses Next Up or Any episode and later returns to Auto
- **THEN** respect the explicit choice until cleared and resume plugin guidance afterwards
