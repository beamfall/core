## ADDED Requirements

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
