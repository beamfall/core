## ADDED Requirements

### Requirement: Managers set household feed defaults

The server SHALL keep household feed settings (whether adults may follow feeds, the default
download policy and the default latest count). Any session MAY read them; only managers SHALL
change them, and only managers SHALL see the directory credential state.
A new Subscription added without a policy SHALL use the household default.

#### Scenario: Non-manager cannot change settings

- **WHEN** a non-manager calls `setFeedSettings`
- **THEN** the call is refused and the settings are unchanged

### Requirement: Household can turn off following for adults

Following a feed SHALL require an adult Profile. Managers SHALL always be allowed. Other adults
SHALL be refused when the household turned following off.

#### Scenario: Following turned off

- **WHEN** following is turned off and a non-manager adult follows a feed
- **THEN** the follow is refused and no follow is recorded

### Requirement: The directory credential is write-only

The server SHALL accept a key and secret for an extended feed directory only from a manager,
SHALL store them in the secure store, and SHALL report to managers only whether a credential is configured and
the provider name. Sending both empty SHALL clear it. Sending only one half SHALL be refused.

#### Scenario: Settings never echo the credential

- **WHEN** a manager stores a credential and then reads `feedSettings`
- **THEN** the response reports it configured and contains neither the key nor the secret

### Requirement: Managers see and act on every feed

The Console Subscriptions page SHALL list every Library's Subscriptions with health, follower
count, entry count, size, download policy, retention and poll times, and SHALL let a manager
add, edit, remove, refresh one or refresh all Subscriptions.

#### Scenario: Refresh all

- **WHEN** a manager refreshes all Subscriptions
- **THEN** a poll is queued for every Subscription and the count is reported
