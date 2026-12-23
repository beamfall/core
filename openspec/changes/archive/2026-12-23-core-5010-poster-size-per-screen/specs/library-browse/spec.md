## MODIFIED Requirements

### Requirement: Web viewer grids offer a poster size

The web Library toolbar SHALL offer Small, Medium and Large poster sizes, Large being the default
and the size the grids had before. The choice SHALL be kept per browser for each kind of screen and
SHALL set the column floor of every viewer poster grid, so a smaller size fits more columns. The
letter rail, keyboard focus, card titles and lazy image loading SHALL keep working at every size.

#### Scenario: Smaller posters fit more per row

- **WHEN** a viewer picks Small in a Library toolbar
- **THEN** that grid and every other viewer poster grid show more columns than at Large

#### Scenario: The size is remembered

- **WHEN** a viewer picks Medium and reloads the page
- **THEN** the grids still draw at Medium

### Requirement: Web poster size is one app-wide preference offered on every pivot

The web viewer SHALL keep one Small, Medium or Large poster size preference for the whole app on
each kind of screen. Every Library pivot (Recommended, Library, Collections, Categories) SHALL offer
the control for it whenever it shows its pivots, in every view mode, and a change on any page SHALL
reach every page on that kind of screen.

#### Scenario: One choice across pivots

- **WHEN** a viewer picks Medium on the Recommended pivot and opens the Library pivot
- **THEN** the Library pivot's control shows Medium and its grid draws at Medium

#### Scenario: A choice on any pivot reaches Home

- **WHEN** a viewer picks Small on a Library's Categories pivot and opens Home
- **THEN** Home's shelf cards draw at the Small width

### Requirement: The web poster size roams with the Profile

The web viewer SHALL save a poster size pick to the signed-in Profile as the per-Profile client
preference for the screen it was picked for: `web.poster-size.phone`, `web.poster-size.tablet` or
`web.poster-size.desktop`. It SHALL draw a Profile's saved size in any browser once that Profile's
preferences load. A Profile with no saved size SHALL keep the browser's own value.

#### Scenario: A pick follows the Profile to another browser

- **WHEN** a viewer picks Small in one browser and signs in to the same Profile in another browser
  on the same kind of screen
- **THEN** the other browser draws Small once the Profile's preferences load

#### Scenario: No saved size keeps the browser's value

- **WHEN** a Profile with no saved size opens the viewer in a browser whose value is Medium
- **THEN** the viewer draws Medium and saves nothing to the Profile

#### Scenario: A Profile switch drops a queued save

- **WHEN** a save is still queued as the identity changes (Profile switch, reveal or relock)
- **THEN** the save is not sent under the new session

## ADDED Requirements

### Requirement: Each kind of screen keeps its own poster size

The web viewer SHALL treat a window up to 760 px wide as a phone, one from 761 to 1100 px as a
tablet and a wider one as a desktop, and SHALL draw the size chosen for that screen. A pick SHALL
change only the screen it was made for. When a window crosses one of those widths, the viewer SHALL
draw the other screen's size without a reload.

#### Scenario: A phone pick leaves the desktop alone

- **WHEN** a viewer whose desktop draws Large picks Small in a phone-width window
- **THEN** the phone-width window draws Small and a desktop-width window still draws Large

### Requirement: An earlier single poster size still applies

A screen with no size of its own SHALL use the earlier single value: `web.poster-size` on the
Profile, else the browser's own. The web viewer SHALL NOT write a size to a Profile the viewer did
not pick it under.

#### Scenario: The Profile saved one size before

- **WHEN** a Profile that saved Medium before sizes were kept per screen opens the viewer on any
  screen
- **THEN** the viewer draws Medium there until a size is picked for that screen

### Requirement: Profile settings set the poster size for every screen

Profile settings SHALL offer the poster size for phone, tablet and desktop, so a viewer can set all
three from any one of them.

#### Scenario: Setting the phone size from a desktop

- **WHEN** a viewer on a desktop chooses Small for Phone in Profile settings
- **THEN** the desktop's grids do not change, and the Profile's phone-width windows draw Small
