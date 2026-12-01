# GraphQL refuses undeclared arguments and fields

Ticket: CORE-2878 (`queue:core:main`).

## Why

`/api/graphql` dropped anything a request named that the server does not declare. A request for
`createJellyfinCompatKey(profileID, name, scopes: ["compat.read"])` therefore minted a key with the
default read and refresh scopes (CORE-2725). The caller got a wider credential than it asked for,
and nothing told it so.

## What Changes

- Each top-level field's arguments are checked against its declaration (`fieldArgumentRegistry`).
  Input-object fields are checked too, wherever the declaration lists them.
- Nested selections are checked against the reflected result shape that the committed nested
  schema publishes. `__typename` is allowed anywhere.
- Any mismatch fails the whole request before it runs. The error is `INVALID` and names the
  argument, input field or nested field.
- `uninstallPluginData`'s declared result now includes `purged`, which the resolver always
  returned. This is an additive wire-golden change.
- The web app stops selecting `profiles.libraryIDs` and caption-track `title`, which core never
  served. A conformance test checks every static web document against the declarations.
