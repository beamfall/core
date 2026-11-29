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

### Requirement: Grid Section Sources accept declared listener choices

Core SHALL expose the ordered progress filter and sort choices and their defaults on the declaring grid Section. A Source read addressed by Library, Layout and Section SHALL use the declared Source and apply the requested settings before pagination. An omitted choice SHALL use the corresponding declared default. An explicit setting outside the choices or conflicting with a fixed setting SHALL return an INVALID GraphQL error.

#### Scenario: Open a grid and change the progress filter

- **WHEN** a client opens a declared grid without a progress filter and later requests another declared filter
- **THEN** the first read uses the default and each subsequent page uses the requested filter against the calling Profile's playback progress
- **AND** the `any` choice includes every progress state among visible Source items

#### Scenario: Choose a person-relation sort

- **WHEN** a grid declares several person-relation sorts and the client chooses one by key and credit role
- **THEN** Core applies that key and role to the full eligible result before taking the requested page

#### Scenario: Keep a fixed setting

- **WHEN** a client omits a setting on a fixed grid or echoes the fixed value
- **THEN** Core uses the fixed setting
- **AND** legacy Source reads without Layout and Section identifiers retain their existing behavior
