## ADDED Requirements

### Requirement: Unmatched groups offer exits for content not in the catalog

Each group's panel SHALL offer three exits for files that are not in any catalog: keep the items
as personal videos, move them to another library or type, and ignore the folder. Keeping and
ignoring SHALL hide every item in the group from the queue after a confirmation that says nothing
is deleted. Moving SHALL lead to Manage → Libraries.

#### Scenario: Keep a group as personal video

- **WHEN** a manager chooses "Keep as personal video" on a group of three items and confirms
- **THEN** each of the three queue rows is dismissed and the list reloads without them

#### Scenario: Move to another library

- **WHEN** a manager chooses "Move to another library or type"
- **THEN** the page opens Manage → Libraries

### Requirement: Hiding the whole queue says nothing is deleted

The page-level action that dismisses every queue row SHALL be labelled "Hide all records" and SHALL
show "Nothing is deleted" next to the button and in its confirmation.

#### Scenario: Hide all records

- **WHEN** a manager opens "Hide all records"
- **THEN** the confirmation states how many records are hidden and that nothing is deleted

### Requirement: The group panel leads with the best candidate

The group panel SHALL state in one line why the group did not match. When the queue recorded a
best candidate for the group, the panel SHALL show it with a primary "Match all N" action that
applies it to every item in the group. Search, a pasted catalog ID, other candidates and per-file
choices SHALL sit behind a disclosure that is open by default only when there is no best
candidate.

#### Scenario: Match all with the recorded candidate

- **WHEN** a manager chooses "Match all 4" on a group whose best candidate is "Alpha"
- **THEN** `fixMatch` runs with Alpha's candidate ID for each of the four items

#### Scenario: No best candidate

- **WHEN** a group has no recorded candidate
- **THEN** the search disclosure is open when the panel opens

### Requirement: Batches report progress and a summary

A batch of matches or hides started from the page SHALL show a progress indicator with the number
done and the total while it runs, and SHALL end with a summary of how many succeeded and which
items failed. One failure SHALL NOT stop the rest.

#### Scenario: Partial failure in a bulk match

- **WHEN** a bulk match of five items fails for one item
- **THEN** the summary says four of five were matched and names the failed item

### Requirement: The group list is searchable, sortable and filterable

The group list SHALL fill the available height on wide screens and SHALL offer a text search over
group names, a sort by item count or by lowest score, and a reason filter for low score, no result
and ambiguous groups.

#### Scenario: Filter by reason

- **WHEN** a manager picks the "Ambiguous" reason filter
- **THEN** only groups whose reason is `ambiguous` are listed

#### Scenario: Sort by score

- **WHEN** a manager sorts by score
- **THEN** the group with the lowest best confidence is listed first

### Requirement: Selected groups can be matched or hidden together

Each group row SHALL be selectable. With rows selected the page SHALL offer to match every
selected group that has a recorded best candidate, after a preview listing each group and its
candidate, and to hide every selected group.

#### Scenario: Preview before a bulk match

- **WHEN** a manager selects two groups with best candidates and chooses "Match selected"
- **THEN** a preview lists both groups with their candidates, and nothing is written until the
  manager confirms

### Requirement: Near-threshold groups named like their folder are accepted in one click

A group whose reason is `below-threshold`, whose best confidence is within 0.1 of its threshold and
whose candidate title equals its folder title SHALL offer a one-click accept in the list.

#### Scenario: One-click accept

- **WHEN** a group in folder "Alpha (2020)" has best candidate "Alpha" at 75% against an 80%
  threshold
- **THEN** its row offers "Accept", which matches every item in the group to that candidate

### Requirement: Groups can be worked from the keyboard

Outside text fields and dialogs, `j` and `k` SHALL open the next and previous group in the list
and `Enter` SHALL move focus into the open group's panel.

#### Scenario: Keyboard navigation

- **WHEN** focus is not in a text field and the manager presses `j`
- **THEN** the next group in the list opens
