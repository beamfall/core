## 1. Plane-owned refresh cursor

- [x] 1.1 Add `LibraryJobCursor` / `SetLibraryJobCursor` (`internal/store/identification_refresh_cursor.go`) with plane, plaintext and sealed tests
- [x] 1.2 Route the `library-metadata-refresh` cursor through the plane for Encrypted Libraries (`internal/identify/refresh_job.go`) with no-leak, crash-replay and plaintext tests

## 2. Gate and archive

- [ ] 2.1 `make gate`
- [ ] 2.2 Archive the change
