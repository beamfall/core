## ADDED Requirements

### Requirement: The server lists every plugin's library types

The server SHALL answer `libraryTypes` with each library type declared by every visible plugin,
carrying its plugin, ID, display name, description, icon, group, family scope and setup spec. A
plugin that declares none SHALL contribute one synthesised folder type named after the plugin.
Types of suppressed plugins SHALL be omitted.

#### Scenario: A plugin without declarations still appears

- **WHEN** a plugin built before library types were declared is installed
- **THEN** `libraryTypes` lists one folder type for it with ID `library` and at least one folder

### Requirement: Store hosts omit store-sensitive library types

On App Store and Play hosts the server SHALL omit from `libraryTypes` every type whose plugin
declares a store sensitivity, so every client follows the same rule.

#### Scenario: Live TV on a store host

- **WHEN** a store-distributed client reads `libraryTypes` and the Live TV plugin declares a store
  sensitivity
- **THEN** no Live TV type is listed

### Requirement: Library setup is validated before anything is created

When `createLibrary` names a library type, the server SHALL validate the folders and setup values
against that type's declaration before creating anything, and SHALL refuse with reasons keyed by
field and index that never quote a submitted value.

#### Scenario: Missing required value

- **WHEN** a provider type requires a playlist address and none is sent
- **THEN** the create is refused naming the field, and no Library exists afterwards

### Requirement: Secret setup values are write-only

Values of secret setup fields SHALL be written only to the server's per-Library secret store. They
SHALL NOT be stored in the catalogue, logged, included in an error or returned by any read.

#### Scenario: Live TV playlist is not echoed

- **WHEN** a Live TV library is created with a playlist address
- **THEN** the response and later reads report only that the source is configured

### Requirement: Feed setup follows each feed

After creating a feed library the server SHALL follow every address in its feed list. An address
that cannot be followed SHALL NOT undo the create; it SHALL be reported by its index.

#### Scenario: One bad feed

- **WHEN** a podcast library is created with two feeds and one cannot be read
- **THEN** the library exists, one feed is followed and the response reports the other by index

### Requirement: A feed library needs no folder

A feed library created with no folder SHALL be given a server-managed folder under the data
directory, saved as its folder so it appears in the library's details and can be changed later.

#### Scenario: Podcasts with feeds only

- **WHEN** a podcast library is created with feeds and no folder
- **THEN** it has one folder under the server's data directory and its feeds are followed into it
