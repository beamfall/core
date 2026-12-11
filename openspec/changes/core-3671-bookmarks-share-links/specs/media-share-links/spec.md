## ADDED Requirements

### Requirement: Share links are public and credential-free

Core SHALL expose a feed-catalogued Media's feed URL, website link and item link only when each is
an absolute http or https URL with a public host and no credentials. A URL with userinfo, a
credential-like query parameter, a token-like path segment, or a private, loopback, link-local or
internal host SHALL be null, and a server-internal URL SHALL never be exposed.

#### Scenario: A credentialed source

- **WHEN** the only link a source has carries a token query parameter
- **THEN** the share link is null

#### Scenario: A clean link

- **WHEN** an item's link is a public https URL without credentials
- **THEN** the share link is that URL

### Requirement: Ingest keeps the public links

The feed parser SHALL read an item's link (RSS `<link>`, Atom alternate link). Ingest SHALL store the
item link and the channel website link after sanitising them, so a credentialed link is never stored.

#### Scenario: A polled feed with item links

- **WHEN** a Subscription is polled and its entries carry public links
- **THEN** the item and website links are stored and served by `mediaShareLinks`

### Requirement: Private feeds expose no feed or enclosure link

A Subscription with stored feed credentials SHALL expose no feed URL and SHALL NOT fall back to the
enclosure URL for an item link.

#### Scenario: A feed with stored credentials

- **WHEN** a Media comes from a Subscription that has stored feed credentials
- **THEN** its feed URL and item enclosure fallback are null
