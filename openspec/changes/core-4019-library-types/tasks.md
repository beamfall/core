## 1. Read

- [x] 1.1 `libraryTypes` read with synthesised fallback, suppression and store-host filtering

## 2. Create

- [x] 2.1 `createLibrary` accepts `libraryType` and `setup`, validated before anything is stored
- [x] 2.2 Provider setup writes live-source secrets; values never echoed
- [x] 2.3 Feed setup follows each address and reports refused ones by index
- [x] 2.4 Feed library with no folder gets a server-managed folder (CORE-4017)
- [x] 2.5 Optional plugin `LibrarySetupValidator` / `LibrarySetupApplier` found by type assertion on
  compiled hooks; refusals sanitized, applier gets non-secret input, partial refusal keeps the Library
- [x] 2.6 Test: a secret setup value never appears in a read response or a log

## 3. Contract

- [x] 3.1 Schema, API docs and contract registry minor bump
- [ ] 3.2 Archive after landing
