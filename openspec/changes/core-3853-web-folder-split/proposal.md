# Show the folder tree beside the open folder

Ticket: CORE-3853 (`queue:core:main`)

## Why

The web Folders view (CORE-2359) opens one folder at a time. In a deep Archive such as a Library of
training videos, a viewer loses their place: every step replaces the list, and moving to a sibling
folder means walking back up. The tvOS client already shows folders and their videos side by side.
The owner asked for the same layout on the web: a folder tree on the left and the selected folder's
Media on the right.

## What changes

- The Folders view shows a folder tree pane beside the open folder at widths of 768px and above.
  Below that width, the tree stacks above the folder's content.
- The tree starts at the Library's roots. A Library with one root shows that root, expanded. Each
  folder's children load when it is expanded, through the existing `libraryFolder` read. The
  ancestors of the open folder are expanded, and the open folder is marked as selected.
- Choosing a folder in the tree opens it on the right and keeps it in the URL
  (`?view=folders&folder=<path>`), so Back and shared links still work.
- The tree follows the ARIA tree pattern:
  - Up and Down move between folders; Home and End jump to the first and last.
  - Right expands a folder; Left collapses it or moves to its parent.
  - Enter and Space open the focused folder.
- The right pane keeps the existing breadcrumbs, subfolder list, Media grid or list, sizes, Load
  more and empty and error states.
- A window-splitter handle resizes the pane by pointer or keyboard, up to half the view. The browser
  remembers the width.
- A one-level mode for the pane lists one folder's subfolders with a step up to its parent. A folder
  without subfolders stays marked in its parent's list. The browser remembers the mode.
- New web strings in every shipped locale.

## Non-goals

- No Graph schema or store change: `libraryFolder` already returns each folder's subfolders.
