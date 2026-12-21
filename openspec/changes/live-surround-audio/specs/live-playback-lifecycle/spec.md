## ADDED Requirements

### Requirement: Live surround audio

A live playback decision SHALL choose a surround rendition, which encodes audio as six-channel
E-AC-3, when the client's capability profile declares E-AC-3 with no channel ceiling or a ceiling
of at least six, its downstream audio is not stereo, and no matched quirk denies E-AC-3 or caps
audio channels below six. Otherwise it SHALL choose a stereo rendition. The video handling SHALL
be the same as the stereo rendition the client would get.

#### Scenario: Home-theatre client

- **WHEN** an Android TV profile declaring six-channel E-AC-3 asks for a live Media
- **THEN** the stream is a surround rendition and its audio is six-channel E-AC-3

#### Scenario: Stereo-only client

- **WHEN** a web profile that declares no E-AC-3 asks for the same live Media
- **THEN** the stream is a stereo rendition with two-channel AAC

#### Scenario: Quirk caps audio channels

- **WHEN** a matched quirk caps the client's audio at two channels
- **THEN** the stream is a stereo rendition
