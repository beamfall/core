## ADDED Requirements

### Requirement: Continuous audio playlist
The web audio player SHALL preserve an open playlist during same-queue advances, suppress the duplicate inline preview, label the Playlist distinctly from Play Queue, and offer legible, usable track controls.

#### Scenario: Advance with an open list
- **WHEN** playback advances automatically or the listener chooses another track
- **THEN** the drawer remains mounted without replaying entrance motion and the current indicator follows the track

#### Scenario: Open a single audio link
- **WHEN** a direct audio link has no queue and its visible container provides an ordered audio list containing the item
- **THEN** the player offers that list without overriding a supplied queue or standalone playback policy
