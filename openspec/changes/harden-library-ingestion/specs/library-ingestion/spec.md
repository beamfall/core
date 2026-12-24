## ADDED Requirements

### Requirement: Private photo delivery

When metadata stripping is enabled, Core SHALL refuse delivery and export if it cannot safely strip the source.

#### Scenario: Unsupported photo format

- **WHEN** a client requests an unstrippable photo with stripping enabled
- **THEN** delivery returns 404 and export refuses the original bytes

### Requirement: Scan reconciliation

Core SHALL batch unchanged file observations.

#### Scenario: Nothing changed

- **WHEN** a scan finds files whose size, times and content identity match the catalog
- **THEN** it updates when they were last seen in batches, without importing them again

### Requirement: Recorded drives

Core SHALL record the mount point and filesystem of each media file's drive before the file can enter the catalog, and keep the record across crashes, yields and restarts. A mount point is the nearest folder at or above the file whose device number differs from its parent folder's at that moment. Core SHALL NOT compare device numbers between scans, because a reboot changes them and another drive can take one over.

#### Scenario: A scan is abandoned

- **WHEN** a scan stops part way, by a crash or because it was abandoned, after drives were renumbered
- **THEN** the next scan marks deleted files missing, on those drives and elsewhere

#### Scenario: Which filesystem is mounted

- **WHEN** Core records or checks a drive
- **THEN** it recognizes ext2, ext3, ext4, Btrfs and ZFS by the volume and any other filesystem by its type alone

### Requirement: Files on an absent drive stay listed

Before marking files missing, a scan SHALL check each recorded mount at, above or below its root. A mount is present when its folder can be listed, is still a mount point and holds the recorded filesystem. If the mount is absent and any of its catalogued files is gone, Core SHALL keep all files under the mount point listed and judge the rest of the root as usual.

#### Scenario: A drive is absent

- **WHEN** a recorded drive below the root is unmounted, whether its mount folder is empty, gone, a dangling symlink or holds other files, and whether or not another drive now has its device number
- **THEN** its files stay listed on every scan until it returns
- **AND** files deleted elsewhere under the root are marked missing

#### Scenario: A drive leaves during a scan

- **WHEN** a drive is unmounted while the walk is in it or before the walk reaches it, or between a yield and its resume
- **THEN** its files stay listed

#### Scenario: A drive returns before the scan ends

- **WHEN** the walk finds a recorded mount gone
- **THEN** the mount counts as absent for that scan, even if it is back when the scan ends

#### Scenario: A drive known by type alone looks empty

- **WHEN** a mount of a filesystem recognized by type alone lists nothing but names that start with a dot
- **THEN** it counts as absent

#### Scenario: Files deleted from a mounted drive

- **WHEN** files are deleted from a drive that is still there, even under a new device number and even if they were its only catalogued files
- **THEN** they are marked missing, subject to the ratio guard

#### Scenario: A drive is removed for good

- **WHEN** a drive never returns
- **THEN** its files stay listed, each scan logs the folder and the reason, and deletions elsewhere are still marked
- **AND** adding the folder to `.beamfallignore` in the Library folder and scanning again marks the drive's files missing and drops the record
- **AND** moving the drive's remaining items to the trash and scanning again drops the record too

#### Scenario: A drive is replaced

- **WHEN** a mount is absent but every catalogued file under it exists, or none is left in the catalog
- **THEN** Core records the filesystem that is mounted there now, or drops the record when none is

#### Scenario: Libraries scanned before mounts were recorded

- **WHEN** an unseen file was last seen before the first scan that records mounts, and its nearest existing folder is on another device than the file was
- **THEN** its topmost missing folder counts as an absent drive until its files return, a scan finds a drive there, or the operator gives it up as above

#### Accepted limits

- A mount on the same device as its parent folder, such as a bind mount within one filesystem, is not recognized as a drive. Btrfs subvolumes have their own device numbers and are.
- A disk missing inside a mergerfs or shfs pool, or behind a network server that still answers, is covered by the ratio guard alone. Smaller losses are marked missing.
- Where the filesystem is known by type alone, a bare folder with visible content that a container mounts from another filesystem of the same type looks like the drive, and so does another drive of that type mounted in its place. The ratio guard still applies.
- A mount known by type alone whose files were all deleted, leaving nothing visible, stays listed until something visible is on it or the operator gives it up. Files on ext2, ext3, ext4, Btrfs and ZFS are marked missing in that case.
- A mount that loses more than half of at least 20 files stays listed until enough files return or the operator gives it up, even when the deletion was intended.
- A drive that was reformatted, or replaced by one without some of the files, stays listed until every file is back or the operator gives it up.
- A drive that leaves and returns between two entries of one scan, without the walk finding it gone, can have files marked missing. The next scan lists them again.
- Windows reports no device numbers, so only the root check and the ratio guards apply there.
- Files last seen before mounts were recorded are judged by their old device number once. A file whose drive is away and whose number has since gone to the drive of its nearest existing folder is marked missing. A deleted file whose own drive was renumbered in the meantime stays listed until the operator gives it up.
- A `.beamfallignore` file is read from the scanned folder, so giving up a drive takes a scan of the Library folder that holds the file.

### Requirement: Missing-ratio guard for each drive

The missing-ratio guard (at least 20 listed files, more than half unseen) SHALL apply to each mount on its own and keep only that mount's files listed. When it trips for the files on the root's own drive or for the root as a whole, the scan SHALL mark nothing missing. The guards against a walk without media files and against a root losing all of its files SHALL apply to the root as a whole.

#### Scenario: A pool loses most of its files

- **WHEN** more than half of a mounted pool's 20 files go unseen and one file is deleted elsewhere under the root
- **THEN** the pool's files stay listed and the other file is marked missing

#### Scenario: The operator ignores a folder

- **WHEN** the rules in `.beamfallignore` leave out catalogued files
- **THEN** those files do not count toward the guard, and they are marked missing however many they are

#### Scenario: Preview

- **WHEN** an operator previews a Library scan
- **THEN** the preview applies the same rules and names each folder it keeps, without changing the recorded drives

### Requirement: Automatic identification

Core SHALL keep automatic hints separate from operator pins and defer near ties with a default score margin of 0.05.

#### Scenario: Ambiguous candidates

- **WHEN** the two leading candidates differ by 0.03
- **THEN** the scan leaves the choice for operator review

### Requirement: Local artwork overlays

Core SHALL import eligible logo, clearlogo, clearart, disc, discart and banner sidecars into existing slots.

#### Scenario: Transparent logo

- **WHEN** a matching clearlogo PNG has transparent pixels
- **THEN** the logo slot preserves transparency

### Requirement: Plugin revocation freshness

Core SHALL reject rollback and invalid signatures and limit stale revocation use during network outages to 24 hours.

#### Scenario: Invalid signature

- **WHEN** a fetched revocation list has an invalid signature
- **THEN** Core refuses to trust it even if cached data is available

### Requirement: Guest parser and extension data

Core SHALL pass bounded parse context, consume text and typed fields from matched guests and honor the requested extension point.

#### Scenario: A guest asks for a specific point

- **WHEN** a guest lists extensions with an extension point ID
- **THEN** only bindings at that point are returned

### Requirement: Bounded child listings

Core SHALL fetch successive offsets for a flat paginated listing, stopping at a short page or the configured item bound.

#### Scenario: The first page fills

- **WHEN** the first page contains 100 rows and the listing permits 200
- **THEN** Core requests offset 100 and returns at most 200 rows

### Requirement: Incomplete local metadata

Core SHALL keep previously imported metadata and relations when a sidecar parse reports partial input.

#### Scenario: Interrupted write

- **WHEN** the parser recovers only the first part of a sidecar
- **THEN** the scan leaves its previous signature and credits intact for retry

### Requirement: Resolve external identifiers in manual identification

Core SHALL allow declared identifier lookups to produce a scraper-native candidate for manual review without creating an automatic match.

#### Scenario: A provider resolves a different record key

- **WHEN** a search by parsed identifier resolves to a provider record
- **THEN** the returned candidate uses the record key for subsequent lookup and refresh

### Requirement: Automatic identifier resolution

Without a scorer, Core SHALL only attempt declared record-ID lookups for an explicitly automatic bundle carrying a valid parser hint. It SHALL respect operator pins, optional credentials and queue-only policy and SHALL never fall back to automatic text search without a scorer.

#### Scenario: Explicit opt-in

- **WHEN** the bundle explicitly requests automatic identification and the selected provider resolves the hint
- **THEN** Core looks up and persists the provider-native record ID without pinning the match

### Requirement: Aggregate play import

Core SHALL aggregate positive play counts without expanding rows, treat zero as one legacy play and reject negative counts and overflowing totals.

#### Scenario: Repeated import

- **WHEN** an operator imports the same aggregate history twice
- **THEN** the projected count remains the source total and the last play never moves backwards

### Requirement: Hydration evidence

Core SHALL retain per-credit identifiers, track contributor identifiers and content advisories separately from numeric ratings.

#### Scenario: Missing first identifier

- **WHEN** only the second credit has a valid identifier
- **THEN** only that credit receives the identifier

### Requirement: Conditional scalar extraction

Core SHALL permit a scalar path to test a root object before reading its fields.

#### Scenario: Absent flag

- **WHEN** a required root predicate is missing
- **THEN** no artwork URL is generated from that path
