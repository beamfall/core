# Consistent, forgiving PIN entry on the web

Ticket: CORE-5031, `queue:core:main`.

## Why

The web app had six separate PIN fields that behaved differently. A refused PIN could close the
prompt and put the reason elsewhere on the page, a failed save discarded what was typed, a
mismatched confirmation was reported only on submit, and nothing let a person check their typing.
One feature was also called Restrictions, Show restricted content, Reveal and Relock.

## What Changes

- Every PIN and library passphrase field has a Show control, a label, and an announced error linked
  to the field. A refused PIN is cleared and the field takes focus for the next try.
- A wrong or throttled PIN when switching Profile in Manage reopens the prompt with the reason in
  it. Manage › Restrictions keeps its unlock and lock errors through the session reload.
- A mismatched confirmation is shown beside Confirm PIN once it is long enough to compare.
- A failed save keeps both values; a successful save clears them.
- The Profile entry PIN form in Manage is the same form as elsewhere, including Directions.
- The page and its menu item are both named Restrictions; the actions are Unlock and Lock and the
  state is Unlocked, in all five languages. The wire contract keeps its Reveal names.
- A PIN form opened by a click (Change PIN, Entry PIN) takes focus, so typing can start at once.
- Switch profile lists Profiles created, renamed, reordered or disabled in Console without a page
  reload.
- Wording and layout fixes across the Console and Manage pages, with no change to what a setting
  does. "Disable Viewer pairing codes" is now the positive "Allow Viewer pairing codes"; the stored
  value and its default are the same.

## Impact

Web app only. No wire, storage or PIN policy change.
