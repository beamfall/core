## ADDED Requirements

### Requirement: Web show browsing
Web SHALL offer case-insensitive episode title search for local audio shows in a feed library and for subscription catalogues. Search SHALL compose with listening filters and preserve the visible playback order and locked item protections. Ordinary albums SHALL retain their listening controls.

#### Scenario: Find an unfinished episode
- **WHEN** a listener selects Unplayed and enters part of an episode title
- **THEN** only matching unfinished entries appear and clearing search retains Unplayed

#### Scenario: Browse a local show
- **WHEN** a listener opens an imported audio show in a podcast library
- **THEN** the page labels episodes, exposes playback and listening state and omits music shuffle and radio actions

#### Scenario: Discover on a phone
- **WHEN** a listener opens Following at phone width
- **THEN** artwork, provenance, preview and follow controls fit without horizontal scrolling
