## MODIFIED Requirements

### Requirement: Content belonging to another Media imports as its own Media

The scan SHALL import the file as its own Media when the file's content already belongs to another
Media in the scanned Library and the file cannot join the proposed Version group.

#### Scenario: Content already belongs to another Media

- **WHEN** a file otherwise eligible to join a Media has content that already belongs to another Media in the scanned Library
- **THEN** the scan imports the file as its own Media

### Requirement: Imports preserve fingerprint ownership across Libraries

An import SHALL refuse a file whose fingerprint is already owned by Media in another Library in
the target catalog plane, including retained missing or trashed files. A multi-Part store import
with any such Part SHALL refuse the entire write before changing any Media, files, or Markers.
The scan SHALL warn for each conflicting file and continue importing eligible files.

#### Scenario: A Version copied into another library

- **WHEN** a Version's file is copied into another Library and scanned there
- **THEN** the scan records a per-file warning, leaves the source Media and Versions intact, and continues the scan

#### Scenario: A submitted Part already belongs to another Library

- **WHEN** a scan submits a group with a Part whose fingerprint is owned by another Library's Media
- **THEN** the store refuses the group without changing either Library and the scan warns for the conflicting Part and retries with the eligible Parts

## RENAMED Requirements

- FROM: `### Requirement: A Version copied into another library detaches`
- TO: `### Requirement: Imports preserve fingerprint ownership across Libraries`
