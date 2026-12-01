## ADDED Requirements

### Requirement: Duplicate merges stay inside the caller's Profile scope

A duplicate merge SHALL resolve the caller's live Library, Reveal, certification and grant policy
under the catalog writer, SHALL refuse a survivor the caller cannot see as not found, and SHALL
trash only the duplicates the caller can see.

#### Scenario: A hidden duplicate is left alone

- **WHEN** a Profile merges a duplicate cluster in which one copy is above its certification ceiling
- **THEN** only the visible copies are trashed and the hidden copy stays live

#### Scenario: A hidden survivor is refused

- **WHEN** a Profile merges keeping a Media it cannot see
- **THEN** the merge fails as not found and nothing is trashed
