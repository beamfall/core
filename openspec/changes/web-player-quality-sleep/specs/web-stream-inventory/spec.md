## MODIFIED Requirements

### Requirement: The quality pick is remembered per browser

The web player SHALL remember the viewer's last quality pick in this browser for the playing
Profile, as a rendition id and its bandwidth, and SHALL send that bandwidth as
`capabilityProfile.maxStreamingBitrate` on every playback-info request under that Profile until the
viewer chooses Auto. A blocked or unreadable store, or a stored value that is not a
positive bandwidth, SHALL mean Auto.

#### Scenario: Pick survives a new playback

- **WHEN** the viewer picks the 720p rendition and later opens another item in the same browser
  under the same Profile
- **THEN** that item's playback-info request carries the 720p rendition's bandwidth as
  `maxStreamingBitrate`

#### Scenario: Storage unavailable

- **WHEN** local storage throws or holds a malformed value
- **THEN** playback-info requests carry no `maxStreamingBitrate`

## ADDED Requirements

### Requirement: Each Profile keeps its own quality pick

Profiles sharing a browser SHALL each keep their own quality pick. A pick stored before picks were
kept per Profile SHALL apply to every Profile until one picks again, which keeps the new pick for
that Profile and forgets the old one.

#### Scenario: Another Profile's pick does not apply

- **WHEN** one Profile picks 480p and another Profile in the same browser has made no pick
- **THEN** the other Profile's playback-info requests carry no `maxStreamingBitrate`

#### Scenario: An earlier pick carries over once

- **WHEN** a pick stored before this change exists and a Profile chooses Auto
- **THEN** that Profile and every other Profile without its own pick ask with no `maxStreamingBitrate`
