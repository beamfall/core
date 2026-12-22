# library-folder-view Specification

## Purpose
Let a viewer browse one Library by the folders its Media files sit in, one level at a time, read
from the catalog with the Library browse's visibility so it never reveals what the viewer cannot reach.

## Requirements

### Requirement: A Library can be read one folder at a time

The Graph read `libraryFolder` SHALL return one folder of one Library: its subfolders, each with
the number of visible Media at or below it, one page of the visible Media directly in it, their
`total` across pages, and the `crumbs` from the Library root down to it. Folders SHALL be derived
from the catalog paths of Media the session can see, with the visibility of `libraryItems`.

#### Scenario: Roots of a Library with several roots

- **WHEN** a session reads `libraryFolder` with no `path` for a Library whose two roots both hold
  visible Media
- **THEN** `path` is empty, `rootCount` is 2, `folders` lists both roots in configured order and
  `items` is empty

#### Scenario: A Library with one root opens it

- **WHEN** a session reads `libraryFolder` with no `path` for a Library with one root holding
  visible Media
- **THEN** `path` is that root and the response lists its subfolders and Media

#### Scenario: Nested folders open one level at a time

- **WHEN** a session reads a folder holding a subfolder that itself holds a subfolder
- **THEN** `folders` lists only the direct subfolder, with a `mediaCount` that includes the Media
  below it, and `items` holds only the Media directly in the folder

#### Scenario: Hidden Media do not make or count folders

- **WHEN** the only Media under a subfolder is in the trash
- **THEN** that subfolder is not listed and no parent folder counts it

#### Scenario: Paging

- **WHEN** a session reads a folder of N Media with `limit: 1, offset: 1`
- **THEN** `items` holds the second Media in file-name order and `total` is N

### Requirement: Ordinals order a folder

The Media directly in a folder SHALL be ordered by their stored `sequence`, then `index`; Media
carrying neither SHALL follow in file-name order.

#### Scenario: Ordinals order a folder

- **WHEN** a folder holds Media whose file names sort as index 10, 2 and 1, plus one Media with no
  ordinals
- **THEN** `items` lists index 1, 2 and 10, then the Media with no ordinals

### Requirement: The folder read stays inside the Library

`libraryFolder` SHALL refuse, as a client validation error, a `path` that is relative, outside
every configured root of the Library, or escapes a root with `..`. A Library outside the session's
scope SHALL be refused as an unknown library.

#### Scenario: Path outside the roots

- **WHEN** a session reads `libraryFolder` with a `path` outside the Library's roots
- **THEN** the read fails with a client error and returns no folders or Media

#### Scenario: Restricted Library not revealed

- **WHEN** a session that has not revealed a restricted Library reads its `libraryFolder`
- **THEN** the read fails as an unknown library

### Requirement: The web Library page has a Folders view

The web Library page SHALL offer a Folders view beside Grid and List. It SHALL list the Library's
roots, then the open folder's subfolders and Media cards, with a breadcrumb trail whose last step
is marked as the current page. Each folder and breadcrumb SHALL be a link that keeps the open folder
in the URL, and the view SHALL be usable by keyboard and at 375px wide.

#### Scenario: Walking down and back up

- **WHEN** a viewer opens the Folders view, follows a root and then a nested folder
- **THEN** each step shows that folder's subfolders and Media, the breadcrumbs name every step,
  and following an earlier breadcrumb opens that folder again

#### Scenario: Leaving the Folders view

- **WHEN** a viewer in the Folders view chooses Grid
- **THEN** the Library page shows the grid browse and the folder leaves the URL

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

### Requirement: Per-Library video click choice

The web Library page SHALL let the viewer choose, for each Library, whether clicking a video opens its details or plays it, and SHALL remember the choice in this browser. Until the viewer chooses, each display mode SHALL keep its default. The choice SHALL apply to videos only. The photo gallery grid SHALL keep opening its own viewer and SHALL NOT offer the choice.

#### Scenario: Clicking plays

- **WHEN** the viewer sets a Library to play videos on click and clicks a video there
- **THEN** the player opens with that video, in every display mode

#### Scenario: Another Library keeps its own choice

- **WHEN** the viewer sets one Library to play videos on click
- **THEN** clicking a video in another Library works as it did before

### Requirement: Watch layout in the Folders view

The Folders view SHALL offer a watch layout that shows the folders, the open folder's Media and a player together, and SHALL remember it for each Library in this browser. A plain click on a video SHALL play it in that player without leaving the page. Where the page is too narrow for all three side by side, the player SHALL sit above the list.

#### Scenario: Play beside the folders

- **WHEN** the viewer clicks a video in the watch layout
- **THEN** it plays in the player on that page, and its row is marked as the current one

#### Scenario: Start at once

- **WHEN** a video starts in the watch layout
- **THEN** it starts without pre-play items

#### Scenario: Watch Party elsewhere

- **WHEN** a Watch Party is active while a video plays in the watch layout
- **THEN** that player neither follows, drives nor joins the party

#### Scenario: Browse while watching

- **WHEN** a video is playing in the watch layout and the viewer opens another folder
- **THEN** the video keeps playing while the list shows the new folder

#### Scenario: Move through the folder

- **WHEN** the viewer uses next or previous in that player
- **THEN** the neighbouring video, among those the list had loaded when the video was started, plays in the same player

#### Scenario: Open in a new tab

- **WHEN** the viewer clicks a video in the watch layout with a modifier key
- **THEN** the browser opens the video's own player address, as for any link

#### Scenario: Leave the layout

- **WHEN** the viewer picks another layout or leaves the page
- **THEN** the video stops

#### Scenario: Keyboard use

- **WHEN** focus is outside that player
- **THEN** the player's keyboard shortcuts do nothing and its controls stay as they are

#### Scenario: Reaching the player's keys without a mouse
- **WHEN** a viewer tabs to the player and presses one of its shortcuts
- **THEN** the shortcut works on that player
