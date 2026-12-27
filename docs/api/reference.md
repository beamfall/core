# Beamfall Developer API — reference

Version 1.4.0 · OpenAPI 3.1.0 · generated from `docs/api/openapi.json` by `script/gen-api-docs.sh` — do not edit by hand.

The Beamfall `/v1/` stable developer contract (ADR-0040). Every endpoint under `/v1/` is part of the stability promise: no breaking changes within this major version; a breaking change requires a new prefix (`/v2/`) with a minimum two-release deprecation window. Each operation lists the credentials it accepts in `x-credentials`. Automation operations accept a scoped developer API key (`Authorization: Bearer bfk_...`) carrying the single scope the operation declares in `x-required-scope`. Client operations accept an enrolled device Session (the `X-Beamfall-Session`, `X-Beamfall-Device` and `X-Beamfall-Device-Secret` headers together), which acts as that Session's Profile with its reveal state. The catalog reads accept either. Adding an operation, a response field or an optional request field is a minor version change, and clients must ignore response fields they do not know. All catalog and session reads are Reveal-filtered and Profile-bound to the key's binding (ADR-0004): a Profile-bound key never sees content or sessions outside its Profile, and restricted content it cannot Reveal never appears. The wire entity is `Media`; this surface is domain-agnostic (no plugin/domain vocabulary).

Server: `/` — The Beamfall home server origin.

## Authentication

**notificationService** (http, bearer, format `bfn_<64 lowercase hexadecimal digits>`): Generate 32 random bytes locally with a cryptographically secure generator. Prefix their lowercase hexadecimal encoding with bfn_ and retain the bearer in a secret store. Use HTTPS. The credential can request access and, after approval, send one event type to one destination. It grants no read, playback or administration access.

**scopedKey** (http, bearer, format `bfk_<id>_<secret>`): A scoped developer API key (ADR-0040 §2.2), minted by a server operator from the Console with a chosen scope subset and an optional Profile binding. Presented as `Authorization: Bearer bfk_...`. An admin API token carries no API scopes and is rejected by every `/v1/` endpoint.

**uploadGrant** (apiKey, header `X-Beamfall-Upload-Grant`): A short-lived backup upload grant (CORE-4186), returned as `uploadGrant.token` by createBackupUpload and getBackupUpload. It authorizes only putBackupUploadChunk and finalizeBackupUpload for the one upload session it was minted for, expires at `uploadGrant.expiresAt` (at most 15 minutes, never after the session), dies when the session is finalized or cancelled or its minting key is revoked, and is refused on every other route. Upload routes never answer with a redirect, so a client must not follow one and must not send its scoped key with chunk or finalize requests.

**deviceSession** (apiKey, header `X-Beamfall-Session`): The enrolled device Session ID, obtained by pairing the device. All three device headers are required together; an integration Session or an admin API token is not a device Session.

**deviceID** (apiKey, header `X-Beamfall-Device`): The paired device ID. All three device headers are required together; an integration Session or an admin API token is not a device Session.

**deviceSecret** (apiKey, header `X-Beamfall-Device-Secret`): The paired device secret. All three device headers are required together; an integration Session or an admin API token is not a device Session.

## Endpoints

### GET `/v1/libraries`

List the Libraries visible to the key.

Accepted credentials: `scopedKey`, `deviceSession`

Required scope: `read-catalog`

Accepts a scoped key with the `read-catalog` scope or an enrolled device Session. Reveal-filtered and Profile-bound: a Profile-bound key sees only its Profile's granted Libraries, and a restricted Library it has not Revealed never appears.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `cursor` | query | string | no | Opaque cursor returned as nextCursor by the previous page. |
| `limit` | query | integer | no | Maximum number of Libraries to return. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The visible Libraries. | object {`libraries`: array of [Library](#library), `nextCursor`: string} |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |

### GET `/v1/libraries/{libraryID}/media`

List the Media in one Library.

Accepted credentials: `scopedKey`, `deviceSession`

Required scope: `read-catalog`

Accepts a scoped key with the `read-catalog` scope or an enrolled device Session. Reveal-filtered: a Library outside the key's grants (or restricted and unrevealed) yields an empty list, never an error.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |
| `cursor` | query | string | no | Opaque cursor returned as nextCursor by the previous page. |
| `limit` | query | integer | no | Maximum number of Media items to return. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The Media in the Library, Reveal-filtered. | object {`media`: array of [MediaSummary](#mediasummary), `nextCursor`: string} |
| 400 | libraryID missing. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |

### GET `/v1/media`

Find the Media carrying an external identifier.

Accepted credentials: `scopedKey`, `deviceSession`

Required scope: `read-catalog`

Accepts a scoped key with the `read-catalog` scope or an enrolled device Session. Answers whether an item another system knows by `scheme`/`value` is in the library. Reveal-filtered: Media the caller cannot see are dropped, so an empty list never says whether hidden Media carry the identifier. An identifier normally names one Media; duplicate imports can share one until a dedupe pass resolves them.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `scheme` | query | string | yes | Identifier scheme, as plugins attach it. |
| `value` | query | string | yes | Identifier value within the scheme. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The visible Media carrying the identifier; empty when none do. | object {`media`: array of [MediaDetail](#mediadetail)} |
| 400 | scheme or value missing, or scheme malformed. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |

### GET `/v1/lookup/path`

Find the Media owning a file at a server path.

Accepted credentials: `scopedKey`, `deviceSession`

Required scope: `read-catalog`

Accepts a scoped key with the `read-catalog` scope or an enrolled device Session. Library Automation Contract (see library-automation.md). Answers which Media owns a file an automation tool wrote to an absolute path on the server. Only files still present match: a file the scanner marked missing does not. Reveal-filtered: Media the caller cannot see are dropped, so an empty list never says whether hidden Media own the file. A path normally names one Media; duplicate imports can share one until a dedupe pass resolves them.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `path` | query | string | yes | Absolute file path as the server sees it; it is cleaned before matching. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The visible Media owning a present file at the path; empty when none do. | object {`media`: array of [MediaDetail](#mediadetail)} |
| 400 | path missing or not absolute. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |

### GET `/v1/availability`

Report whether an item, or how much of it, is in the library.

Accepted credentials: `scopedKey`, `deviceSession`

Required scope: `read-catalog`

Accepts a scoped key with the `read-catalog` scope or an enrolled device Session. Library Automation Contract (see library-automation.md). Send exactly one of `scheme` with `value`, or `mediaID`. An identifier matches the Media carrying it and the Media whose metadata match a plugin scraper made under that scheme, so an identifier for a container counts its member Media. `known` counts matched Media in Libraries the caller can see, trashed Media included; `present` counts the untrashed ones. `status` is `unavailable` when `present` is 0, `available` when `present` equals `known`, and `partial` otherwise. Purged Media and Media the caller cannot see count in neither, so the answer never says whether hidden Media exist. `known` counts Media the library has imported, not members it has never seen.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `scheme` | query | string | no | Identifier scheme, as plugins attach it. Sent with value. |
| `value` | query | string | no | Identifier value within the scheme. Sent with scheme. |
| `mediaID` | query | string | no | One Media, instead of an identifier. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The availability answer. | object {`status`: string (`available`, `partial`, `unavailable`), `known`: integer, `present`: integer, `media`: array of [MediaSummary](#mediasummary)} |
| 400 | Neither or both query forms, scheme without value or value without scheme, or scheme malformed. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |

### GET `/v1/media/{mediaID}`

Read one Media's detail.

Accepted credentials: `scopedKey`, `deviceSession`

Required scope: `read-catalog`

Accepts a scoped key with the `read-catalog` scope or an enrolled device Session. Reveal-filtered: a hidden or unknown id both resolve to 404, so the read is never an existence oracle for Media the key cannot see.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `mediaID` | path | string | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The Media detail. | [MediaDetail](#mediadetail) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Media not found or not visible. | [Error](#error) |

### POST `/v1/media/{mediaID}/playback-info`

Start playback: get streams for a capability profile.

Accepted credentials: `deviceSession`

Accepts an enrolled device Session only. Runs the playback decision for the declared capability profile as the Session's Profile and returns stream URLs, stream tokens and their expiries, renditions, caption tracks and the resume position. Hidden and unknown Media both answer 404.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `mediaID` | path | string | yes |  |

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `capabilityProfile` | [CapabilityProfile](#capabilityprofile) | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The playback decision. | [PlaybackInfo](#playbackinfo) |
| 400 | Invalid JSON or an invalid field value. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Media not found or not visible. | [Error](#error) |
| 503 | The operation is not available on this server. | [Error](#error) |

### PUT `/v1/media/{mediaID}/progress`

Report the playback position.

Accepted credentials: `deviceSession`

Accepts an enrolled device Session only. Records the position for the Session's Profile with the server's resume policy for the Media, and marks the Media watched when playback finishes or passes the watched threshold. Hidden and unknown Media both answer 404 and nothing is written.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `mediaID` | path | string | yes |  |

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `positionSeconds` | integer | yes |  |
| `durationSeconds` | integer | no | Omit or send 0 to use the Media's duration. |
| `finished` | boolean | no | True when playback reached the end. |
| `eventTimeMS` | integer | no | The client clock, in Unix milliseconds, when it observed the position. The server keeps the latest report by this time. |
| `playbackID` | string | no | The client's random ID for this play, new each time the player starts the Media and kept across pauses, seeks and reloads. Play history groups a play's reports by it. At most 64 characters, checked as sent: an ID with leading or trailing whitespace is refused. |
| `grantID` | string | no | Server-issued playback grant identifier returned by playback-info for player-display attribution. |
| `sequence` | integer | no | Non-negative per-grant report sequence number used to deduplicate retried reports. |
| `paused` | boolean | no | Whether the player was paused when it observed the position. Omitted reads as playing. |
| `playedMS` | integer | no | How long, in milliseconds, the client has actually played under this playbackID so far, counting only while media plays: not paused, seeking or buffering. Play history credits its growth, so a delayed or repeated report credits exactly the time it covers. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The stored position and watched state. | [Progress](#progress) |
| 400 | Invalid JSON or an invalid field value. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Media not found or not visible. | [Error](#error) |
| 503 | The operation is not available on this server. | [Error](#error) |

### GET `/v1/sessions`

List active playback sessions.

Accepted credentials: `scopedKey`

Required scope: `read-sessions`

Requires the `read-sessions` scope. A Profile-bound key sees only its own Profile's sessions; an admin-scoped key (no Profile binding) sees all. Media-identifying fields are omitted for sessions playing Media the key cannot currently Reveal.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `cursor` | query | string | no | Opaque cursor returned as nextCursor by the previous page. |
| `limit` | query | integer | no | Maximum number of active sessions to return. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The active sessions. | object {`sessions`: array of [Session](#session), `nextCursor`: string} |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |

### POST `/v1/playback-control`

Issue a transport command to an active playback session.

Accepted credentials: `scopedKey`

Required scope: `playback-control`

Requires the `playback-control` scope. Publishes one argument-free transport command (`pause`, `resume`, `stop`, `skip-media`, `skip-track`, `mute`, `unmute`; a skip moves to the next item) to the target session's event channel. Verbs that need arguments (`seek`, `set-volume`, track selection, `play-media`, `display-message`, `join-group`, `leave-group`, a previous-direction skip) are available through GraphQL `controlSession` and answer 400 here; success means the command was authorized and published, not that the target device has applied it. A Profile-bound key can control only its own Profile's reveal-visible active sessions. An admin-scoped key (no Profile binding) can control reveal-visible active sessions across Profiles, matching ADR-0040's operator-created all-session automation key model. Missing, cross-Profile, inactive, and reveal-hidden targets all resolve to 404.

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `sessionID` | string | yes |  |
| `command` | string (`pause`, `resume`, `stop`, `skip-media`, `skip-track`, `mute`, `unmute`) | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 202 | The transport command was accepted for delivery. | [PlaybackControlResponse](#playbackcontrolresponse) |
| 400 | sessionID missing, command missing or outside the closed transport vocabulary, or invalid JSON. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Session not found, not active, outside the key's Profile binding, or not reveal-visible. | [Error](#error) |

### POST `/v1/notification-services`

Request notification publishing access.

Accepted credentials: `notificationService`

Use a fresh notificationService bearer for each application. A successful response does not confirm recipient existence. Give the returned ID to the administrator through a trusted channel and verify it before approval. Pending requests expire in 24 hours. An approval lasts 90 days unless revoked earlier. Omit deviceID for the whole Profile. Signup is limited to five attempts per minute per source and 64 per hour per server.

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `name` | string | yes | Unverified service name, up to 80 UTF-8 bytes. |
| `profileID` | string | yes |  |
| `deviceID` | string | no |  |
| `eventType` | string | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 202 | Pending application ID for manual verification. | object {`id`: string} |
| 400 | Invalid application. | — |
| 401 | Missing or malformed credential. | — |
| 403 | Wrong credential kind or unprotected remote transport. | — |
| 413 | Body exceeds 16 KiB. | — |
| 429 | Application quota reached or bearer already in use. | — |
| 503 | Service unavailable. | — |

### POST `/v1/notifications`

Publish a notification to the approved destination.

Accepted credentials: `notificationService`

Present the approved notificationService bearer and exact registered event type. Delivery follows recipient preferences. Only informational events are accepted. Reuse the same idempotency key and unchanged content on retries. Limit of 60 new items per service in 60 seconds and 240 attempts per source per minute. A successful response records acceptance, not push delivery or a read receipt.

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `title` | string | yes | Up to 160 UTF-8 bytes. |
| `body` | string | no | Up to 2048 UTF-8 bytes. |
| `eventType` | string | yes |  |
| `idempotencyKey` | string | yes |  |
| `ttlSeconds` | integer | no | Limited by the remaining lifetime of the service grant. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 202 | Inbox item ID, also returned for an identical retry. | object {`id`: string} |
| 400 | Invalid request, idempotency conflict or unavailable destination. | — |
| 401 | Missing or malformed credential. | — |
| 403 | Inactive, absent or mismatched grant or unprotected remote transport. | — |
| 413 | Body exceeds 16 KiB. | — |
| 429 | Publish quota reached. | — |
| 503 | Service unavailable. | — |

### POST `/v1/scans`

Trigger a library scan/import.

Accepted credentials: `scopedKey`

Required scope: `ingest`

Requires the `ingest` scope. Enqueues a durable scan job for a Library the key can see; an empty root scans the Library's persisted roots. A Library outside the key's grants is reported as 404 (never an existence oracle).

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `libraryID` | string | yes | The Library to scan. Must be visible to the key. |
| `root` | string | no | Optional root path. Empty scans the Library's persisted roots. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 202 | The scan job(s) were enqueued. | object {`jobIDs`: array of string} |
| 400 | libraryID missing, the Library has no roots, or more than 200 roots require selecting one root. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Unknown or invisible Library. | [Error](#error) |
| 500 | A scan job could not be enqueued. Jobs queued for earlier roots before the failure stay queued and are listed in `jobIDs` (possibly empty). | object {`error`: string, `jobIDs`: array of string} |

### GET `/v1/backups/{libraryID}/status`

Read backup ingest status for one Library.

Accepted credentials: `scopedKey`

Required scope: `backup`

Requires the `backup` scope and a Profile-bound key. Returns the caller Profile's pause/quota state for the target Library; paused state is explicit so a client can surface that backup is stopped instead of silently dropping uploads.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | Backup ingest status. | [BackupStatus](#backupstatus) |
| 400 | libraryID missing. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 500 | Backup status could not be read due to an internal failure. | [Error](#error) |

### POST `/v1/backups/{libraryID}/uploads`

Create or resume a resumable camera-backup upload session.

Accepted credentials: `scopedKey`

Required scope: `backup`

Requires the `backup` scope and a Profile-bound key; the session belongs to the caller Profile and target Library. The JSON body declares the whole asset's lowercase hex `sha256`, `size` in bytes (at most 64 GiB) and `contentType`. Creating the same (Library, Profile, sha256, size) again returns the existing session with its committed `offset`, so a client that lost the upload ID can resume. When the asset is already backed up the session is returned `complete` and `deduplicated` with its `mediaID`. Quota and disk headroom are reserved for open sessions; a Profile may hold at most 32 open sessions. Sessions expire 24 hours after their last accepted chunk.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `sha256` | string | yes |  |
| `size` | integer | yes |  |
| `contentType` | string | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 201 | A new upload session was opened. | [BackupUploadSession](#backupuploadsession) |
| 200 | An existing session for the same asset was returned, or the asset is already backed up. | [BackupUploadSession](#backupuploadsession) |
| 400 | Invalid sha256, size, contentType, or a Library that is not a Photo Backup Library. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 413 | The declared size exceeds the backup upload size limit. | [Error](#error) |
| 423 | Backup ingest is paused and must be surfaced to the user. | [BackupMediaResponse](#backupmediaresponse) |
| 429 | The Profile already holds the maximum number of open upload sessions. | [Error](#error) |
| 500 | The upload session could not be served due to an internal failure. | [Error](#error) |
| 503 | Backup encryption is not configured on this server. | [Error](#error) |
| 507 | Quota or disk-headroom guard refused the upload. | [Error](#error) |

### GET `/v1/backups/{libraryID}/uploads/{uploadID}`

Read the committed offset of a backup upload session.

Accepted credentials: `scopedKey`

Required scope: `backup`

Requires the `backup` scope and a Profile-bound key; the session belongs to the caller Profile and target Library. Returns the session with its committed `offset` and, while it still takes bytes, a fresh `uploadGrant` for its chunk PUTs and finalize; the `Upload-Offset` and `Upload-Length` headers carry the same values, so HEAD resumes without a body. Responses are `Cache-Control: no-store`.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |
| `uploadID` | path | string | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | Upload session state. | [BackupUploadSession](#backupuploadsession) |
| 400 | libraryID or uploadID malformed. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Upload session unknown, expired, cancelled, or owned by another Profile. | [Error](#error) |
| 500 | The upload session could not be served due to an internal failure. | [Error](#error) |

### PUT `/v1/backups/{libraryID}/uploads/{uploadID}`

Append one chunk to a backup upload session.

Accepted credentials: `uploadGrant`

Required scope: `backup`

Authorized by the session's upload grant in `X-Beamfall-Upload-Grant`, not by the scoped key: the grant is minted by createBackupUpload or getBackupUpload with a Profile-bound `backup` key, works only for this upload session, and expires. The route never redirects. The body is raw bytes (at most 64 MiB). Position it with `Content-Range: bytes first-last/total` (total may be `*`) or with `Upload-Offset` plus `Content-Length`. `Upload-Chunk-SHA256` must carry the lowercase hex SHA-256 of the chunk; the chunk is hashed, fsynced and only then committed. A chunk must start at the committed offset; resending an already committed range with the same hash is accepted unchanged. On 409 the response headers carry the committed offset to resume from.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |
| `uploadID` | path | string | yes |  |
| `Upload-Chunk-SHA256` | header | string | yes |  |
| `Content-Range` | header | string | no |  |
| `Upload-Offset` | header | integer | no |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The chunk was committed; offset is the new committed offset. | [BackupUploadSession](#backupuploadsession) |
| 400 | Missing or malformed range, offset or chunk hash, a chunk that does not match Upload-Chunk-SHA256, or a total that differs from the session size. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Upload session unknown, expired, cancelled, or owned by another Profile. | [Error](#error) |
| 409 | The chunk does not start at the committed offset, or it conflicts with bytes already committed; Upload-Offset carries the offset to resume from. | [Error](#error) |
| 411 | Content-Length is required when Content-Range is absent. | [Error](#error) |
| 413 | The chunk exceeds 64 MiB or runs past the declared size. | [Error](#error) |
| 500 | The upload session could not be served due to an internal failure. | [Error](#error) |

### DELETE `/v1/backups/{libraryID}/uploads/{uploadID}`

Cancel a backup upload session.

Accepted credentials: `scopedKey`

Required scope: `backup`

Requires the `backup` scope and a Profile-bound key; the session belongs to the caller Profile and target Library. Discards the session and its staged bytes and releases its quota reservation. Media from an already finalized session is not deleted.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |
| `uploadID` | path | string | yes |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 204 | The session was cancelled. | — |
| 400 | libraryID or uploadID malformed. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Upload session unknown, expired, cancelled, or owned by another Profile. | [Error](#error) |
| 500 | The upload session could not be served due to an internal failure. | [Error](#error) |

### POST `/v1/backups/{libraryID}/uploads/{uploadID}/finalize`

Finalize a backup upload session into Media.

Accepted credentials: `uploadGrant`

Required scope: `backup`

Authorized by the session's upload grant in `X-Beamfall-Upload-Grant`, not by the scoped key: the grant works only for this upload session, expires, and stops working once the session is finalized. The route never redirects. All declared bytes must be committed. The server rejects hostile image headers for image uploads, verifies the whole-asset SHA-256 against the declared `sha256`, encrypts the bytes before durable storage and registers Media through the target Library catalog plane, then discards the staged bytes. A digest mismatch or hostile image discards the session. Finalizing a complete session again returns it unchanged.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `libraryID` | path | string | yes |  |
| `uploadID` | path | string | yes |  |

**Request body** (`application/json`)

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `title` | string | no |  |
| `fileName` | string | no |  |
| `class` | string (`video`, `audio`, `image`) | no |  |
| `container` | string | no |  |
| `codec` | string | no |  |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The asset was verified, encrypted and registered as Media. | [BackupUploadSession](#backupuploadsession) |
| 400 | Invalid finalize body or hostile image bytes. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 404 | Upload session unknown, expired, cancelled, or owned by another Profile. | [Error](#error) |
| 409 | The session is missing bytes; Upload-Offset carries the committed offset. | [Error](#error) |
| 422 | The uploaded bytes do not match the declared sha256; the session was discarded. | [Error](#error) |
| 423 | Backup ingest is paused and must be surfaced to the user. | [BackupMediaResponse](#backupmediaresponse) |
| 500 | The upload session could not be served due to an internal failure. | [Error](#error) |
| 503 | Backup encryption is not configured on this server. | [Error](#error) |
| 507 | Quota or disk-headroom guard refused the upload. | [Error](#error) |

### POST `/v1/backups/media`

Upload one profile-owned backup Media blob.

Accepted credentials: `scopedKey`

Required scope: `backup`

Requires the `backup` scope and a Profile-bound key. The request is multipart/form-data with `libraryID`, optional `title`, `class`, `container`, `codec`, `pairingKey`, `partRole`, and a `file` part. A Live Photo's still (empty `partRole`) and motion clip (`partRole` `motion`) uploaded with one `pairingKey` join one Media whichever arrives first; the response names that Media for both halves, and a half whose partner never arrives stays its own Media. The server applies quota and disk-headroom checks, rejects hostile image headers for image uploads, encrypts the uploaded bytes before durable storage, and registers Media through the target Library catalog plane.

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 201 | The upload was encrypted, deduplicated by content fingerprint, and registered as Media. | [BackupMediaResponse](#backupmediaresponse) |
| 400 | Invalid multipart request, missing fields, hostile image bytes, or rejected backup policy. | [Error](#error) |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 423 | Backup ingest is paused and must be surfaced to the user. | [BackupMediaResponse](#backupmediaresponse) |
| 500 | Backup ingest failed due to an internal storage failure. | [Error](#error) |
| 507 | Quota or disk-headroom guard refused the upload. | [Error](#error) |

### GET `/v1/events`

Subscribe to the server-sent event stream.

Accepted credentials: `scopedKey`

Required scope: `events-subscribe`

Requires the `events-subscribe` scope. A long-lived `text/event-stream` of Reveal-filtered server events (playback, library, and — for admin-scoped keys — Profile lifecycle). Event payloads carry only identifiers and state; a restricted-Media event never reaches a key that cannot Reveal it. This is an alias of the pre-existing `/api/events` route on the stable prefix; both resolve through the same `events-subscribe` gate. Reconnect with the standard `Last-Event-ID` header or the `?after=` query cursor.

**Parameters**

| Name | In | Type | Required | Description |
| --- | --- | --- | --- | --- |
| `after` | query | integer | no | Resume cursor: deliver only events after this sequence number. |

**Responses**

| Status | Description | Body |
| --- | --- | --- |
| 200 | The SSE stream. | — |
| 401 | No valid credential was presented. | [Error](#error) |
| 403 | The credential is not accepted: a scoped key without the required scope, or a credential kind the operation does not list in `x-credentials`. | [Error](#error) |
| 429 | Too many open event streams for this session. | [Error](#error) |
| 500 | The response writer cannot stream (streaming unsupported). | [Error](#error) |
| 503 | The event stream is unavailable (the event source is not wired) or the server is shutting down. | [Error](#error) |

## Schemas

### Library

A Reveal-filtered Library visible to the key's Profile binding.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `id` | string | yes |  |
| `title` | string | yes |  |
| `restricted` | boolean | yes | True for a restricted Library (only present when the key has Revealed it). |

### MediaSummary

A Media item in a library feed. Generic, plugin-agnostic fields only.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `id` | string | yes |  |
| `title` | string | yes |  |
| `summary` | string | no |  |

### MediaDetail

Full detail for one Media row, Reveal-filtered. A hidden or unknown id resolves to 404 (never an existence oracle).

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `id` | string | yes |  |
| `libraryID` | string | yes |  |
| `title` | string | yes |  |
| `summary` | string | no |  |
| `year` | integer | no |  |
| `durationSeconds` | integer | no |  |
| `externalIDs` | array of [ExternalID](#externalid) | no | Identifiers other systems use for this Media, attached by plugins during import or hydration. Omitted when there are none. |

### ExternalID

One identifier another system uses for a Media. The scheme vocabulary is open: core names no scheme; plugins and integrations agree on them.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `scheme` | string | yes |  |
| `value` | string | yes |  |

### Session

One active playback session. Media-identifying fields (mediaID/title/libraryID) are omitted when the key cannot currently see that Media under its Reveal filter.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `sessionID` | string | yes |  |
| `profileID` | string | yes |  |
| `deviceName` | string | no |  |
| `mediaID` | string | no |  |
| `title` | string | no |  |
| `libraryID` | string | no |  |
| `transcoding` | boolean | yes |  |
| `positionSeconds` | integer | no |  |
| `durationSeconds` | integer | no |  |

### PlaybackControlRequest

A closed-vocabulary transport command for one active playback session. Target and Media visibility failures all resolve to 404 to avoid session/Profile/restricted-Media oracles.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `sessionID` | string | yes |  |
| `command` | string (`pause`, `resume`, `stop`, `skip-media`, `skip-track`, `mute`, `unmute`) | yes |  |

### PlaybackControlResponse

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `sessionID` | string | yes |  |
| `command` | string (`pause`, `resume`, `stop`, `skip-media`, `skip-track`, `mute`, `unmute`) | yes |  |

### ScanRequest

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `libraryID` | string | yes | The Library to scan. Must be visible to the key. |
| `root` | string | no | Optional root path. Empty scans the Library's persisted roots. |

### BackupStatus

Profile-bound backup ingest status for one Library. Paused is explicit so clients never silently drop uploads.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `libraryID` | string | yes |  |
| `paused` | boolean | yes |  |
| `quotaBytes` | integer | yes |  |

### BackupUploadCreateRequest

Declares one whole asset for a resumable backup upload.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `sha256` | string | yes |  |
| `size` | integer | yes |  |
| `contentType` | string | yes |  |

### BackupUploadFinalizeRequest

Optional catalog metadata applied when a backup upload is finalized.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `title` | string | no |  |
| `fileName` | string | no |  |
| `class` | string (`video`, `audio`, `image`) | no |  |
| `container` | string | no |  |
| `codec` | string | no |  |

### BackupUploadSession

State of one resumable backup upload session.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `uploadID` | string | yes |  |
| `libraryID` | string | yes |  |
| `sha256` | string | yes |  |
| `size` | integer | yes |  |
| `contentType` | string | yes |  |
| `offset` | integer | yes | Bytes committed so far; the next chunk starts here. |
| `complete` | boolean | yes |  |
| `deduplicated` | boolean | yes |  |
| `mediaID` | string | no |  |
| `expiresAt` | string | yes |  |
| `maxChunkBytes` | integer | yes |  |
| `uploadGrant` | [BackupUploadGrant](#backupuploadgrant) | no |  |

### BackupUploadGrant

A short-lived credential for this one upload session's chunk PUTs and finalize, sent as the `X-Beamfall-Upload-Grant` header. Returned by createBackupUpload and getBackupUpload for a session that still takes bytes; absent once the session is complete. Mint a fresh grant with getBackupUpload when it expires.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `token` | string | yes | The grant secret. Treat it like a password: never log it. |
| `expiresAt` | string | yes | When the grant stops working: at most 15 minutes after issue and never after the session's expiresAt. |

### BackupMediaResponse

Result of a profile-owned backup upload registered as Media.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `mediaID` | string | no |  |
| `libraryID` | string | yes |  |
| `fingerprint` | string | no |  |
| `paused` | boolean | no |  |

### CapabilityProfile

What the client can play. The server picks direct play or transcode from it.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `client` | string | yes | A short client identifier, used for logging and device quirks. |
| `containers` | array of string | yes |  |
| `directCodecs` | array of string | yes |  |
| `videoCodecs` | array of [VideoCodecCapability](#videocodeccapability) | no |  |
| `audioCodecs` | array of [AudioCodecCapability](#audiocodeccapability) | no |  |
| `hdrFormats` | array of string | no |  |
| `subtitleFormats` | array of string | no |  |

### VideoCodecCapability

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `codec` | string | yes |  |
| `profiles` | array of string | no |  |
| `maxHeight` | integer | no |  |
| `maxBitrate` | integer | no |  |
| `maxLevel` | integer | no |  |

### AudioCodecCapability

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `codec` | string | yes |  |
| `maxChannels` | integer | no |  |

### PlaybackInfoRequest

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `capabilityProfile` | [CapabilityProfile](#capabilityprofile) | yes |  |

### PlaybackInfo

The playback decision for one Media and capability profile.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `mediaID` | string | yes |  |
| `decision` | string | yes | How the server will deliver the Media, for example direct play or transcode. |
| `reason` | string | no |  |
| `streamTokenRequired` | boolean | yes |  |
| `streams` | array of [PlaybackStream](#playbackstream) | yes |  |
| `durationSeconds` | integer | yes |  |
| `positionSeconds` | integer | no | The resume position for the device Session's Profile. |
| `captionTracks` | array of [CaptionTrack](#captiontrack) | no |  |
| `grantID` | string | no | Server-issued playback grant identifier for player-display reporting. |

### PlaybackStream

One playable stream. The `url` carries its own stream token, so the client fetches it without other credentials until `expiresAt` (RFC 3339). `token` is that token on its own.

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `id` | string | yes |  |
| `kind` | string | yes |  |
| `url` | string | no |  |
| `token` | string | no |  |
| `expiresAt` | string | no |  |
| `renditions` | array of [Rendition](#rendition) | no |  |

### Rendition

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `id` | string | yes |  |
| `height` | integer | no |  |
| `bandwidth` | integer | yes |  |

### CaptionTrack

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `id` | string | yes |  |
| `url` | string | no |  |
| `format` | string | yes |  |
| `streamIndex` | integer | no | Index of the subtitle stream muxed in the media. Absent for sidecar files. A muxed text stream can also have a url to fetch it converted. |
| `language` | string | no |  |
| `forced` | boolean | no |  |
| `sdh` | boolean | no |  |

### ProgressRequest

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `positionSeconds` | integer | yes |  |
| `durationSeconds` | integer | no | Omit or send 0 to use the Media's duration. |
| `finished` | boolean | no | True when playback reached the end. |
| `eventTimeMS` | integer | no | The client clock, in Unix milliseconds, when it observed the position. The server keeps the latest report by this time. |
| `playbackID` | string | no | The client's random ID for this play, new each time the player starts the Media and kept across pauses, seeks and reloads. Play history groups a play's reports by it. At most 64 characters, checked as sent: an ID with leading or trailing whitespace is refused. |
| `grantID` | string | no | Server-issued playback grant identifier returned by playback-info for player-display attribution. |
| `sequence` | integer | no | Non-negative per-grant report sequence number used to deduplicate retried reports. |
| `paused` | boolean | no | Whether the player was paused when it observed the position. Omitted reads as playing. |
| `playedMS` | integer | no | How long, in milliseconds, the client has actually played under this playbackID so far, counting only while media plays: not paused, seeking or buffering. Play history credits its growth, so a delayed or repeated report credits exactly the time it covers. |

### Progress

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `mediaID` | string | yes |  |
| `positionSeconds` | integer | yes |  |
| `watched` | boolean | yes |  |

### Error

| Field | Type | Required | Description |
| --- | --- | --- | --- |
| `error` | string | yes |  |
