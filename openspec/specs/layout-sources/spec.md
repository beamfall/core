# layout-sources Specification

## Purpose

How Core resolves a layout Section's declared Source options (credit role, progress filter and sort) within the visible Source result before pagination.

## Requirements

### Requirement: Section Sources resolve declared credit and grid options

Core SHALL expose and honor a Source's declared credit role and a grid's declared progress filter and relation-based sort. It SHALL apply them within the visible Source result before pagination. Unset options SHALL preserve normal Source behavior.

#### Scenario: List people with a declared role

- **WHEN** a person Source specifies a credit role from its bundle
- **THEN** only people with that role on visible Media within their Library qualify

#### Scenario: Filter by profile progress

- **WHEN** a grid selects not-started, in-progress or finished Media
- **THEN** the calling Profile's playback state determines eligibility on every page

#### Scenario: Page a relation-sorted grid

- **WHEN** a grid sorts by a declared person's credit role or a declared ordered container's child position
- **THEN** the full eligible result is ordered by that key before paging, with missing keys last and ties broken by title and ID
