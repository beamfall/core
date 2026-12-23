# shared-viewing-history Specification

## Purpose

A viewer who uses several libraries, on one server or many, gets one merged catalog, one set of detail pages, one video player and one watch history for the same title, whichever authorized server holds the copy that plays.

## Requirements

### Requirement: Consistent details and resume
The Viewer SHALL preserve a single Profile's detail and watch position for an authorized local content match across playback sources.
#### Scenario: Change source
- **WHEN** a Profile pauses an authorized matching copy and chooses another source
- **THEN** the same detail and resume point are available
#### Scenario: No matching authorized copy
- **WHEN** content has no compatible visible local match
- **THEN** only the selected owner's metadata and playback history are used
#### Scenario: Permission loss
- **WHEN** a peer playback lease is revoked or has browse-only access
- **THEN** the owner rejects progress writes

### Requirement: Compare server media before playback
The Viewer SHALL place each server's reported stream facts beside its own playback control without starting a stream.
#### Scenario: Different copies
- **WHEN** a viewer opens a shared video with multiple sources
- **THEN** each source shows its own reported resolution, dynamic range, video codec and audio format where known
- **AND** missing facts are never inferred from another source

### Requirement: Offer merge choices across compatible libraries
The Viewer SHALL offer same-plugin libraries across available servers for explicit merging without a domain-specific list.
#### Scenario: Matching libraries exist
- **WHEN** a Profile opens the merge editor
- **THEN** equally named compatible libraries on different servers automatically appear in Merged Libraries, with no writes to source libraries or saved Profile preferences
- **AND** compatible libraries with custom names remain manually selectable and saved groups take precedence over automatic matches
#### Scenario: Ordered or audio content
- **WHEN** authorized matching items include container, sequence, or audio format facts
- **THEN** preserve that context, offer the appropriate stream indicators, and honor the plugin's resume policy
#### Scenario: Customize an automatic group
- **WHEN** the Profile chooses a generated group in the editor
- **THEN** it starts with the current name and members and persists only on Save
- **AND** restoring automatic grouping removes the override and leaves all source libraries intact

### Requirement: Related results for a merged artist search
A merged music directory SHALL show accessible albums and tracks for an exact artist search in addition to the artist result.
#### Scenario: Search an artist
- **WHEN** the viewer enters a matching artist name in the merged Artists search
- **THEN** album links and paged tracks follow the selected servers and artist relationships, even when their titles omit the search term
#### Scenario: Clear search
- **WHEN** the viewer changes or clears the search
- **THEN** unrelated results disappear and only the current search can supply playback choices

### Requirement: Alternative video files
The Viewer SHALL group visible standalone videos with matching title, release year and corroborating metadata (a matching synopsis or, for duration-only summaries, matching certification and audience score) in local and merged library grids, retaining each distinct file as a playback option.
#### Scenario: Multiple versions in one library
- **WHEN** a library contains a long and a short file with the same identifying metadata
- **THEN** the longer file represents the card and both runtimes are offered with their own playable identities
#### Scenario: Ambiguous match
- **WHEN** release years or available identifying metadata disagree, or an item belongs to a sequence
- **THEN** the Viewer does not combine different files by title alone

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

### Requirement: Native merged library browsing
A merged Library SHALL present native Recommended and Library views with accessible navigation, consistent cards and a server filter.
#### Scenario: Browse the merged catalog
- **WHEN** the viewer opens a merged Library and chooses See all
- **THEN** the viewer reaches the searchable library view with the same grouping and per-source playback choices
#### Scenario: Unavailable source
- **WHEN** a selected source becomes unavailable
- **THEN** the Viewer preserves the source restriction and offers recovery without widening the search

### Requirement: Shared video player
The Viewer SHALL use the same full-window video controls across servers and keep playback bound to the chosen server.
#### Scenario: Play a shared copy
- **WHEN** the Viewer selects a remote video
- **THEN** the Beamfall video transport fills the viewer, uses the selected stream and returns to the original context on Back
#### Scenario: Access ends
- **WHEN** authorization ends or playback closes
- **THEN** the Viewer releases the shared stream without starting a local copy
