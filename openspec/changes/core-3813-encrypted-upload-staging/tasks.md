## 1. Store

- [x] 1.1 Discard staged upload sessions for a Library when `SetLibraryBacking` turns it Encrypted.
- [x] 1.2 Treat a session whose Library is Encrypted as not found on every access, removing its files.
- [x] 1.3 Repeat the discard in the periodic upload sweep and surface removal errors.

## 2. Tests

- [x] 2.1 An interrupted upload's plaintext marker is gone from the data dir after encryption, and
      later status, append and create stage nothing.
- [x] 2.2 Restaged plaintext for an Encrypted Library is removed by the sweep and by a refused commit.
