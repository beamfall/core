## 1. Store

- [x] 1.1 `MediaIDsByFilePath` reads the Media owning a present file at a path on every readable plane
- [x] 1.2 `MediaIDsByMetadataCandidate` reads the Media whose metadata match came from given scrapers with a candidate
- [x] 1.3 `VisibleMediaTrashState` classifies ids the filter's Libraries admit as present or trashed
- [x] 1.4 Tests for each read, trash and purge included

## 2. /v1

- [x] 2.1 `GET /v1/lookup/path` (`lookupMediaByPath`), visibility-filtered, at most 20 results
- [x] 2.2 `GET /v1/availability` (`getAvailability`), counts and status, at most 50 Media
- [x] 2.3 Scraper provider schemes factored out of the compatibility interop builder and wired to `/v1`
- [x] 2.4 Tests: scope, credentials, bad queries, hidden versus absent, trash and purge

## 3. Contract and docs

- [x] 3.1 Golden corpus in `internal/conformance/testdata/library-automation/`
- [x] 3.2 OpenAPI, generated reference and LLM docs, list bounds in the route contract
- [x] 3.3 `docs/api/library-automation.md` profile page with changelog, linked from the API docs
- [x] 3.4 Regenerate wire goldens; publish client-core-wire (3.35.0, once for the stack) and repoint the core registry
