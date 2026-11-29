## Why

CORE-3664 lets Profiles arrange Home differently across the week.

## What Changes

- Store named Home section orders, visibility, weekly windows and a manual switch in the Profile navigation override.
- Resolve Focus modes in the requesting client's time zone and expose the result on Home and the Navigation Manifest.
- Add a Home switcher and Focus mode editing to web Profile Settings.
- Add a Listen / Watch / All control to Home and apply the effective selection on the server to Home, Search and See All.

## Impact

The GraphQL and REST manifest changes share additive wire contract 3.11.0. Apple and Android UI work is tracked separately.
