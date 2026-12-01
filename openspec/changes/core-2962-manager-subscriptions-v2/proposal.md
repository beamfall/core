## Why

CORE-2962 (ADR-0238, NEW-PC10): Manager Subscriptions (W7) needs the full operational table
(follower counts, downloaded/total entries, size, download policy, retention, last/next check and
health status), Refresh all, household default download policy, the adult viewer-follow toggle,
write-only keyed directory credentials held in the secure store, and auto-derived download folders
with an optional override.

## What Changes

- Store & Graph:
  - `SubscriptionInfo.followerCount` reports how many Profiles follow each Subscription.
  - `subscriptionSettings` query and `setSubscriptionSettings` mutation (manager-gated) persist the
    household default download policy, default Latest N (default 3) and the `viewerFollowAllowed`
    toggle (default on for adult Profiles). `followFeed` enforces `viewerFollowAllowed` for
    non-manager sessions and uses the household default policy when none is specified.
  - `setFeedDirectoryCredentials` mutation (manager-gated) stores or clears the keyed directory API
    key and secret in the server's 0600 secure store. The graph only returns
    `directoryCredentialsConfigured: Boolean`; neither key nor secret is ever returned.
- Web (`internal/web/app/src/areas/manage/pages/SubscriptionsPage.tsx`):
  - Upgraded Subscriptions table with columns: Show, Library, Followers, Episodes (on server / in
    feed), Size, Policy, Retention, Last checked, Next check, Status, and row actions (Refresh,
    Edit, Remove).
  - Status badges use amber only for failing (`failing`, `warning`) or moved (`movedAt` set) feeds;
    OK and Retired stay neutral.
  - Toolbar adds Refresh all alongside Library selector and Export OPML.
  - Settings section for Default download policy & N, Viewer Follow allowed toggle, and write-only
    directory credentials (key + secret) in the secure store.
  - Add subscription defaults the download folder automatically from the Library root, with an
    optional override toggle.

## Out of scope

- Seed-from-folder wizard (CORE-2964).
- Client-side OPML import flow in Manager (covered by existing plugin importers).
