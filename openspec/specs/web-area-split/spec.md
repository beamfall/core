# web-area-split Specification

## Purpose

Keep each task in one place on the web: Server for running the server, Content for the media in it, and Profile settings for a person's own choices.

## Requirements

### Requirement: The admin areas are named Server and Content

The web app SHALL name the area at `/console` "Server" and the area at `/manage` "Content", in every
supported UI language, wherever it names either area. The addresses SHALL NOT change.

#### Scenario: Header names

- **WHEN** an owner on a manager device opens any page
- **THEN** the area links read Server and Content and open `/console` and `/manage`

### Requirement: Folder tools stay in Content

Content › Folders SHALL offer each file Library's rescan, folder tree, single-folder scan, folder
creation, rename, move, trash and restore to a manager without asking for an Admin Session unless the
server refuses the request. It SHALL show the Library's folders read-only and link to Server ›
Libraries for setup.

#### Scenario: Manager without the admin password

- **WHEN** a manager who has no Admin Session creates a folder from Content › Folders
- **THEN** the folder is created and no Library setup control is on the page

### Requirement: Retired addresses open the page that does the task

Each retired `/manage` address SHALL redirect to the page that now holds its task, keeping any item
identifier in the address.

#### Scenario: Old bookmarks

- **WHEN** a person opens `/manage/libraries`, `/manage/sources`, `/manage/navigation`,
  `/manage/restrictions` or `/manage/profile`
- **THEN** they arrive at Content › Folders, Server › Sources, Server › Navigation, the
  Restrictions card in Profile settings or the profile switcher

#### Scenario: Old item page

- **WHEN** a person opens `/manage/markers`
- **THEN** the item editor opens on its Markers tab

### Requirement: Personal settings need no Server access

Profile settings SHALL let an adult Profile set its own Restrictions PIN and, where the server
permits, its own entry PIN and preferred subtitle languages, asking for the admin password in place
only where the server requires it.

#### Scenario: A second adult manager

- **WHEN** an adult manager who is not the owner opens Profile settings
- **THEN** they can set and use their own Restrictions PIN without opening Server

### Requirement: One item editor

Content SHALL provide one item editor that asks for an item once and offers Details, Artwork,
Markers, Versions & links, Field locks and Lookup as tabs. Changing tab SHALL keep the chosen item,
and the address SHALL name the item and the tab.

#### Scenario: Several edits to one item

- **WHEN** a manager picks an item, edits its details, then opens Artwork
- **THEN** the artwork for the same item is shown without picking it again

#### Scenario: Unsaved details

- **WHEN** a manager has unsaved edits in one tab and opens another tab and returns
- **THEN** the unsaved edits are still there

#### Scenario: Leaving with unsaved edits

- **WHEN** a manager has unsaved edits and picks another item or follows any link away from the item
- **THEN** the editor asks before it discards them, and "Keep editing" leaves everything as it was

### Requirement: A page with no working action is not offered

The Content menu and settings search SHALL NOT list Convert while Core has no way to start a
conversion. Its address SHALL keep showing the conversion queue.

#### Scenario: Convert

- **WHEN** the Advanced view is on
- **THEN** the Content menu has no Convert item

### Requirement: Long Server pages fold secondary sections

Server pages holding several independent sections SHALL open with their main controls visible and
their secondary sections folded, each fold naming what it holds. A settings search result or deep
link inside a folded section SHALL open it. A problem that needs attention SHALL be visible without
opening a fold.

#### Scenario: Search result in a fold

- **WHEN** an owner chooses a search result that sits in a folded section
- **THEN** the section opens and the setting is highlighted

### Requirement: Library health includes audiobook checks

Library health SHALL hold the audiobook checks when the server has an audiobook Library, and the old
address SHALL redirect to it.

#### Scenario: No audiobooks

- **WHEN** the server has no audiobook Library
- **THEN** Library health shows no audiobook section
