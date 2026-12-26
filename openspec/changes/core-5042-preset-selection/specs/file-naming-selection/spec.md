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

### Requirement: The preview names every file it trashes

Each row of a preview SHALL list every file and folder it moves to the trash:
the one it trashes with its companions, or the one it replaces. A companion that
several rows share SHALL be listed once, and SHALL stay in place while a
cataloged file that uses it stays.

#### Scenario: A name is taken under the trash-existing policy

- **WHEN** the policy is trash-existing and an uncataloged file has the new name
- **THEN** the row names that file as going to the trash, in the API and the dialog

#### Scenario: One part of a two-part item

- **WHEN** a user trashes one part of an item whose parts share a companion
- **THEN** the companion stays with the other part

#### Scenario: A folder cannot be read

- **WHEN** a row would move or trash a folder that holds an unreadable folder
- **THEN** that row is refused and names the unreadable folder, and the other
  rows can be applied without it

### Requirement: A file stays in its own Library root

Organize, rename, move, trash and undo SHALL resolve each path, and SHALL refuse
one that lies outside the Library root it belongs to, in a Library nested below
that root, in the trash, or behind a link that leads out. Roots SHALL be told
apart by the folder they resolve to, not by spelling. The check SHALL run for the
preview and again right before each step of the apply.

#### Scenario: A title equal to a nested Library's folder

- **WHEN** a template would place a file in a folder that is the root of another Library
- **THEN** the row is a conflict that says so, and nothing moves there

#### Scenario: A root saved through a link

- **WHEN** a Library root was saved as a link to its folder
- **THEN** its files are planned within that root, and correctly named files stay

### Requirement: A move to another Library takes a whole item

A move to another Library SHALL be refused, in the preview and the apply alike, when a file of a
moved item would stay behind. The reason SHALL NOT name that file. An undo that would split an item
in this way SHALL change nothing, and the batch SHALL stay available.

#### Scenario: One Part of two

- **WHEN** a move to another Library names one Part of an item, or leaves the other out of the plan
- **THEN** the item and both of its files stay where they are

#### Scenario: A file that cannot go back

- **WHEN** the undo of such a move cannot put back one file of the item
- **THEN** nothing is undone, and the undo can be repeated later

### Requirement: The apply refuses a file that changed

The plan SHALL identify each file it moves or trashes by more than its path,
including companions and everything in a folder it takes. When any of them was
replaced after the preview, or anything was added to or removed from such a
folder, the apply SHALL stop and leave every file where it was.

#### Scenario: The file is replaced after the preview

- **WHEN** another file takes the path of a planned file before the apply
- **THEN** the apply reports that the preview is stale, and nothing moves

#### Scenario: A file appears in a folder that will move

- **WHEN** a file is added to a planned folder after the preview
- **THEN** the apply refuses the plan

### Requirement: Undo restores what it can

An undo SHALL put back every file that still exists and SHALL report each one it
could not put back, with the reason: it is gone, another file has its place, its
old place is no longer in its Library, its Media was purged, or its text could
not be restored. A file already at the old place SHALL count as put back only
when it is known to be the one that moved. Companions SHALL stay with a file that
stays.

#### Scenario: One file is missing

- **WHEN** one file of a batch was deleted after the apply
- **THEN** the undo restores the others and names the missing one

#### Scenario: Another file has the old name

- **WHEN** a moved file was deleted and an unrelated file has its old name
- **THEN** the undo names it, and its catalog entry does not point at that file

### Requirement: A trash record moves nothing from elsewhere

The record of a trashed file lies in the Library, where others can edit it. An
undo or restore SHALL refuse a record that names a file outside its own trash
folder, reaches one through a link, or sends a companion to another folder than
the file it came with. An undo SHALL also refuse a record that names another
path than its journal.

#### Scenario: A companion name leads out of the trash

- **WHEN** a trash record names a companion `../../../notes.txt` and the trash is
  undone
- **THEN** the undo is refused and no file moves

### Requirement: Undo waits for a missing drive

An undo SHALL fail, change nothing and stay available while a mount the batch
recorded is gone or is known to be another drive, or while a Library root or
such a mount is missing, unreadable or empty. Files a system leaves in an empty
mount point do not count. A place the batch itself emptied is not away.
Otherwise the undo SHALL restore what it can and name each missing file.

#### Scenario: The drive is away but its mount point remains

- **WHEN** an empty folder stands where the Library root was
- **THEN** the undo fails and writes nothing, and works once the drive is back

#### Scenario: The drive is away and its mount point holds a file

- **WHEN** a mount the batch recorded is gone, and its folder holds another file
- **THEN** the undo fails, writes nothing and stays available

#### Scenario: The only file on a drive was deleted

- **WHEN** a batch changed one file in each of two roots, one of the files was
  deleted since, and its root holds other files
- **THEN** the undo restores the other file and names the deleted one

### Requirement: Tag plans keep the characters of a file

Tag plans SHALL read tag text that is not UTF-8 as a scan reads it. A write
SHALL leave a field as it is in the file when its catalog text holds a character
that was lost, and the preview SHALL name the field. A tag read SHALL NOT import
such text.

#### Scenario: The catalog title is damaged

- **WHEN** a tag write is planned for a Media whose title holds U+FFFD
- **THEN** the preview says that the file keeps its title, and the apply writes
  only the other fields

### Requirement: Tag writes leave media files alone in this release

Writing tags into media files is off in this release, with no setting to turn it
on. No plan, edit, tag assignment or undo SHALL write tags into a media file.
Core SHALL still write them to separate files beside the media: a sidecar such
as an `.nfo`, and the `.xmp` file of a RAW photo. The two requirements below on
embedded tags hold for when these writes are on.

#### Scenario: A film with an .nfo is edited

- **WHEN** a library writes tags after edits and the title of a film with an
  `.nfo` beside it changes
- **THEN** the `.nfo` gets the title and the film keeps its bytes

#### Scenario: A film has no separate file

- **WHEN** a tag write is planned for a film with no sidecar
- **THEN** the plan is refused and the film keeps its bytes

#### Scenario: An edit has nothing to write to

- **WHEN** a library writes tags after edits and the title of a film with no
  sidecar changes
- **THEN** the edit succeeds without a warning and the film keeps its bytes

#### Scenario: An earlier build wrote into the file

- **WHEN** a bulk edit whose tags an earlier build wrote into a film is undone
- **THEN** the catalog goes back, and the undo reports that the film keeps the
  tags it has

#### Scenario: A client asks what the server can write

- **WHEN** a client reads the capabilities of a library or audits its files
- **THEN** embedded tag writes are not offered, and no media file is reported as
  drifted

### Requirement: Undo restores embedded tag text

An undo SHALL restore the original text of embedded tags, byte for
byte where the format allows it, and SHALL report a field whose earlier text it
does not know instead of writing damage. A Matroska file is rebuilt by a write
and by its undo, so there the undo restores the text of the tags only.

#### Scenario: A title in Windows-1252 is written over and restored

- **WHEN** a tag write replaces a title stored as Windows-1252 and is undone
- **THEN** the file holds the bytes of the old title again

### Requirement: A tag write changes nothing else in a file

Before a tag write or its undo replaces a file, Core SHALL compare the new file
with the original and SHALL refuse the write, leaving the original in place,
when anything differs that the write was not asked to change. Core SHALL refuse
a file whose structure it cannot read in one way only.

#### Scenario: A Matroska file has a cover attachment

- **WHEN** a tag write is applied to a Matroska file with a cover attachment
- **THEN** the write is refused and the file keeps its bytes

### Requirement: A bulk edit and its written tags are undone together

When a bulk edit also writes tags, one undo SHALL cover both. When the written
files cannot be reached, that undo SHALL fail, change neither the catalog nor
the files, and stay available.

#### Scenario: The drive is away when a bulk edit is undone

- **WHEN** a bulk edit wrote tags to files on a drive that is not connected now
- **THEN** its undo fails, the catalog keeps the edit, and the undo works once
  the drive is back

### Requirement: A plan waits for a missing drive

A plan SHALL refuse a file or destination on a mount point that a scan of the
Library recorded and where nothing is mounted now.

#### Scenario: The destination is an empty mount point

- **WHEN** files are moved into the folder of a drive that is not mounted
- **THEN** the plan is refused and names the mount point
