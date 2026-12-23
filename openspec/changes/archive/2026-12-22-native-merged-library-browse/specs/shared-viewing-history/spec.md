## ADDED Requirements
### Requirement: Native merged library browsing
A merged Library SHALL present native Recommended and Library views with accessible navigation, consistent cards and a server filter.
#### Scenario: Browse the merged catalog
- **WHEN** the viewer opens a merged Library and chooses See all
- **THEN** the viewer reaches the searchable library view with the same grouping and per-source playback choices
#### Scenario: Unavailable source
- **WHEN** a selected source becomes unavailable
- **THEN** the Viewer preserves the source restriction and offers recovery without widening the search
