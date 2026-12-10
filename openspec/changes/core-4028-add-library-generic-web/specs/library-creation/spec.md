## ADDED Requirements

### Requirement: The Console lists library types from the server

The Console's Add a library flow SHALL list the library types the server returns, grouped by
group, showing each type's icon, name and description from its plugin, and SHALL hold no per-type
names, descriptions, icons or setup kinds of its own.

#### Scenario: A newly installed plugin's type appears

- **WHEN** a plugin declaring a feed library type is installed and the owner opens Add a library
- **THEN** the type is listed with the plugin's name and description, without a web release

#### Scenario: The list cannot be read

- **WHEN** the library types read fails
- **THEN** the Console shows an error with a retry action and offers no setup form

### Requirement: The Console renders setup from the type's declaration

The Console SHALL render the chosen type's setup from its declaration: a folder picker within the
declared folder bounds and one input per declared field, labelled with the field's label and
help. Secret fields SHALL be write-only and never prefilled.

#### Scenario: Live TV without folders

- **WHEN** the owner chooses a provider type that declares no folders
- **THEN** no folder picker is shown and the declared playlist field is a required secret input

### Requirement: Setup refusals show on their field

When the server refuses setup, the Console SHALL show each refusal on its field, or on the list
item at its index, with the error linked to the input for assistive technology.

#### Scenario: One feed cannot be followed

- **WHEN** the Library is created but one feed address is refused
- **THEN** the Console shows the saved Library read-only, marks the refused address, and offers to
  retry it against that same Library
