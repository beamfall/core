# web-photo-culling Specification

## Purpose

Let a viewer cull a Photos Library in the web gallery from the keyboard: pick, reject and star-rate photos, narrow the grid to what is left to review, and compare near-duplicates side by side, without a round trip per decision where the platform allows it.

## Requirements

### Requirement: Culling mode on the authorized image gallery

The web viewer SHALL offer a culling mode only on a Library browse whose items are images, only to
a session with an acting Profile, and only over items the session can already read. Culling mode
SHALL be off by default and SHALL NOT add any GraphQL field, mutation or request type beyond
`libraryItems`, `itemState`, `setRating` and the existing direct image streams.

#### Scenario: Changing the gallery query

- **WHEN** the viewer changes the gallery's search, sort or filter while culling
- **THEN** the previous photos stay on screen, marked busy, until the new set loads and replaces
  them, and selected photos still in the new set stay selected

#### Scenario: Only readable items

- **WHEN** a viewer turns on culling mode in a Photos Library
- **THEN** the culling set holds only items `libraryItems` returned to that session, and no other
  server request type is sent

#### Scenario: No acting Profile

- **WHEN** the session has no acting Profile
- **THEN** the culling mode control is not offered

#### Scenario: Loading the culling set

- **WHEN** culling mode starts and its photos take longer than a short delay to load
- **THEN** a loading status appears after the delay, a failed first load shows an error state with
  Retry and Exit, and a reload that fails after the photos have loaded keeps those photos and the
  culling state on screen with an inline error and Retry

### Requirement: Pick, reject and unflag with P, X and U

In culling mode, `P` SHALL mark the focused photo picked, `X` SHALL mark it rejected, and `U` SHALL
clear its flag. A photo SHALL hold at most one flag. Flags SHALL persist in this browser keyed by
the acting Profile and the Library. They SHALL NOT be sent to the server, and SHALL NOT be written
as favourites.

#### Scenario: Flag replaces flag

- **WHEN** the viewer presses `P` and then `X` on the same photo
- **THEN** the photo reads rejected and not picked, and no `setFavorite` request was sent

#### Scenario: Persisted per Profile and Library

- **WHEN** Profile A picks a photo, reloads, and then Profile B opens the same Library in the same
  browser
- **THEN** Profile A still sees the pick after the reload, and Profile B sees no flag on that photo

#### Scenario: Storage unavailable

- **WHEN** browser storage is blocked, full, or holds an unreadable culling record
- **THEN** flags still work for the page's lifetime, the view states they will not be kept, and an
  unreadable record is discarded rather than applied

#### Scenario: Flags held in memory last until the identity changes

- **WHEN** flags are held in memory and the viewer cache is cleared without a change of identity,
  such as after an admin edit or a reload of the same session
- **THEN** the flags remain, and they are dropped when the signed-in Profile or Reveal state
  changes, the session ends, or this device is removed

### Requirement: Star ratings 0 to 5 through the existing rating mutation

In culling mode, keys `1`-`5` SHALL rate the focused photo that many stars by calling `setRating`
with the stars times two, and `0` SHALL clear its rating with `setRating` 0. The display SHALL
update immediately and SHALL revert if the call fails. While a rating write for a photo is in
flight, further rating keys for that photo SHALL be dropped.

#### Scenario: Rate and clear

- **WHEN** the viewer presses `4` and then `0` on a photo
- **THEN** `setRating` is sent with 8 and then 0, and the photo reads four stars and then unrated

#### Scenario: Refused write reverts

- **WHEN** `setRating` fails for a photo in a read-only Library
- **THEN** the photo shows its previous rating and an error, the failure is announced politely and
  stays in the photo's accessible name or compare pane status, and the write is not retried; a
  photo whose rating was not yet known has its rating read again

#### Scenario: No overlapping writes

- **WHEN** the viewer presses `3` and then `5` before the first write returns
- **THEN** only one `setRating` request is sent for that photo

### Requirement: Culling filters

Culling mode SHALL filter the culling set by All, Picks, Rejects, Rated and Unrated. While item
ratings are still being read, Rated and Unrated SHALL be marked partial, and an item whose rating
is unknown SHALL be counted as neither rated nor unrated.

#### Scenario: Unrated

- **WHEN** the viewer selects Unrated after every rating has been read
- **THEN** only photos whose rating is 0 remain, and the count reflects them

#### Scenario: Partial ratings

- **WHEN** the viewer selects Rated before every rating has been read
- **THEN** the filter shows its progress, and unread photos are neither listed nor counted as
  unrated

#### Scenario: A rating cannot be read

- **WHEN** Rated or Unrated is selected and some `itemState` reads fail while the rest answer
- **THEN** the filter stops reporting progress, lists only the photos whose rating is known, says
  some ratings could not be checked, and offers a retry that reads only the failed photos again;
  scrolling or zooming does not re-send a failed read

#### Scenario: A shown rating cannot be re-read

- **WHEN** another session's change makes the view re-read ratings it already shows and a re-read
  fails
- **THEN** the view keeps showing the earlier rating, says some ratings could not be checked, and
  offers the same retry, whichever filter is selected

#### Scenario: Filter hides the focused photo

- **WHEN** a flag or rating change makes the filter hide the focused photo
- **THEN** focus moves to the next shown photo in the culling set's order, or to the previous shown
  photo when the hidden one was the last

#### Scenario: Own rating write echoes back

- **WHEN** the viewer rates a photo under Unrated and the server's `engagement-changed` for that
  write reaches the same tab
- **THEN** the other photos' ratings are neither dropped nor read again, the list is not marked
  partial, and the culling set is not reloaded

#### Scenario: Another session changes a rating

- **WHEN** `engagement-changed` arrives that no rating write of this session explains
- **THEN** the known ratings keep showing and filtering while they are read again, the list never
  empties for the re-read, the changed rating then applies, and the culling set reloads if the
  gallery's membership follows engagement

### Requirement: Contextual shortcut sheet

Pressing `?` in culling mode SHALL open a dialog listing only the shortcuts active in the current
context (grid or compare). Escape SHALL close it and return focus to the element that had it.
Culling keys SHALL be ignored while focus is in an editable control, during text composition, or
while Ctrl or Meta is held. Flag and rating keys SHALL ignore auto-repeat.

#### Scenario: Context-specific list

- **WHEN** the viewer presses `?` in compare
- **THEN** the sheet lists Lock and the A/B loupe and omits grid selection keys

#### Scenario: Typing is not culling

- **WHEN** the viewer types "px3" in the Library search box while culling mode is on
- **THEN** no flag or rating changes

### Requirement: Compare 2 to 4 photos with locked transforms

The viewer SHALL open a compare view of 2 to 4 selected photos and SHALL refuse fewer or more.
With Lock on, which SHALL be the default, a zoom or pan in any pane SHALL apply the same relative
scale and normalised centre to every pane. With Lock off, each pane SHALL move independently.
Turning Lock on SHALL adopt the focused pane's transform for all panes.

#### Scenario: Focus moves into compare

- **WHEN** the viewer opens compare from the grid
- **THEN** focus moves to the first pane, and closing compare returns it to the grid's focused photo

#### Scenario: Locked zoom on different resolutions

- **WHEN** Lock is on and the viewer zooms to 3x on the centre of a 6000-pixel photo beside a
  4000-pixel photo
- **THEN** both panes show 3x of their fit size centred on the same normalised point

#### Scenario: Unlocked panes

- **WHEN** Lock is off and the viewer pans one pane
- **THEN** the other panes do not move

#### Scenario: Too many selected

- **WHEN** five photos are selected and the viewer asks to compare
- **THEN** compare does not open and the viewer is told the limit is four, and the notice clears
  once the selection is back within 2 to 4

### Requirement: Hold Option for the A/B loupe

In compare, holding Option (Alt) while a pane other than the first selected photo has focus or the
pointer SHALL show the first selected photo in that pane at that pane's current transform. Releasing
Option, pressing Escape, the window losing focus, the page becoming hidden, or compare closing SHALL
each end the loupe and restore the pane's own photo, wherever focus is. The loupe SHALL NOT change
any flag, rating or transform.

#### Scenario: Hold and release

- **WHEN** the viewer holds Option over pane B and then releases it
- **THEN** pane B shows photo A while Option is held and photo B again after release, at an
  unchanged transform

#### Scenario: Release in a text field

- **WHEN** the viewer holds Option over pane B, focuses a text field or opens the shortcut sheet,
  and then releases Option
- **THEN** pane B shows photo B again

#### Scenario: Blur cancels

- **WHEN** the window loses focus while Option is held over pane B
- **THEN** pane B shows photo B again even though no key release was received

### Requirement: Safe privacy reset of culling flags

The web viewer SHALL let the acting Profile clear its culling flags for one Library or for all of
its Libraries, each after confirmation. Removing this device SHALL clear every Profile's culling
flags in this browser. A reset SHALL delete only culling flag records and SHALL NOT change server
ratings or any other stored preference.

#### Scenario: Library reset

- **WHEN** a Profile confirms "Clear culling flags in this Library"
- **THEN** that Library's flags for that Profile are gone, its other Libraries' flags, other
  Profiles' flags and all ratings are unchanged, and the cleared count is reported

#### Scenario: Reset in a Revealed session

- **WHEN** a Profile confirms the culling view's reset while restricted items are revealed
- **THEN** only that session's in-memory flags are cleared and counted, and the Profile's kept
  flags for the Library are unchanged

#### Scenario: Flags held in memory are counted

- **WHEN** a reset clears flags that were held in memory because storage refused them, or Profile
  settings lists the Libraries with flags
- **THEN** those flags are cleared and included in the reported count, each photo counted once,
  and settings lists a Library with in-memory flags only and offers its reset

#### Scenario: Cancelled reset

- **WHEN** the viewer dismisses the confirmation
- **THEN** no flag is removed

#### Scenario: Device removal

- **WHEN** the viewer removes this device
- **THEN** no culling flag record remains in this browser's storage

#### Scenario: Another tab is open at device removal

- **WHEN** a second tab that was open before the device was removed flags a photo
- **THEN** that tab keeps the flag in memory and reports it as not kept, and no record is written
