# shared-library-browse Specification

## Purpose

A viewer can browse one authorized library on another server, and can order, collapse and hide the server sections and library links in navigation.

## Requirements

### Requirement: Browse one authorized library
A single peer library SHALL use the viewer's library presentation and open details from the selected source.
#### Scenario: Single source
- **WHEN** a viewer opens an authorized peer library
- **THEN** the viewer can search, change display mode, and inspect an item without choosing the server again
- **AND** playback uses only that peer and requires playback access
#### Scenario: Browse-only access
- **WHEN** a library is restricted to browsing
- **THEN** details remain available and the viewer cannot start playback

### Requirement: Collapse server navigation
The Viewer SHALL let a Profile independently collapse or expand each server in the multi-server sidebar and remember the choice on this device.
#### Scenario: Browse merged libraries
- **WHEN** the viewer collapses one server using the keyboard or pointer
- **THEN** its links are concealed while the other servers, merged libraries and personal links remain accessible
- **AND** the compact icon rail still exposes library shortcuts

### Requirement: Independent library ordering
Profiles SHALL be able to reorder the merged list and each individual server's library submenu separately using the existing sidebar editing controls.
#### Scenario: Change one list
- **WHEN** a Profile moves a merged library or a library in a server submenu and chooses Done
- **THEN** its order persists for that Profile without changing other lists or access grants
- **AND** newly discovered entries appear after ordered entries while inaccessible ones stay hidden

### Requirement: Order the server sections
A Profile SHALL be able to place Merged Libraries and every individual server in any relative order, independently from their library lists.
#### Scenario: Put Merged Libraries between two servers
- **WHEN** the viewer reorders the sections and confirms the draft
- **THEN** the sidebar displays that order after reload and retains the library order and collapsed state of each server
- **AND** cancelling a later edit leaves the stored order intact

### Requirement: Hide individual server sections
The Profile SHALL be able to hide and restore individual server sections independently of merged membership.
#### Scenario: Merged libraries only
- **WHEN** the viewer hides every individual server in Reorder sections and saves
- **THEN** only merged groups remain in the library portion of the multi-server sidebar
- **AND** the editor still lists all servers so the viewer can restore them without losing order or collapse preferences

### Requirement: Hide individual library links
Profiles SHALL independently hide and restore links in local, peer and merged lists without changing access, pinned state or group membership.
#### Scenario: Hide the final entry
- **WHEN** all links in a section are hidden
- **THEN** the section editor remains accessible with all authorized links, including hidden ones

### Requirement: Prefer nearby equivalent video copies
Merged playback choices SHALL prefer local, then LAN, then remote for equivalent known video and audio formats. Explicit selections SHALL remain source-bound.
#### Scenario: Equivalent streams
- **WHEN** playable copies report identical resolution, video codec, dynamic range and audio format
- **THEN** the nearest copy is offered first within that quality group
- **AND** missing inventory, different quality and browse-only entries cannot win a proximity comparison
