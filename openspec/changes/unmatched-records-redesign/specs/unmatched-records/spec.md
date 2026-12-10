## ADDED Requirements

### Requirement: The library selector filters Unmatched records

The Unmatched records page SHALL filter its list by the selected library, defaulting to all
libraries, and each queue row SHALL carry its library ID. The rescan action SHALL name the library
it rescans and SHALL be unavailable while "All libraries" is selected.

#### Scenario: Filtering by library

- **WHEN** the queue holds rows from the TV and Training libraries and the owner selects TV
- **THEN** only TV rows are listed, and the rescan button reads "Rescan TV"

### Requirement: Hiding records says that nothing is deleted

The action that hides every listed record SHALL say that it hides them from the list, and SHALL
state beside the button, not only in its dialog, that nothing is deleted.

#### Scenario: The hide-all button

- **WHEN** the page lists records
- **THEN** the button reads "Hide all from this list…" and "Nothing is deleted" is visible beside it

### Requirement: A group leads with its best candidate

The group panel SHALL show a one-line reason, then the best candidate with a primary action that
matches every file in the group, then the other candidates. Catalog search, catalog ID entry and
per-file fixes SHALL be behind disclosures that start closed.

#### Scenario: A below-threshold group

- **WHEN** the owner opens a group of 118 files whose best candidate scored below the threshold
- **THEN** the panel shows that candidate with "Match all 118" as its primary action
- **AND** catalog search and per-file fixes are collapsed

### Requirement: Bulk matching reports progress and results

A bulk match SHALL show a progress bar with the number done, failed and total, and when it ends a
summary of how many files matched to which title, with the failures listed on request.

#### Scenario: A bulk match with failures

- **WHEN** a bulk match of 118 files finishes with 2 failures
- **THEN** the page reports 116 matched and 2 failed, and can list the 2 failures

### Requirement: The group list can be searched, sorted, filtered and navigated

The group list SHALL fill the available height and SHALL offer search by name or folder, sort by
file count, closeness to the threshold, score or name, and filters by reason (just under the
threshold, no result, ambiguous) showing counts. j and k SHALL move the focus between groups, x
SHALL toggle selection, and Enter SHALL match the focused group to its best candidate after the
same confirmation the button gives.

#### Scenario: Keyboard

- **WHEN** focus is in the group list and the owner presses j twice and then Enter
- **THEN** the third group is focused and its best-candidate match starts

### Requirement: Groups can be acted on together

The owner SHALL be able to select several groups and match each to its own best candidate, or
hide them, in one action, with the progress and summary above.

#### Scenario: Bulk match of two groups

- **WHEN** two groups of 118 and 16 files are selected and the owner chooses "Match best (134)"
- **THEN** each group is matched to its own best candidate and the summary reports both
