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
path of a file in the plan SHALL be a conflict instead. Two paths SHALL count as
one name where the volume holding them treats them as one, in case and in
Unicode form, judged for each folder's own volume. Where that cannot be
observed, names equal after case folding and normalisation SHALL count as one.

#### Scenario: The target is a skipped file

- **WHEN** one file's new name is the path of a file the plan skips
- **THEN** the plan reports a conflict and trashes nothing

#### Scenario: The kept name differs only in Unicode form

- **WHEN** a kept file is named in decomposed form, and another file's new name is the composed form
- **THEN** the plan reports a conflict and trashes nothing

### Requirement: A file does not collide with itself

A file whose new name reaches its own directory entry SHALL NOT be a collision.
A name that already matches after normalisation SHALL give no action, and one
that differs in case SHALL be a rename. A folder already on disk SHALL keep its
spelling. A second hard link to the file is another entry and SHALL collide.

#### Scenario: Case-only rename

- **WHEN** a file's new name differs from its name only in case
- **THEN** every collision policy renames it, and undo restores the old name

### Requirement: Companions are listed, then moved as listed

The preview SHALL list each companion a file takes along, once for the plan, and
the apply SHALL move exactly those. A listed companion that is gone or changed
SHALL stop the apply before any file moves. A companion whose new name is taken
SHALL be a conflict in the preview, or a kept file under the skip policy.

#### Scenario: A folder file shared by several items

- **WHEN** a plan moves every item out of a folder that holds one shared folder file
- **THEN** the preview does not list that file, and the apply leaves it in place

### Requirement: Files that describe a container stay with it

Where the plugin says the fixed-name files beside an item describe its container,
they SHALL NOT be companions of that item, however few items the folder holds.
No move, rename or trash of the item SHALL take or delete them. When a plan
leaves no item in or below their folder, it SHALL list each of them as staying,
with the reason. For Film & TV this holds for every fixed name beside an episode,
such as `tvshow.nfo`, `season.nfo` and `poster.jpg`; a film's still go with it.

#### Scenario: The only episode moves to a season folder

- **WHEN** a show folder holds one episode, `tvshow.nfo` and `poster.jpg`, and the plan names the episode into a season folder
- **THEN** only the episode and its own companions move, and undo restores every file

#### Scenario: The only episode leaves for another folder

- **WHEN** the plan moves that episode out of the folder and no other item is left in or below it
- **THEN** the plan lists `tvshow.nfo` and `poster.jpg` as staying, and the apply leaves them in place

### Requirement: A colliding file kept by the skip policy is reported

With the skip policy, a file kept because its new name is taken SHALL be shown
with a reason that names the taken path.

#### Scenario: The name is taken

- **WHEN** the policy is skip and a file's new name already exists
- **THEN** the plan lists the file as kept, with the reason

### Requirement: The preview is the rename

A rename in place SHALL be rendered by the server in the file's own folder, and
the preview and the apply SHALL come from the same plan.

#### Scenario: Renaming in place

- **WHEN** a user renames files in place with a preset's file name
- **THEN** the files applied are the files previewed, each in its own folder
