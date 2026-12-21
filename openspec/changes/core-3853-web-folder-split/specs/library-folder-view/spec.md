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
- **THEN** the tree expands every ancestor of that folder, marks it as selected and scrolls it into
  view

#### Scenario: Narrow screen

- **WHEN** a viewer opens the Folders view 375px wide
- **THEN** the tree sits above the open folder's content and nothing scrolls sideways

#### Scenario: Wide sidebar in a small window

- **WHEN** the sidebar leaves the Folders view too narrow for the pane and one thumbnail card
- **THEN** the tree sits above the open folder's content and nothing scrolls sideways

### Requirement: The folder tree is usable by keyboard

The folder tree SHALL follow the ARIA tree pattern: Up and Down move between folders, Home and End
move to the first and last, Right expands
a folder, Left collapses it or moves to its parent, and Enter or Space opens the focused folder.

#### Scenario: Expanding and collapsing by keyboard

- **WHEN** a viewer focuses a folder in the tree and presses Right, then Left
- **THEN** Right shows the folder's subfolders without opening it, and Left hides them again

### Requirement: The folder pane can be resized

On wide screens the folder pane SHALL have a window-splitter handle that resizes it by pointer
drag and by keyboard (Left and Right step, Home and End jump to the limits, Enter restores the
default), up to half the view. The browser SHALL remember the chosen width.

#### Scenario: Resizing the pane

- **WHEN** a viewer drags the handle between the folder pane and the open folder
- **THEN** the pane takes the new width and keeps it on the next visit

#### Scenario: A saved width wider than half the view

- **WHEN** the saved width exceeds half the view and the viewer moves the handle
- **THEN** the pane resizes from the width it is drawn at

### Requirement: The folder pane can show one level at a time

The folder pane SHALL offer a one-level mode that lists the subfolders of one folder, headed by that
folder with a step up to its parent. It SHALL list the open folder's subfolders or, when the open
folder has none, its parent's, with the open folder marked. Choosing one SHALL open it, so the Media
beside the pane and the breadcrumb follow. The browser SHALL remember the mode.

#### Scenario: Stepping one level at a time

- **WHEN** a viewer in one-level mode chooses a subfolder that holds folders
- **THEN** the URL keeps that folder, the pane lists its subfolders with a step up to the parent,
  and the Media beside the pane are that folder's

#### Scenario: Opening a folder without subfolders

- **WHEN** a viewer in one-level mode opens a folder that holds no folders
- **THEN** the pane keeps listing that folder and its siblings, with the open folder marked
