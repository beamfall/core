# Tasks

- [x] Store: `managed_library_id` on sidecar caption rows (catalog 0194, encrypted 0040), plane-aware reads, managed add/remove/list, rescan keeps managed rows.
- [x] mediahttp: managed store (write, seal, read, remove, reconcile, rewrap, purge), download fallback, serve through the ingest boundary, removal route with audit, hash withheld for Encrypted search.
- [x] Jobs: offset prune resolves managed rows inside the store.
- [x] App and graph: store root wiring, unseal reconcile, DEK rewrap, Library purge.
- [x] Server: `POST /api/media/subtitle-remove` registration and access class.
- [ ] Web: remove action and `subtitle.remove` activity label.
- [ ] Orphan sweep after Media deletion; plain-to-Encrypted move of managed members; backups.
