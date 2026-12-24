# file-naming-selection Specification

## ADDED Requirements

### Requirement: A preset selects the pattern for each file

When organizing with a preset's template, Core SHALL name each file with the
first of that preset's alternatives, then the preset itself, whose conditions
match the item and that leaves no required field empty. Core SHALL take the
conditions from plugin data. A template that matches no preset SHALL be
rendered as written.

#### Scenario: A mixed Library

- **WHEN** a mixed Library holding films and episodes is organized with the
  default preset
- **THEN** each film gets a film name and each episode an episode name, and
  after a rescan a second plan proposes no changes

#### Scenario: Presets that share a template

- **WHEN** two presets have the template a client sends
- **THEN** the Library's chosen preset is used, then the default

### Requirement: A file with no name is kept and reported

When neither a preset nor its alternatives can name a file, Core SHALL leave it
where it is and report it as skipped with a reason, in the plan and in the
result of applying it.

#### Scenario: An episode with no season

- **WHEN** an episode has no season relation
- **THEN** it is not named as a film, and the plan lists it as skipped

### Requirement: The preview is the rename

A rename in place SHALL be rendered by the server in the file's own folder, and
the preview and the apply SHALL come from the same plan.

#### Scenario: Renaming in place

- **WHEN** a user renames files in place with a preset's file name
- **THEN** the files applied are the files previewed, each in its own folder
