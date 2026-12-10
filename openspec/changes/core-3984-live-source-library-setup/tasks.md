## 1. Server

- [x] 1.1 `setLiveSourceConfig` / `liveSourceConfig` with validation, redaction and App Store suppression
- [x] 1.2 App store seam: secret write under `liveSourceSecretRef`, guide refresh enqueue
- [x] 1.3 Refuse roots for live-source libraries on create and on root edits
- [x] 1.4 Publish client-core-wire 3.25.0 and regenerate the wire goldens

## 2. Web

- [ ] 2.1 Live-source fields in the Create Library dialog in place of Folder
- [ ] 2.2 Replace the saved source from library settings
- [ ] 2.3 Strings in all five locales

## 3. Tests

- [x] 3.1 Go: authority, validation, redaction, store failure, no roots, provider document shape
- [ ] 3.2 Web unit tests for the dialog and settings
- [ ] 3.3 Dev-server run: create Live TV from the dialog and see channels
