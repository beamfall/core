# Import the collections a source reports item by item

Ticket: CORE-5105 (`queue:core:main`).

## Why

The Film & TV and local playlist importers report a static collection as one membership per item.
The import matched those items and counted them, once per source user, but created nothing.

## What Changes

- An import that includes the collections category creates one Collection for each collection name,
  with its members in the source's position order.
- Library-wide memberships that several source users repeat are matched and counted once.
- The report shows `collections=<n>`, the memberships found, and never "not yet importable".

## Non-goals

- No nested or rule-driven collections. Smart collections keep their all-or-nothing import.
- Ratings stay not importable.

## Failure modes

A member that matches nothing goes to the Unmatched queue and the rest of the collection is still
imported. A membership only an unmapped source user reports is skipped with that user. Re-importing
adds missing members at the end and never renames, reorders or removes anything.

## Rollback

Revert the change. Collections already imported are ordinary Collections and can be deleted.
