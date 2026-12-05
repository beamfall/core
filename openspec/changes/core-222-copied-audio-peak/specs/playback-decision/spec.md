## ADDED Requirements

### Requirement: Copied audio uses a codec-specific conservative peak

When an HLS audio-only rendition copies its source audio, the server SHALL derive its advertised
peak from the normalized source codec. It SHALL distinguish AAC, AC-3, E-AC-3, TrueHD, DTS core and
DTS-HD Master Audio. A copied AAC, AC-3 or E-AC-3 stream SHALL NOT inherit the DTS-HD Master Audio
bound.

#### Scenario: Ordinary copied Dolby audio is not classified as DTS-HD

- **WHEN** an audio-only HLS rendition copies AC-3 or E-AC-3
- **THEN** its advertised peak uses that codec's conservative maximum plus mux allowance

### Requirement: Unknown copied-audio peaks fail closed

Copied-audio peak arithmetic SHALL saturate rather than wrap. An unknown copied codec, a DTS stream
without an exact proven core or Master Audio profile, a negative source fact, or a channel count
above that codec's defined maximum SHALL be treated as unbounded for cap selection and SHALL NOT be
assigned another codec's guessed peak. A zero channel count is missing evidence and uses the
codec-wide maximum where that maximum is independently bounded.

#### Scenario: Unknown copied codec meets a remote cap

- **WHEN** copied audio has an unknown codec and the request is subject to a finite remote cap
- **THEN** the rendition is refused or re-encoded rather than admitted using a guessed bandwidth

### Requirement: Playback and byte-route bandwidth stay identical

The copied-audio peak selected for playback information SHALL be carried through the signed grant
and used unchanged by the HTTP HLS master.

#### Scenario: Copied E-AC-3 reaches the master

- **WHEN** playback information selects a copied E-AC-3 audio-only rendition
- **THEN** its rendition bandwidth exactly equals the master playlist `BANDWIDTH`
