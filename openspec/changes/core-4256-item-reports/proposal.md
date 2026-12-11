# Item problem reports

Ticket: CORE-4256 (`queue:core:main`).

## Why

A Profile that finds something wrong with a Media item (a broken video stream, missing audio,
out-of-sync subtitles, wrong metadata) has no way to tell the people who run the server other
than outside Beamfall. Admins have no list of known problems to work through.

## What Changes

- New catalog migration `0186_item_reports.sql` with `item_report` and `item_report_comment`.
  Reports carry the Media's Library as their reveal anchor. Reports are kept only for Media
  in the shared catalog; items in an encrypted Library are refused.
- GraphQL:
  - `reportItemProblem(mediaID, category, comment)`: any Profile Session, on a Media item it
    can see.
  - `myItemReports(limit)`: the calling Profile's own reports.
  - `itemReports(status, limit)`: the Console triage list. Needs an Admin Session.
  - `commentItemReport(id, body)`: Admin Session.
  - `setItemReportStatus(id, status)`: Admin Session. Resolves or reopens a report.
  - Category is a closed vocabulary: `video`, `audio`, `subtitles`, `metadata`, `other`.
  - Status is `open` or `resolved`.
  - Every read is reveal-filtered exactly like the notification inbox: a report on an item the
    caller cannot see is absent. `myItemReports` is also recipient-gated.
- An admin comment or a resolve sends the reporter an inbox notification of the new kind
  `item-report` through the existing notification store. Its `ref` is the report ID.
- Activity actions `item_report.create`, `item_report.comment` and `item_report.status`. The
  create action derives a new webhook event, `item.reported`.
- Web: a "Report a problem" action in the media detail page's More menu, and a Console
  "Problem reports" section that lists reports with comment, resolve and reopen. Strings ship
  in all five locales.
- Additive wire change. Publishing the next client-core-wire version is left to the landing
  owner.

## Non-goals

- Reporter replies after the first comment.
- Attachments or timestamps inside the item.
- Native clients' report screens.
