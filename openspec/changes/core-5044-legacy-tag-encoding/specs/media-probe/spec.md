## ADDED Requirements

### Requirement: Tag text that is not UTF-8 is read as Windows-1252

Every probe that returns tag or chapter text SHALL read each string that is not valid UTF-8 as
Windows-1252, and SHALL return each valid UTF-8 string unchanged. Each string is judged on its own.
A string that is valid non-ASCII UTF-8 except for a character cut off at its end SHALL lose only
that partial character.

#### Scenario: A Latin-1 artist keeps its accent

- **WHEN** an MP3 whose only tag is ID3v1 holds the artist "Udo Jürgens" in Latin-1
- **THEN** the probe returns "Udo Jürgens"

#### Scenario: One file mixes encodings

- **WHEN** a file's title is Windows-1252 and its artist is valid UTF-8
- **THEN** the probe returns both with their accented characters

### Requirement: A scan repairs stored text damaged by an earlier probe

A scan SHALL probe an unchanged file again when its Media's title, or a parser field that depends on
the probe, holds U+FFFD, and SHALL apply the new parse under the usual field ownership rules, keeping
the Media's id. A file whose new parse was imported SHALL NOT be probed again for this reason while its
content is unchanged. A file that was not reached, or could not be probed, SHALL be tried by a later scan.
A file an operator pinned as a Part, or a motion Part, SHALL NOT be probed for this reason, since a scan
leaves its Media as the operator arranged it.

#### Scenario: A damaged artist is repaired by a rescan

- **WHEN** an unchanged file's parser-owned artist holds U+FFFD and the Library is scanned
- **THEN** the artist holds the text read from the file's tags

#### Scenario: A manual edit is kept

- **WHEN** an operator edited the damaged field by hand
- **THEN** the scan leaves the edited value alone

#### Scenario: Pinned Parts are left alone

- **WHEN** an operator combined files whose Media holds U+FFFD
- **THEN** later scans neither probe those files for it nor change the Media's text

#### Scenario: An interrupted scan resumes

- **WHEN** a scan stops after repairing some files and later resumes
- **THEN** the remaining files are repaired and no file recorded before the stop is probed again

#### Scenario: A tag that really holds U+FFFD is read once

- **WHEN** a file's tag still yields U+FFFD after the repair scan
- **THEN** later scans do not probe the unchanged file again
