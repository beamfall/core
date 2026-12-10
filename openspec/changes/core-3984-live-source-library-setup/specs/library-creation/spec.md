## MODIFIED Requirements

### Requirement: Console creates a library with a type and a folder in one action

Console's add-library form SHALL require a media type, and at least one folder unless the type's
plugin declares `live-source`; it SHALL NOT offer a "no media type" choice. A blank name SHALL
default to the type's label. Submitting SHALL send one `createLibrary` call carrying the plugin,
any family scope and the folders. A missing type or folder SHALL be reported at its field, with
focus on the first problem, and nothing SHALL be sent.

#### Scenario: Library and folder are created together

- **WHEN** an admin picks "Music", enters the folder "/media/music" and creates the library
- **THEN** one `createLibrary` call carries `pluginID` music and `roots` ["/media/music"], and the
  new library is listed with that folder

#### Scenario: Folder missing

- **WHEN** an admin picks a type but leaves the folder empty and creates the library
- **THEN** no request is sent, the folder field says a folder is needed and has focus

## ADDED Requirements

### Requirement: A live-source library is created with its source instead of a folder

For a type whose plugin declares `live-source`, the add-library form SHALL ask for a playlist
address (required), a guide address, headers and a group filter (optional) instead of a folder.
Addresses SHALL be checked as `http` or `https` before anything is sent. Submitting SHALL send
`createLibrary` without roots, then `setLiveSourceConfig` for the new library. Header values
SHALL be entered in masked fields.

#### Scenario: Live TV library from a playlist

- **WHEN** an admin picks Live TV, enters a playlist and a guide address and creates the library
- **THEN** `createLibrary` carries no roots, `setLiveSourceConfig` carries both addresses, and the
  new library lists its channels once the playlist is read

#### Scenario: Address that is not http

- **WHEN** an admin enters `file:///etc/lineup.m3u` as the playlist
- **THEN** no request is sent and the playlist field says an http or https address is needed

### Requirement: A live-source library takes no folders

The server SHALL refuse `createLibrary` with roots and `setLibraryRoots` with a non-empty list for
a Library whose plugin declares `live-source`, and SHALL create such a Library without roots.

#### Scenario: Roots refused

- **WHEN** a manager calls `createLibrary` for a live-source plugin with one root
- **THEN** the call fails with "a live source library has no folders" and nothing is created
