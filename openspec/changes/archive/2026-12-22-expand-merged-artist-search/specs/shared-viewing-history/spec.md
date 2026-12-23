## ADDED Requirements
### Requirement: Related results for a merged artist search
A merged music directory SHALL show accessible albums and tracks for an exact artist search in addition to the artist result.
#### Scenario: Search an artist
- **WHEN** the viewer enters a matching artist name in the merged Artists search
- **THEN** album links and paged tracks follow the selected servers and artist relationships, even when their titles omit the search term
#### Scenario: Clear search
- **WHEN** the viewer changes or clears the search
- **THEN** unrelated results disappear and only the current search can supply playback choices
