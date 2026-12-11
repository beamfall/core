# Entity-kind browse never names an Entity whose Media a Profile cannot see

Ticket: CORE-3832 (`queue:core:main`)

## Why

`libraryEntities` (the Photos Places list and every Entity-kind view) totalled and listed every
untrashed Entity of a kind with no Media visibility check. Media counts honoured the certification
ceiling, so an Entity whose Media all sat above a managed Profile's ceiling was sent with
`mediaCount` 0, and its title (a place name) reached a client that must not see any photo there.
Parent bylines and child counts read linked Entities the same way.

## What changes

- Under a browse certification ceiling, an Entity that reaches Media (its own, or a child's
  through a child kind) but none the ceiling admits is left out of the kind totals, the listed
  total, the page, the letters, parent bylines and child counts.
- The ceiling is the Media browse's: an AccessGrant on the Media or a Locked ceiling keeps the
  Entity visible.
- The graph read passes each declared kind's child kinds, so the totalling read and the page read
  hide the same Entities.

## Non-goals

- Entities that reach no Media at all, and unrestricted Profiles, are unchanged.
- Mute and extras filtering of Entities is unchanged.
