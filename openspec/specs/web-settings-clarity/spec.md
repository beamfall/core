# web-settings-clarity Specification

## Purpose
Make every Console and Manage setting understandable and findable for a home user: help buttons that explain unclear settings, sensible defaults and preset dropdowns, each setting under the menu item where people look for it, a search across both areas, and a clear split between the Console (server settings) and Manage (day-to-day library work).

## Requirements

### Requirement: Settings explain themselves with a help button

A Console or Manage setting whose name alone does not tell a home user what it does or when to change it SHALL show a (?) help button beside its label. Activating the button SHALL open a popover that names the setting and explains, in plain words, what it does, its default and when to change it. The button SHALL be keyboard operable, SHALL have an accessible name that includes the setting's name, and SHALL close on Escape or an outside click. Help text SHALL be localized in every shipped locale.

#### Scenario: Opening help

- **WHEN** an operator activates the (?) beside "Low-power mode" on the Operations page
- **THEN** a popover titled "Low-power mode" explains that Beamfall then runs one background task at a time, that this is the default, and when to turn it off

#### Scenario: Keyboard and screen reader

- **WHEN** a keyboard user tabs to the (?) beside a setting
- **THEN** its accessible name is "Help: " followed by the setting's name, Enter opens the popover and Escape closes it

### Requirement: Settings with a fixed set of sensible values use a dropdown

A setting whose useful values form a small known set SHALL be chosen from a dropdown that names each choice in plain words, rather than typed as a free number. The current value SHALL always be selectable, including a saved value that is not one of the presets. The dropdown SHALL show the default as preselected for a new record.

#### Scenario: Background workers

- **WHEN** the Operations page shows the background workers setting
- **THEN** it is a dropdown offering 1, 2, 4 and 8 workers with a plain-words hint for each, and a saved value of 3 is shown as "3"

#### Scenario: Remote quality limit

- **WHEN** the Remote access page shows the server-wide remote limit
- **THEN** it is a dropdown of "No limit" and quality presets labelled with their bitrate, and choosing one saves that bitrate

#### Scenario: Access window times

- **WHEN** an operator adds an access window for a managed profile
- **THEN** its start and end are chosen as times of day (00:00 to 24:00 in 30-minute steps), not entered as minutes since midnight

### Requirement: Console and Manage state distinct purposes

The Server menu SHALL open with a line describing it as the place to run the server, and the Content menu with a line describing it as the place to curate content. Each line SHALL link to the other area.

#### Scenario: Purpose lines

- **WHEN** the Server rail is shown
- **THEN** its top line says it runs the server and links to Content, and the Content menu's top line says it curates content and links to Server

### Requirement: No destination is duplicated or ambiguously named across areas

A destination SHALL NOT appear in both the Server and Content menus, and two destinations in either menu SHALL NOT share a name for different things. Library and source setup and server backups SHALL live only in Server, and their old Content addresses SHALL redirect. Switching Profile SHALL live only in the profile menu.

#### Scenario: Backups

- **WHEN** a person opens `/manage/backups`
- **THEN** they are taken to `/console/backups`, and the Content menu has no Backups item

#### Scenario: Parental controls name

- **WHEN** the Server rail is shown
- **THEN** the destination for managed-profile limits is named "Parental controls", not "Schedules"

#### Scenario: Libraries

- **WHEN** the Server and Content menus are compared
- **THEN** only Server has Libraries and Sources

### Requirement: Settings search

The Server rail and the Content menu SHALL each offer a settings search that lists matching settings and destinations from both areas, matched on their names and help text, each result labelled with its area and page. The search SHALL be operable by keyboard alone and SHALL announce how many results there are.

#### Scenario: Finding a setting by what it does

- **WHEN** an operator types "upload" into the Server settings search
- **THEN** "Remote quality limit" is listed under Server › Remote access

#### Scenario: Searching across areas

- **WHEN** a person types "trash" into the Content settings search
- **THEN** results from Content › Trash and from Server are both listed, each labelled with its area

#### Scenario: Finding the other area's page

- **WHEN** a manager types "backups" into the Content settings search
- **THEN** the Server › Backups page is listed, labelled Server

#### Scenario: Announcing the count

- **WHEN** a screen reader user types into the search and focus stays in the box
- **THEN** the number of results is announced each time it changes, and "No matching settings" when there are none

### Requirement: Choosing a search result reveals the setting

Choosing a settings search result SHALL open its page, reveal the setting (turning on the Advanced view when the setting is classified Advanced, and opening a collapsed section that holds it), scroll it into view and briefly highlight it.

#### Scenario: Revealing a setting

- **WHEN** an operator chooses "Remote quality limit" from the search
- **THEN** `/console/remote` opens with that setting scrolled into view and highlighted

#### Scenario: Advanced setting

- **WHEN** the Normal view is on and an operator chooses the "Events retention" result
- **THEN** the Advanced view turns on and the Operations page shows the field highlighted

#### Scenario: Setting that appears only after an action

- **WHEN** an operator chooses the Webhooks "Secret" result, a field shown only once the Add or Edit webhook form is open
- **THEN** `/console/webhooks` opens with the Add webhook button highlighted and focused, since the field itself is not on the page yet

#### Scenario: Page behind an unlock prompt

- **WHEN** an owner without an open Admin Session chooses the Server "Preview clips" result from Content and the page asks for the password
- **THEN** nothing is revealed behind the prompt, and once the page unlocks the setting is highlighted and focused
