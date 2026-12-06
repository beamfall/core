## ADDED Requirements

### Requirement: GraphQL API exposes Watch Party join code issue, join, and revoke mutations

The `/api/graphql` dispatcher SHALL expose session-scoped mutations `issueWatchPartyJoinCode`,
`joinWatchPartyByCode`, and `revokeWatchPartyJoinCode` registered across `scopedFields`,
`fieldHandlerRegistry`, `fieldArgumentRegistry`, `resultTypes`, and the published wire contract.

#### Scenario: Host issues a Watch Party code and another session joins over GraphQL

- **WHEN** the host session executes `issueWatchPartyJoinCode` and an eligible second session
  executes `joinWatchPartyByCode`
- **THEN** the joining session receives the party anchor (`partyID`, `item`, `positionMS`,
  `presentAtMS`) and a `group.sync` roster event is written to the outbox

#### Scenario: Joining via Watch Party code rejects profiles barred by Reveal

- **WHEN** a session whose profile or reveal state cannot see the party content calls
  `joinWatchPartyByCode`
- **THEN** GraphQL refuses the join with the visibility error without admitting the session to the
  party
