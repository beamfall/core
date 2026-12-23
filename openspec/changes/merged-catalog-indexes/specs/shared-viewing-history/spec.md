## ADDED Requirements
### Requirement: Authorized merged indexes
The owner SHALL expose only shared, profile-visible library indexes, excluding private and trashed collections. Opening a group SHALL resolve its members within the original library and current permissions.
#### Scenario: Equivalent names
- **WHEN** libraries report the same category kind and value or household collection name
- **THEN** one entry opens the combined results and preserves source choices
#### Scenario: Revocation
- **WHEN** a library or collection becomes private
- **THEN** index and membership requests no longer expose it
### Requirement: Equivalent catalog entries
The Viewer SHALL combine exact media identifiers and compatible alternate copies within one library view while retaining distinct file identities.
#### Scenario: Multiple media types
- **WHEN** copies of one recording, book, standalone video or episode appear across servers
- **THEN** confirmed matches occupy one card and different creators, sequences, episodes and ambiguous matches remain separate

### Requirement: Native merged browse sections
The merged viewer SHALL follow the library plugin's browse layout and preserve the selected sources through indexes, credit roles and folder navigation.
#### Scenario: Multiple entity sections
- **WHEN** a library declares multiple indexes or a grid alongside ranked sections
- **THEN** each populated section opens its own combined results with matching source choices
#### Scenario: Scoped navigation
- **WHEN** browsing a credit role or folder
- **THEN** only visible entries in the selected libraries are included and remote filesystem paths remain private


### Requirement: Merged songbook
The merged viewer SHALL use the plugin's native songbook and host rail for compatible libraries, preserving read and playback scopes.
#### Scenario: A song available on two servers
- **WHEN** a viewer searches or changes order
- **THEN** matching copies appear once, the viewer can select a source, and only a host-library copy can enter a local party


### Requirement: Bounded songbook browsing
The viewer SHALL read the first song window without scanning the catalog and keep a bounded number of song rows mounted.
#### Scenario: Large catalogs
- **WHEN** a listener opens or searches a merged songbook with at least 50,000 entries per library
- **THEN** at most one page per member is requested initially, and letter navigation seeks via server indexes without fetching intervening pages
#### Scenario: Long browsing session
- **WHEN** the listener scrolls or loads earlier results
- **THEN** discarded rows can be revisited and the visible song stays anchored as the window moves


### Requirement: Bounded library browsing
Native and shared library lists SHALL limit retained pages and rendered cards independently of catalog size.
#### Scenario: Deep track and entity browsing
- **WHEN** a listener moves through a catalog of hundreds of thousands of items
- **THEN** indexed views fetch the visible range directly, discard distant pages and fetch them again on return
#### Scenario: Paging through merged libraries
- **WHEN** the viewer requests more items, albums or artists
- **THEN** each source reads at most one new page per step without replaying the prefix, and previous results remain reachable
