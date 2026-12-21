# live-playback-lifecycle Specification

## Purpose
Bind live HLS playback to the exact playback instance it was granted for, so that revoking that instance cuts off its artifact access and releases the encoder capacity it held.

## Requirements

### Requirement: Live playback cutoff

The server SHALL bind live HLS access to the exact playback instance before scoped verification, and SHALL fence subsequent artifact access and playback process permits when it revokes that instance.

#### Scenario: Termination during preparation

- **WHEN** a live playback instance is revoked before its process permit is granted
- **THEN** the instance cannot start a playback process and its bound requests receive an eviction result

#### Scenario: Termination after encoder handoff

- **WHEN** termination revokes an instance with a handed-off encoder
- **THEN** termination joins its reap and the instance releases or transfers its capacity at reap

### Requirement: Source-qualified playback results

The server SHALL qualify live setup and in-memory source observations by verified source identity and apply tempo to source duration when committing the output shape.

#### Scenario: Source replacement during preparation

- **WHEN** the source generation changes before a prepared playback shape can commit
- **THEN** the server declines the stale result without serving artifacts from it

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
