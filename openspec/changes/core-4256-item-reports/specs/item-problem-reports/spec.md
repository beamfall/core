## ADDED Requirements

### Requirement: A Profile can report a problem on a visible item

`reportItemProblem` SHALL require a Profile Session and a Media item the caller can see. It
SHALL accept only the categories `video`, `audio`, `subtitles`, `metadata` and `other`, and an
optional comment of at most 2000 characters. The report SHALL start `open` and record the
Media's Library as its reveal anchor. An item in an encrypted Library SHALL be refused.

#### Scenario: Report filed

- **WHEN** a Profile reports `subtitles` on a visible item with a comment
- **THEN** an open report is stored for that Profile and item, and an `item_report.create`
  activity entry is written

#### Scenario: Hidden item

- **WHEN** a Profile reports a problem on an item its reveal filter hides
- **THEN** the call fails as not found and nothing is stored

#### Scenario: Unknown category

- **WHEN** a Profile reports with category `buffering`
- **THEN** the call fails naming the category and nothing is stored

### Requirement: Report reads are recipient-gated and reveal-filtered

`myItemReports` SHALL return only reports filed by the calling Profile. `itemReports` SHALL
require an Admin Session and MAY return any Profile's reports. Both reads SHALL omit any report
whose item the caller cannot currently see, before the limit is applied. Every report field
SHALL be registered in the field registry and pass the auth gate.

#### Scenario: Another Profile's report

- **WHEN** Profile B lists its own reports
- **THEN** Profile A's reports are absent

#### Scenario: Restricted Library unrevealed

- **WHEN** an admin lists reports without revealing a restricted Library
- **THEN** reports on that Library's items are absent

#### Scenario: No Admin Session

- **WHEN** a Profile Session without an Admin Session asks for `itemReports`
- **THEN** the call is refused

### Requirement: Admins comment on, resolve and reopen reports

`commentItemReport` and `setItemReportStatus` SHALL require an Admin Session and a report the
admin can see. A status change SHALL accept only `open` and `resolved`. An admin comment and a
change to `resolved` SHALL each create an `item-report` notification for the reporter, with the
report ID as its ref and the report's Library as its reveal anchor. Reopening SHALL NOT notify.

#### Scenario: Comment notifies the reporter

- **WHEN** an admin comments on a report
- **THEN** the comment is stored and the reporter's inbox gains an `item-report` notification

#### Scenario: Resolve then reopen

- **WHEN** an admin resolves a report and later reopens it
- **THEN** the report reads `open` again and the reporter got exactly one notification

### Requirement: A new report emits a webhook event

An `item_report.create` activity entry SHALL derive an `item.reported` webhook event naming the
item, unless the item is hidden from the webhook's filter.

#### Scenario: Report filed

- **WHEN** a Profile files a report on a visible item
- **THEN** subscribed webhooks receive an `item.reported` event with the item's title
