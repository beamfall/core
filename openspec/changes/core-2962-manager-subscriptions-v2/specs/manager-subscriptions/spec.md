## ADDED Requirements

### Requirement: Subscription list reports follower counts

Each `SubscriptionInfo` returned by `subscriptions` and `addSubscription` SHALL carry
`followerCount`, the number of Profiles currently following that Subscription.

#### Scenario: Follower count reflects active follows

- **WHEN** two adult Profiles follow a Subscription
- **THEN** `subscriptions` returns `followerCount: 2` for that Subscription

### Requirement: Manager configures household subscription defaults and viewer-follow policy

The manager-gated `subscriptionSettings` query and `setSubscriptionSettings` mutation SHALL persist
`defaultDownloadPolicy` (default `latest`), `defaultDownloadLatestN` (default `3`), and
`viewerFollowAllowed` (default `true`). When `viewerFollowAllowed` is `false`, `followFeed` SHALL
refuse non-manager viewer sessions. When `followFeed` omits `downloadPolicy`, it SHALL apply the
configured household default policy.

#### Scenario: Disabling viewer follow blocks non-manager followFeed

- **WHEN** a Manager sets `viewerFollowAllowed` to `false`
- **THEN** an adult viewer session calling `followFeed` is rejected with a client error

#### Scenario: Household default download policy applies to new follows

- **WHEN** a Manager sets `defaultDownloadPolicy` to `new-only`
- **THEN** a subsequent `followFeed` without an explicit `downloadPolicy` creates the Subscription
  with policy `new-only`

### Requirement: Keyed directory credentials are write-only in the secure store

The manager-gated `setFeedDirectoryCredentials` mutation SHALL write or clear the keyed directory
API key and secret in the server's protected secrets directory. `subscriptionSettings` and
`setFeedDirectoryCredentials` SHALL expose only `directoryCredentialsConfigured: Boolean` and SHALL
NEVER return the key or secret values on the wire.

#### Scenario: Saving directory credentials never returns the secret

- **WHEN** a Manager saves an API key and secret via `setFeedDirectoryCredentials`
- **THEN** the response reports `directoryCredentialsConfigured: true` and contains neither the key
  nor the secret value

### Requirement: Manager Subscriptions page displays operational status and controls

The Manager Subscriptions page SHALL render the Subscriptions table with Show, Library, Followers,
Episodes, Size, Policy, Retention, Last checked, Next check, Status and row actions (Refresh, Edit,
Remove), plus a Refresh all action, household defaults & directory credentials controls, and an
auto-derived download folder with an optional override. Status styling SHALL use amber only for
failing or moved feeds, never for OK or retired feeds.

#### Scenario: Amber status appears only for failing or moved feeds

- **WHEN** the Manager Subscriptions page renders feeds in OK, failing, moved and retired states
- **THEN** only the failing and moved status badges use amber styling
