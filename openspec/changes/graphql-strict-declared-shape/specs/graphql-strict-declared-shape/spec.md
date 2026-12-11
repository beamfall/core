## ADDED Requirements

### Requirement: Undeclared arguments are refused

The server SHALL refuse a GraphQL request that binds an argument the field does not declare, or an
input-object field its argument does not declare. It SHALL do this for queries and mutations, before
any field runs, with an `INVALID` error that names the argument or input field and the field.

#### Scenario: Narrower compat key scope

- **WHEN** an admin sends `createJellyfinCompatKey(profileID: "p", name: "Seerr", scopes: ["compat.read"])`
- **THEN** the request fails with `undeclared argument "scopes" on field "createJellyfinCompatKey"`
- **AND** no key is minted

#### Scenario: Undeclared input-object field

- **WHEN** a request sends `sourceItems(kind: "recently-added", entityFilter: {kind: "person", name: "A", extra: 1})`
- **THEN** the request fails with an `INVALID` error naming `extra` and `entityFilter`

### Requirement: Undeclared nested fields are refused

The server SHALL refuse a GraphQL request whose selection names a nested field that the field's
declared result shape does not contain. Fields reached through fragments, and fields that a
directive skips, SHALL count as selected. `__typename` SHALL always be accepted. Below a map, a
scalar, a recursive node or an object with its own JSON encoding, any selection SHALL be accepted.

#### Scenario: Phantom nested field

- **WHEN** a request selects `sourceItems(kind: "recently-added") { id phantomField }`
- **THEN** the request fails with `undeclared field "phantomField" selected on "sourceItems"`

#### Scenario: Declared selection with aliases

- **WHEN** a request selects `items: sourceItems(kind: "recently-added") { __typename id label: title }`
- **THEN** the request runs without errors
