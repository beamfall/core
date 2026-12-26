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

Core SHALL record the mount point, filesystem and device number of each media file's drive before the file can enter the catalog, and keep the record across crashes, yields and restarts. A mount point is the nearest folder at or above the file whose device number differs from its parent folder's at that moment. Device numbers SHALL only tell which files were last seen together, never which drive is mounted, because a reboot changes them and another drive can take one over.

#### Scenario: A scan is abandoned

- **WHEN** a scan stops part way, by a crash or because it was abandoned, after drives were renumbered
- **THEN** the next scan marks deleted files missing, on those drives and elsewhere

#### Scenario: Which filesystem is mounted

- **WHEN** Core records or checks a drive
- **THEN** it recognizes ext2, ext3, ext4, Btrfs and ZFS by the volume and any other filesystem by its type alone

### Requirement: Files on an absent drive stay listed

Before it catalogs a file, a scan SHALL check each recorded mount at, above or below its root. A mount is present when its folder is still a mount point with the recorded filesystem. If it is not, and more than half of the files it held are gone, Core SHALL keep the files whose nearest recorded mount it is listed and judge the rest of the root as usual. Files that `.beamfallignore` leaves out SHALL NOT count and are not kept.

#### Scenario: A drive is absent

- **WHEN** a recorded drive below the root is unmounted, whether its mount folder is empty, gone, a dangling symlink or holds other files, and whether or not another drive now has its device number
- **THEN** its files stay listed on every scan until it returns
- **AND** files deleted elsewhere under the root are marked missing

#### Scenario: Which files a drive held

- **WHEN** a scan first finds a recorded drive absent
- **THEN** it records the files listed there that carry the drive's device number, or are gone, before it catalogs any file from the bare mount folder
- **AND** the files that it read from the drive and has yet to catalog, and those that another drive held too
- **AND** it leaves out the gone files last cataloged from the bare mount folder if a finished scan has reached every file on the drive
- **AND** until the drive is found again, only those of them that are still listed and not left out by `.beamfallignore` decide whether it is away

#### Scenario: A drive leaves during a scan

- **WHEN** a drive is unmounted while the walk is in it or before the walk reaches it, or between a yield and its resume
- **THEN** its files stay listed

#### Scenario: A drive returns before the scan ends

- **WHEN** a scan finds a recorded mount gone, at its start or during the walk
- **THEN** its files, and those of any drive mounted inside it that the walk missed, stay listed for that scan even if it is back when the scan ends
- **AND** the next scan checks it again

#### Scenario: A drive known by type alone looks empty

- **WHEN** a mount of a filesystem recognized by type alone cannot be listed, or lists nothing but names that start with a dot
- **THEN** it counts as absent

#### Scenario: A mount above the Library folder cannot be listed

- **WHEN** Core may enter a mount but not list it, and recognizes the filesystem by the volume
- **THEN** the mount counts as present

#### Scenario: Files deleted from a mounted drive

- **WHEN** files are deleted from a drive that is still there, even under a new device number and even if they were its only catalogued files
- **THEN** they are marked missing, subject to the ratio guard

#### Scenario: A drive is removed for good

- **WHEN** a drive never returns
- **THEN** its files stay listed, each scan logs the folder and the reason, and deletions elsewhere are still marked
- **AND** listing the folder, or the missing files, in `.beamfallignore` in the Library folder and scanning again marks those files missing, also when the drive is the Library folder itself or lies above it
- **AND** the record is dropped once none of the files the drive held is listed, as after moving them to the trash

#### Scenario: A drive is replaced

- **WHEN** another filesystem, or none, is mounted at a recorded mount point and at least half of the files the drive held are there, as after a copy to a new disk or a changed container bind
- **THEN** Core records the filesystem that is mounted there now, or drops the record when none is, and the same scan marks the rest missing, subject to the ratio guard

#### Scenario: Drives take turns at one mount point

- **WHEN** files are cataloged from another drive that is mounted where a recorded one is absent
- **THEN** Core records both drives, and the files of each stay listed while it is absent, also when both had the same device number, and when a drive came or went during a scan
- **AND** a path that both held stays listed until neither has it, and once known to be on both is no sign that the absent drive was replaced
- **AND** other files deleted from the drive that is mounted are marked missing, subject to the ratio guard
- **AND** giving up one of them leaves the files of the other listed

#### Scenario: New files arrive where a drive is absent

- **WHEN** the bare mount folder receives new files, even more than the drive held
- **THEN** they do not count as the drive's, whose files stay listed, also when the operator ignores the new files or some of the drive's, and when the only scan that found the drive was stopped

#### Scenario: Libraries scanned before mounts were recorded

- **WHEN** a Library without recorded mounts is scanned
- **THEN** Core first records the mount of each catalogued file that exists, even when the drive cannot be listed
- **AND** a file that is gone counts as deleted when its device number is one that the files still on its folder's drive were last seen with, or the number of that drive when none is left there
- **AND** a file without a device number counts as deleted only on a drive inside the Library folder that still has files
- **AND** Core records an unknown drive for the other files, so those of a drive absent from inside a mounted one stay listed

#### Scenario: Where an unknown drive is recorded

- **WHEN** the nearest existing folder of such a file has no catalogued file in or below it
- **THEN** that folder is the unknown drive's mount point, however many folders are missing in it, and otherwise the topmost missing path is
- **AND** an unknown drive counts as absent until at least half of its files are there

#### Scenario: Many folders are kept

- **WHEN** a scan or preview keeps files under more than ten mount points
- **THEN** it names ten and gives the number of the others

#### Accepted limits

- A mount on the same device as its parent folder, such as a bind mount within one filesystem, is not recognized as a drive. Btrfs subvolumes have their own device numbers and are.
- A disk missing inside a mergerfs or shfs pool, or behind a network server that still answers, is covered by the ratio guard alone. Smaller losses are marked missing.
- Where the filesystem is known by type alone, a bare folder with visible content that a container mounts from another filesystem of the same type looks like the drive. The ratio guard still applies.
- Two drives of one filesystem known by type alone (exFAT, NTFS, XFS and all on macOS) are not told apart. When they change places, the files of the absent one are marked missing until it returns, unless the ratio guard keeps them.
- When a drive is mounted inside another one's folder, and a third drive that takes the outer one's place has a real folder of the same name, that folder's files and the inner drive's are not told apart.
- A mount known by type alone whose files were all deleted, leaving nothing visible, stays listed until something visible is on it or the operator gives it up. Files on ext2, ext3, ext4, Btrfs and ZFS are marked missing in that case.
- A mount that loses more than half of at least 20 files stays listed until enough files return or the operator gives it up, even when the deletion was intended.
- A drive that was reformatted, or replaced by one with less than half of the files, stays listed until half are back or the operator gives it up.
- Files written again to the same paths in the bare mount folder count as the drive's. Once they are half of them, the others are marked missing.
- A file catalogued without a device number, by an importer or as the last one before a scan was stopped, counts for its drive only while it is gone, so a drive can stay away longer than its files suggest.
- Files moved outside Beamfall from the bare mount folder to a drive that a finished scan had reached all files of do not count for the drive until a scan reaches them there. Before a scan has finished so, files hidden in that folder count for the drive too, and can get its other files marked missing if the folder shows again after another drive was mounted.
- A drive that reuses another drive's device number at the same place, before the rescan finishes, can claim that drive's files. They can then be marked missing until that drive returns.
- A drive that leaves and returns between two entries of one scan, without the walk finding it gone, can have files marked missing. The next scan lists them again.
- Windows reports no device numbers, so only the root check and the ratio guards apply there.
- Files last seen before mounts were recorded are judged by their old device numbers once. A file whose drive is away is marked missing if a file still on the drive around it was last seen with the same number, as when a restart between two scans passed it on. A deleted file with a number that no file left on its drive has, or without one, stays listed until the operator gives it up.
- When the bytes of a file on an absent drive are found at another path, the scan takes that for a move and lists only the new path. The file on the drive is listed again once the drive is back.
- A container that has the mount folder bound sees a mounted filesystem there even when the drive is away. New files in that folder count as those of another drive, so they stay listed after the drive returns until the operator gives them up.
- Moving an absent drive's items to the trash drops its record, so items restored while it is still away are marked missing.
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
