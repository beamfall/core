## ADDED Requirements

### Requirement: The web Folders view shows a folder tree beside the open folder

The web Folders view SHALL show the Library's folders as a tree beside the open folder's content,
stacked above it on narrow screens. The tree SHALL start at the Library's roots, or at its single
root expanded, load a folder's subfolders when it is expanded, expand every ancestor of the open
folder and mark the open folder as selected. Choosing a folder SHALL open it and keep its path in
the URL.

#### Scenario: Choosing a folder in the tree

- **WHEN** a viewer in the Folders view chooses a nested folder in the tree
- **THEN** the URL keeps that folder, the content beside the tree shows its subfolders and Media,
  and the tree marks it as selected

#### Scenario: Opening a shared folder link

- **WHEN** a viewer opens a Library URL that names a nested folder
- **THEN** the tree expands every ancestor of that folder and marks it as selected

#### Scenario: Narrow screen

- **WHEN** a viewer opens the Folders view 375px wide
- **THEN** the tree sits above the open folder's content and nothing scrolls sideways

### Requirement: The folder tree is usable by keyboard

The folder tree SHALL follow the ARIA tree pattern: Up and Down move between folders, Home and End
move to the first and last, Right expands
a folder, Left collapses it or moves to its parent, and Enter or Space opens the focused folder.

#### Scenario: Expanding and collapsing by keyboard

- **WHEN** a viewer focuses a folder in the tree and presses Right, then Left
- **THEN** Right shows the folder's subfolders without opening it, and Left hides them again
