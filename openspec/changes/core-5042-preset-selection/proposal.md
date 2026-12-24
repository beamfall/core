## Why

CORE-5042. A Library's naming preset is one template, rendered for every item.
The Film & TV mixed default holds both a film and an episode pattern, so it can
name an episode as a film or double its season and episode codes.

## What Changes

- Core names each file through the chosen preset's alternatives and conditions,
  as the plugin declares them (`Alternatives`, `AppliesWhen`, plugin SDK).
- A file no preset can name keeps its current name and is reported as skipped.
- The plan preview and the rename use one plan, including a rename in place.

## Impact

Store file plans, the legacy organize calls, the web plan dialog. No schema,
GraphQL argument or migration changes. Needs plugin SDK v0.7.15, and the Film &
TV release that declares the conditions must arrive in the same landing.
