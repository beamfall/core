## ADDED Requirements

### Requirement: Live Source tune stays host-owned

For a visible file-less live Media, Core SHALL resolve the opaque source locator only after applying
the authenticated session's playback Library filter, resolve the origin through the active provider
bound to that Library, and return only a server-owned `TargetMediaProxy` stream. Core SHALL NOT put
the provider or plugin identifier, locator, origin URL, origin header value or credential in a wire
payload, Stream Token, client-facing error or log.

#### Scenario: Authorized tune

- **WHEN** an authenticated viewer requests playback for a visible, unlocked Live Source whose
  active provider resolves a valid origin
- **THEN** playback returns `/api/media/proxy/<opaque-token>` and fetching it streams the origin
  through Core without exposing origin metadata

#### Scenario: Hidden or locked source

- **WHEN** a session cannot see the Live Source's Library or its managed-profile ceiling locks the
  source for playback
- **THEN** Core neither calls the provider nor opens an origin and answers indistinguishably from an
  unavailable Media

#### Scenario: Unknown source

- **WHEN** the stored locator is no longer recognized, its provider is inactive, or its provider
  returns an invalid origin
- **THEN** Core returns the provider-neutral live-stream-unavailable decision without disclosing the
  provider response

### Requirement: Live tune authority is preflighted

An Attached node SHALL refuse Stream-Token authority before invoking a provider or creating a live
registration. If later playback decision or token publication fails, Core SHALL generation-safely
remove the registration created for that unpublished decision.

#### Scenario: Attached node requests a tune

- **WHEN** an Attached node receives a Live Source playback request
- **THEN** it refuses before calling a provider or retaining an origin

#### Scenario: Token publication fails

- **WHEN** origin registration succeeds but playback decision or token publication then fails
- **THEN** Core removes only the registration generation created for that unpublished decision

### Requirement: Live proxy registrations are ephemeral and bounded

Core SHALL keep a live origin and its header values only in memory for the active registration,
SHALL NOT tee or archive live bytes, and SHALL enforce the Live Source's non-zero concurrent-tune
limit before opening another origin stream. Secret-bearing registrations SHALL expire with their
one-hour Stream Token, use a hard in-memory entry cap with idle eviction, and be generation-safely
removed by a scheduled expiry without follow-up activity or after an expired active tune completes.

#### Scenario: Tune limit reached

- **WHEN** the Live Source has reached its non-zero concurrent-tune limit
- **THEN** another proxy request is refused before Core opens the origin

#### Scenario: Session revoked

- **WHEN** a session is revoked after it received a live proxy token
- **THEN** the next proxy request fails authentication before Core opens the origin

#### Scenario: Unused registration expires

- **WHEN** no client fetches a registered live origin before its Stream Token expires
- **THEN** scheduled generation-safe cleanup removes its origin and headers without later activity

### Requirement: Live origin inputs are bounded

Registration data SHALL obey the SDK live origin limits: an absolute HTTP(S) URL without user info,
at most 16 validated headers, a 16 KiB aggregate header ceiling and the stored 1024-byte locator
limit. Request cancellation SHALL reach provider resolution and origin fetch.

#### Scenario: SSRF target

- **WHEN** a provider resolves a live origin to a loopback, private, link-local or otherwise refused
  address
- **THEN** the shared origin egress gate refuses it and no origin bytes reach the client

#### Scenario: Origin header bounds exceeded

- **WHEN** a provider supplies too many, oversized, invalid or reserved origin headers
- **THEN** Core refuses registration with no header value exposed

### Requirement: Live proxy refuses playlist documents

Live proxy delivery SHALL refuse document and playlist MIME types, including HLS, M3U, PLS, ASX
and SMIL aliases. Core SHALL incrementally sniff a bounded prefix, accept as soon as a decisive
binary byte arrives, and refuse playlist signatures, a leading origin URL or any finite all-text
body even when an origin claims an audio/video MIME.

#### Scenario: Playlist disguised as media

- **WHEN** an origin returns a playlist MIME, signature, URL, XML playlist or finite text body
- **THEN** Core returns a provider-neutral failure before any origin byte reaches the client

### Requirement: Complete runtime gates feature advertisement

Core SHALL advertise `live-read-v1` only when the production composition wires normalized lineup
and bounded schedule reads, playback-filtered locator resolution, active-provider origin resolution,
non-archival authenticated proxy delivery, tune limits and origin revocation/cancellation behavior.
#### Scenario: Runtime is incomplete

- **WHEN** any structural runtime prerequisite or the named end-to-end proof is absent
- **THEN** `/health.features` omits `live-read-v1`

#### Scenario: Runtime is complete

- **WHEN** all runtime prerequisites and the named end-to-end proof are present and passing
- **THEN** `/health.features` includes `live-read-v1` without admitting a provider bundle or
  weakening any store-client acquisition filter

### Requirement: Activation proof demonstrates non-disclosure

`TestLiveReadV1EndToEndProxiesOrigin` SHALL exercise the production route. It SHALL prove provider
and plugin identity, locator, origin URL and credentials are absent from health, read, playback and
proxy wires and logs; resolved origin data and live bytes are absent from persisted data. The
normalized opaque locator remains server-only in its existing catalog row.

#### Scenario: Production proof runs

- **WHEN** the named activation test tunes and fetches a normalized Live Source
- **THEN** it proves proxy delivery and every required wire, log and persistence non-disclosure
