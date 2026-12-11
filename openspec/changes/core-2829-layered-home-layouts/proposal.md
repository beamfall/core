# Layered Home and Library layouts

Ticket: CORE-2829 (design). Decision record: ADR-0251 in core-private
(`docs/adr/0251-layered-home-and-library-layouts.md`). Build tickets:
CORE-4190 to CORE-4200.

## Why

Home is customised through three mechanisms built at different times:
CORE-1972's per-Profile order and hidden list in `nav_override`, Home Studio's
full per-Profile or server-template snapshot in `home_config`, and Home Focus
modes. A customised Profile holds a copy that never receives later template
rows, Smart Collections or plugin rows. Plugins cannot contribute Home rows.
Only the core web console can edit. Saves have no revision, history,
conflict detection or lock. Library landing pages cannot be customised.

## What Changes

- One layout document per (scope, scope ID) for `server_template`, `profile`,
  and later `library_template` and `library_profile`, storing a delta over the
  layer above (order, per-row overrides, added rows, removed rows, hero) with a
  revision, actor and base revision, and 20 retained revisions.
- Resolution order: defaults (core rows, Smart Collections, Suggested
  first-party plugin rows), server template, Profile, access filter, Home Focus
  overlay. Rows added upstream are placed by anchored insertion.
- Stable row keys: existing core Section IDs, `library.<id>.recent`,
  `smart.<id>`, `plugin.<pluginID>.<rowID>`, `custom.<random>`.
- Plugins declare Home row candidates (`homeRows`) from the existing
  SectionSpec vocabulary: at most 8, at most 2 Suggested, reading only their
  own Library kind. Only first-party Suggested rows are on by default.
- A server-computed row catalog lists what the actor may add, grouped, with
  typed parameters.
- Manager locks (`none`, `rows`, `all`) on a template or a Profile, enforced
  at write time.
- One editor model (move, hide, add, remove, rename, parameters, reset,
  restore, undo until Save) on web, Mac, iPad, Apple TV and Android phone.

## Wire impact

None in this change. ADR-0251 §4 proposes `homeLayoutDocument`,
`homeRowCatalog`, `previewHomeRow`, `homeLayoutHistory`, `editHomeLayout`
(ops with `baseRevision`, `CONFLICT` and `LOCKED` errors), `resetHomeLayout`
with a scope, `restoreHomeLayout` and `setHomeLayoutLock`, plus an optional
`Layout.revision`, as one additive `client-core-wire` minor after stack 8's
3.28.0 (CORE-4193). Existing Home fields stay as deprecated adapters for one
minor. Storage needs one catalog migration in the window after stack 8
(CORE-4190).

## Non-goals

- Code in this change: it records requirements for the build tickets.
- New manifest Section kinds, Source kinds or card styles.
- Row presentation, which belongs to layout styles (ADR-0247) and themes
  (ADR-0231).
- Changing access: Library access and Reveal remain the only access controls.
