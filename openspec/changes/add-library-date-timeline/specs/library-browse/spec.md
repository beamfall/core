## ADDED Requirements

### Requirement: Library browse sorts by a plugin date field

The `libraryItems` read SHALL accept `sort: "field:<name>"` naming a date field the Library's
plugin declares Sortable and not Sensitive, and SHALL order the result by that date, newest first
on a descending read. Items with no value for the field SHALL sort after every dated item in both
directions, and items with the same date SHALL order by title. A date field declared Sensitive
SHALL be refused as a sort.

#### Scenario: Newest first

- **WHEN** a client reads a photos Library with `sort: "field:capture-date"` and
  `direction: "desc"`
- **THEN** the newest photo comes first and photos with no capture date come last

#### Scenario: Sensitive date refused

- **WHEN** a client sorts by a date field its plugin declares Sensitive
- **THEN** the read is refused

### Requirement: Library browse reports where each date bucket starts

On a read sorted by a plugin date field, the response SHALL report `dates`: one entry per bucket in
browse order, each with its `key`, the `offset` of its first item in the whole result and its
`count`, covering every dated item. `dateBucket` SHALL select `year`, `month` or `day` buckets,
defaulting to `month`, keyed `YYYY`, `YYYY-MM` or `YYYY-MM-DD` in the UTC calendar. Any other sort
SHALL report an empty `dates` list.

#### Scenario: Month buckets

- **WHEN** a client reads a timeline with `dateBucket: "month"`
- **THEN** each month present in the result appears once with where it starts and how many items
  it holds

#### Scenario: Unknown bucket refused

- **WHEN** a client passes a `dateBucket` other than year, month or day
- **THEN** the read is refused

### Requirement: Library browse seeks to a date

A read sorted by a plugin date field SHALL accept `seek`, a `YYYY`, `YYYY-MM` or `YYYY-MM-DD` key,
and SHALL start at the first bucket that key names; when none does, at the next bucket in browse
order; and past the last date, at the last bucket. The response's `offset` SHALL report where the
read started.

#### Scenario: Seek to a month with no photos

- **WHEN** a client seeks a descending timeline to a month with no photos
- **THEN** the read starts at the next older month and reports its offset

### Requirement: Web browse offers a Timeline with a date rail

The web viewer SHALL offer a Timeline sort only in a Library whose plugin has a date field to lay
out, and a photos Library SHALL open on it, newest first, without writing that default to the URL.
On a long Timeline the page SHALL show a date rail marking where each year and month starts.

#### Scenario: Photos open on the Timeline

- **WHEN** a viewer opens a photos Library's browse page with no sort in the URL
- **THEN** it reads newest first by capture date and shows the date rail

#### Scenario: Drag to a month

- **WHEN** a viewer drags the date rail and releases over a month
- **THEN** a bubble names the month under the pointer while dragging and the grid jumps there

#### Scenario: Cramped viewport

- **WHEN** the viewport is too narrow or short for the rail
- **THEN** a Dates control opens a sheet of years instead

#### Scenario: No Timeline without a date

- **WHEN** a viewer opens the sort menu of a Library whose plugin has no date to lay out
- **THEN** Timeline is not offered

### Requirement: The date rail is keyboard operable

The date rail SHALL be a single focusable slider whose value names the month on screen and how many
items it holds. Up and Down SHALL move one month, Page Up and Page Down one year, Home and End to
the first and last month, each jumping the grid there; Enter SHALL also focus the month's first
item.

#### Scenario: Page Down moves a year

- **WHEN** a keyboard user presses Page Down on the date rail
- **THEN** the grid jumps to the first month of the next year in browse order
