## ADDED Requirements

### Requirement: Add Library picks a type first, then asks only what that type needs

Console's Create Library dialog SHALL open on a single radio group of media types, each with an
icon, a name and a one-line description, grouped by the setup kind its plugin declares:
`live-source` capability for a provider, a `subscriptions` importer for feeds, otherwise folders.
Continuing SHALL show only that kind's fields, and going back SHALL keep what was entered.

#### Scenario: Podcasts are listed with internet sources

- **WHEN** an admin opens Add Library on a server with the podcasts plugin installed
- **THEN** Podcasts appears under "From the internet or a provider" with its description

### Requirement: Uninstalled first-party types link to Plugins

A known first-party type whose plugin is not installed SHALL be shown muted, SHALL NOT be
selectable and SHALL link to the Plugins page.

#### Scenario: Type not installed

- **WHEN** the karaoke plugin is not installed
- **THEN** Karaoke is shown muted with a link to the Plugins page and cannot be chosen

### Requirement: A feed library is created with its feeds

For a type whose plugin has a `subscriptions` importer, the second step SHALL take feed addresses,
which can be pasted or found by search, and the folder episodes download to. Submitting SHALL send
`createLibrary` with that folder, then `followFeed` for each address. A feed the server refuses
SHALL be named in an error while the library is kept.

#### Scenario: Podcast library with two feeds

- **WHEN** an admin picks Podcasts, adds two feed addresses and a download folder and creates it
- **THEN** one `createLibrary` call carries the folder and two `followFeed` calls carry the new
  library's id
