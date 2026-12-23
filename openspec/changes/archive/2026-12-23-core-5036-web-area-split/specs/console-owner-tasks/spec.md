## MODIFIED Requirements

### Requirement: One-click library rescan

Every library card in Server > Libraries and Content > Folders SHALL offer a "Rescan library"
button in the card header that scans all of the library's folders without asking for a folder, and
SHALL show the scan's state on the card: scanning (with progress when the server reports it),
finished, or failed with the server's reason. Scanning a single folder MAY remain as a secondary
control.

#### Scenario: Rescan from the card

- **WHEN** an admin clicks "Rescan library" on a library with two folders
- **THEN** both folders are queued for scanning and the card shows "Scanning" until the job ends

#### Scenario: Library without folders

- **WHEN** a library has no folders
- **THEN** the Rescan button is disabled and the card says to add a folder first
