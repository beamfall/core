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
