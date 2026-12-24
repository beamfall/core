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

### Requirement: A preset's name reads back as the same item

Before planning a preset's name, Core SHALL read it with the Library's parser,
in the folder it would have. When its class, its numbers or its part differ
from both the catalog and what the current name says, or it drops the year the
current path carries, Core SHALL skip the file with that reason. A template that matches no preset is not checked.

#### Scenario: An absolute number outside a show folder

- **WHEN** `Downloads/[Group] Show - 05.mkv` is renamed in place
- **THEN** the plan skips it, because `Downloads/Show - 005.mkv` reads as a film

### Requirement: Parts are numbered from 1

A part's number in a name SHALL count from 1, and a version with a single part
SHALL have none.

#### Scenario: A film on two discs

- **WHEN** a film's two files are organized, rescanned and planned again
- **THEN** they are named `cd1` and `cd2`, and the second plan is empty

### Requirement: A plan never trashes a file it keeps or moves

A file that keeps its path SHALL hold it whatever order the files are read in.
With the policy that trashes an existing target, a target that is the current
path of a file in the plan SHALL be a conflict instead.

#### Scenario: The target is a skipped file

- **WHEN** one file's new name is the path of a file the plan skips
- **THEN** the plan reports a conflict and trashes nothing

### Requirement: The preview is the rename

A rename in place SHALL be rendered by the server in the file's own folder, and
the preview and the apply SHALL come from the same plan.

#### Scenario: Renaming in place

- **WHEN** a user renames files in place with a preset's file name
- **THEN** the files applied are the files previewed, each in its own folder
