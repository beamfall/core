## Why

CORE-4758. Manage prompts an owner to add a folder even when the plugin can only read a network source. An owner looking for playlist settings should be able to find them independently of local file management.

## What Changes

- Split the Manage menu and settings search into Libraries and Sources. Reuse the Console setup form and its host restrictions for each group.
- Use plugin setup requirements, capabilities and media classes for existing controls, consistent with ADR-0244 D6 and ADR-0248.

## Impact

Web navigation and presentation only. Retain library identifiers, grants, persisted settings, source credentials and existing Console links.

## Console follow-up

CORE-4758 also separates Console Sources from Libraries. Keep both destinations searchable and preserve bookmarks, setup drafts and the existing host restrictions.
