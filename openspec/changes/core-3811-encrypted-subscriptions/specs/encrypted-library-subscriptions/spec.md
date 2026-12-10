## ADDED Requirements

### Requirement: Encrypted Library Subscriptions live on the Library's plane

An unsealed Encrypted Library SHALL store its Subscriptions, back-catalogue entries, receipts,
download policy and poll state on its own plane. No feed URL, feed title, entry GUID or entry
metadata of such a Subscription SHALL be written to `catalog.db` or to a shared job payload.

#### Scenario: Subscribe and poll stay off the shared catalog

- **WHEN** a manager subscribes an unsealed Encrypted Library to a feed and the feed is polled
- **THEN** the Subscription, its entries and its poll state are readable through the store and
  `catalog.db` holds no row naming the Subscription, its feed or its entries

#### Scenario: Legacy catalog rows are unreachable

- **WHEN** `catalog.db` holds a Subscription for a Library that is now encrypted
- **THEN** every read and write of it reports the Subscription as not found and writes nothing

### Requirement: Encrypted feed downloads are ciphertext only

A download for an Encrypted Library Subscription SHALL be written only as a ciphertext object in a
store-managed folder that does not name the feed, and SHALL be imported as Media on the plane.

#### Scenario: Enclosure is stored without plaintext at rest

- **WHEN** a poll downloads an enclosure for an Encrypted Library Subscription
- **THEN** the entry is downloaded, its Media lives on the plane, and no file under the data
  directory holds the enclosure's plaintext

### Requirement: Retention and unsubscribe run on the plane

Retention SHALL apply to each unsealed Encrypted Library's Subscriptions on its plane, retiring a
download by marking its file missing and deleting its ciphertext object. Removing a Subscription
SHALL delete its entries, receipts, collisions, item-state imports and poll state on the plane.

#### Scenario: Keep-last-N retires older ciphertext

- **WHEN** a keep-last-1 Subscription holds two downloads and retention runs
- **THEN** the older download's file row is marked missing and only the newest object remains

#### Scenario: Unsubscribe cascades

- **WHEN** an Encrypted Library Subscription is removed
- **THEN** no plane row of the Subscription remains

### Requirement: A sealed plane refuses Subscription access

While an Encrypted Library's plane is sealed, every read and write of its Subscriptions SHALL be
refused, including subscribing, listing, polling state, downloads and removal.

#### Scenario: Sealed refusal

- **WHEN** the Library's plane is sealed and a Subscription read or write targets it
- **THEN** the request is refused and nothing is written to `catalog.db` or to disk in plaintext

### Requirement: Shared state never names an Encrypted Library Subscription

The shared events database SHALL hold no Encrypted Library Subscription ID. Following such a
Subscription SHALL be refused, and the background poll walk SHALL advance past it without writing
its ID into the shared job checkpoint or the server log.

#### Scenario: Follow refused

- **WHEN** a Profile follows an Encrypted Library Subscription
- **THEN** the request is refused and no `follow` row names the Subscription

#### Scenario: Poll checkpoint stays opaque

- **WHEN** the poll walk polls an Encrypted Library Subscription and yields
- **THEN** the job checkpoint does not contain the Subscription ID and the next claim resumes after it
