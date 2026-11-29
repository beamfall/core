## Why

CORE-3664 lets Profiles arrange Home differently across the week.

## What Changes

- Store named Home section orders, visibility, weekly windows and a manual switch in the Profile navigation override.
- Resolve Focus modes in the requesting client's time zone and expose the result on Home and the Navigation Manifest.
- Add a Home switcher and Focus mode editing to web Profile Settings.

## Impact

The GraphQL and REST manifest contracts gain optional fields. Apple and Android UI work is tracked separately.
