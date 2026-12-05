# Design: plugin surface template coverage (CORE-204)

## Decision

Beamfall owns and tests the templates; plugins only declare which template they use and bind typed
data, state and server-performed actions into named slots. A declaration cannot add client code,
CSS, network calls, focus rules or authorization logic. Unknown templates, slots and bindings fail
closed or render absent according to the host contract.

This is the surface analogue of the existing vocabulary firewall: shape belongs to Core, domain
labels and data belong to the plugin.

## Evidence and present boundary

The active repository inventory was taken from Core's composition root and the available Beamfall
plugin repositories. `cmd/beamfall/bundles.go` compiles seven first-party bundles: Film & TV,
Music, Podcasts, Photos, Audiobooks, Family Archive and Karaoke. Adult, Live TV and Requests are
active surface-bearing repositories but are not compiled by that composition root today.
Enrichment is an active provider library with no `Bundle()` and therefore no direct surface.

The current SDK boundary is narrow (`plugin-sdk/layout.go`):

- roles are only `browse` and `detail`; every bundle must have exactly one browse Layout;
- detail shapes are `item`, `container`, `ordered-children`, `person` and `collection`;
- Sections are `hero`, `shelf`, `grid`, `list`, `info`, `filter-bar` and
  `playback-affordances`;
- Sections bind one catalog `SourceSpec` plus limited filter, sort and playback controls;
- `ConfigFieldSpec`, `ActionSpec` and `ImporterSpec` exist beside Layouts, but Layouts cannot bind
  their forms, execution state or results.

Core's design system already calls for generic `Banner`, `InlineError`, `EmptyState`,
`ProgressRow`, `DryRunReview`, `DataTable` and status components, but they are not Layout Sections
or template slots (`docs/design-system.md`). The rendering ledger also records semantic drift:
mobile clients accept some Section kinds but render them as shelves, `playback-affordances` is in
the SDK vocabulary but absent from the documented six-kind renderer set, several clients hydrate
all Sections in one request, and artwork/offline behavior remains partial
(`docs/architecture/RENDERING-CONFORMANCE.md`). Adding more free-standing Section kinds would
multiply that drift; templates must instead ship with cross-client conformance fixtures.

## Coverage legend

- **L**: expressible by current LayoutSpec/Sections.
- **D**: declarative metadata exists, but the workflow surface is host-hardcoded and cannot be
  composed or bound by the plugin.
- **H**: a host/client-specific surface exists with plugin/domain special handling.
- **G**: capability exists or is planned, but no adequate portable surface contract exists.
- **—**: not applicable to the repository.

## Plugin × workflow coverage matrix

| Active repository | Browse / detail | Search / discovery | Setup / config / auth | Import / long job | Review / curation | Playback / session | Special evidence and missing portable surface |
|---|---|---|---|---|---|---|---|
| `plugin-filmtv` (compiled) | **L** browse plus season/movie/show detail | **D/H** searchable fields and scrapers; global search and Unmatched are host pages | **D** metadata language, provider login/key refs | **D/H** five importers; job UI is generic but unbound | **H** ambiguous matches go to the hardcoded Unmatched comparison flow | **D/H** resume, next-up, trailers, pre-play | Needs search results, candidate comparison, import progress/checkpoint, provider auth, family-scope setup and playback extras templates. `bundle.go`; `README.md`; `openspec/specs/browse-layout/spec.md`.
| `plugin-music` (compiled) | **L** browse plus album/artist detail | **D/H** searchable artist/album/composer; global search is host-owned | **G** scrobble account linking and status have no Layout binding | **D/G** four importers; external scrobble retry/dead-letter status is not composable | **G** doubtful MusicBrainz matches wait for manual review | **H** ordered album queue, radio, lyrics/now-playing are client features | Needs account-link, staged match review, import/job, retry-status, queue/now-playing and synchronized-text companion templates. `bundle.go`; `README.md`.
| `plugin-podcasts` (compiled) | **L** home only; show detail relies on generic fallback | **H** directory search/trending/categories are dedicated Core specs, not Bundle Layouts | **G** Podcast Index credentials, feed add/subscribe and auth failures | **D/H** OPML/Overcast/AntennaPod; large imports checkpoint/resume | **G** feed validation and duplicate/subscription review | **H** resumable episode playback, queue and subscription notification controls | Needs discovery/feed, subscription detail, credential/setup, resumable import, feed-health and queue templates. `bundle.go`; `directory.go`; `README.md`; `openspec/specs/podcast-discover/spec.md`.
| `plugin-photos` (compiled) | **L** all/albums/locations/on-this-day; album detail fallback | **D** searchable EXIF/place; no map, calendar or timeline declaration | **D/G** local defaults need none; Immich source setup is not a surface binding | **D/G** Immich import and EXIF extraction have no declared progress/results | **G** album order, metadata exceptions and privacy review | **H** slideshow is a dedicated web/client surface | Needs spatial/temporal browse, import/job, staged metadata/privacy review and slideshow-session templates. `bundle.go`; `README.md`; `openspec/specs/web-photo-slideshow/spec.md`.
| `plugin-audiobook` (compiled) | **L** rich home; author/narrator/series/genre details use fallback | **D** searchable metadata/people; no declared federated results surface | **D/G** Google key and source selection are outside Layout | **D/G** Audiobookshelf importer; document-to-audio generation needs a pipeline UI | **G** book grouping, chapter/voice preview and generated-output approval | **H/G** one logical timeline, chapters and resume; generation/editor unrepresented | Needs importer, generation pipeline, voice/options form, progress/checkpoint, sample/preview review, chapter/read-along and output-detail templates. `bundle.go`; `README.md`.
| `plugin-familyarchive` (compiled) | **L** events/trips/people/places/all; no declared detail Layouts | **D** searchable personal notes/sidecars | **G** privacy posture and source setup have no template | **G** scan/metadata work only appears in generic jobs | **G** manual people/place/event relations and privacy-sensitive corrections | **D** ordinary video/image playback | Needs timeline/map, relation editor, staged privacy/provenance review and scan-health templates. `bundle.go`; `README.md`.
| `plugin-karaoke` (compiled) | **L/H** bundle declares rails/grid/filter; web replaces this with a hardcoded Songbook pivot | **H** artist/song search and filters use karaoke-specific client strings/code | **D** no setup required | **G** sidecar parsing/generation lacks visible job/status binding | **G** companion integrity and lyric timing review | **H** party queue, singer rotation, stage, key/tempo, lyrics/pitch/scoring | Needs generic searchable catalog, shared queue/session, participant/rotation, timed-overlay companion, adjustment controls and session health templates. `bundle.go`; `README.md`; web `KaraokeSongbook` and party surfaces.
| `plugin-adult` (active, not compiled) | **L** browse only; performer/studio/movie details fall back | **D** entity/metadata search | **D** restricted-by-default and store suppression are policy, not Layout | **G** derived interactive assets need job/status | **G** sensitive metadata, counter correction and device-control review | **H/G** interactive sidecar control is sideload/Mac-specific | Needs policy-safe detail, counter/event correction, derived-asset job and typed device-companion templates without exposing restricted existence. `bundle.go`; `AGENTS.md`.
| `plugin-livetv` (active, not compiled) | **L** channel grid is only a placeholder | **G** channel/program search and current/upcoming discovery | **G** provider has playlist/guide URLs, headers, groups and tune limits, but Bundle declares no ConfigFields | **G** lineup/guide refresh progress and errors | **G** lineup mapping, guide mismatch and credential-safe diagnostics | **H/G** live tune lifecycle exists; no portable guide/now-next/player companion | Needs source-setup/auth, guide timeline, channel/program search, refresh job, mapping review, tuner/session and degraded-stream templates. `bundle.go`; `config.go`; `provider.go`; `README.md`.
| `plugin-requests` (active, not compiled) | **L** empty placeholder grid required by SDK | **G** remote catalog discovery is the workflow, not expressible as catalog Source | **G** Radarr/Sonarr endpoints, credentials and quality policy | **G** request lifecycle and fulfillment jobs | **G** request/approve/deny/change-quality audit workflow | **—** playback occurs after fulfillment | Needs discovery, form, approval inbox, status timeline, policy/config and integration-health templates. The README explicitly says no native request queue; `bundle.go` is intentionally minimal.
| `plugin-enrichment` (active provider, no Bundle) | **—** | **G** semantic/vector provider selection and batch result presentation if exposed by a parent | **G** provider capability/status contribution | **G** batch progress and per-item partial errors | **G** suggested labels/matches require staged accept/reject | **—** | Must contribute bounded child status/review slots to a parent plugin or Core surface; it must not create an independent library merely to obtain UI. `README.md`; `enrichment.go`; `image.go`.
| Emulator plugin (CORE-205, prospective) | **L/G** grid/list and item/container detail can represent a game catalog, platforms and collections; runtime facts need typed detail slots | **D** searchable title/platform/developer fields fit existing indexing, but the query/results surface is host-owned | **G** runtime, firmware and controller prerequisites need setup, provenance and compatibility checks | **G** scanning, artwork, firmware verification and save import need jobs and review | **G** controller mapping/assignment, save-state selection and firmware provenance need editable/reviewable typed data | **G** launch, interactive player, input routing, pause/save/load, session reconnect and diagnostics exceed playback affordances | Reuse `catalog`, `entity-detail`, `setup-flow`, `job`, `review-queue`, `health` and a generic `interactive-session`; do not add game/emulator-named Core slots. Required session slots: `launch`, `devices`, `input-mapping`, `checkpoints`, `controls`, `stream`, `connection-state`, `diagnostics`, `recovery`.

No inspected bundle declares `Actions`; only Film & TV declares `ConfigFields`. Importers are
declared by Film & TV, Music, Podcasts, Photos and Audiobooks, yet their wizard steps, progress,
checkpoints and result/error presentation cannot be connected from LayoutSpec. This is the clearest
cross-plugin proof that adding domain pages is the wrong abstraction.

## Workflow × current primitive gap matrix

| Workflow | Current primitive that helps | What cannot be expressed | Generic host template / typed slots |
|---|---|---|---|
| Catalog home and entity detail | browse/detail; hero/shelf/grid/list/info/filter | Multiple pivots, data-table density, per-template actions and state policy | `catalog`, `entity-detail`; `hero`, `toolbar`, `filters`, `primary`, `related`, `facts`, `actions` |
| Search and discovery | searchable fields; Source reads | Query input, scopes, suggestions, remote/local merging, facets, recent queries, pagination/error provenance | `search`; `query`, `scopes`, `suggestions`, `facets`, `results`, `result-status` |
| Setup/config/auth | ConfigFields, scraper AuthRef, permissions | Multi-step forms, secret handoff, connection test, OAuth/device-code/login state, dependency readiness | `setup-flow`; `steps`, `form`, `secret-request`, `connection-test`, `requirements`, `completion` |
| Import/migration | ImporterSpec | Source choice through result, upload/credential input, dry run, conflicts, checkpoint/resume, partial failure | `import-flow`; `source`, `input`, `preview`, `conflicts`, `progress`, `results`, `retry` |
| Long-running jobs | Core job records | Plugin-to-job association, live progress, checkpoint, cancel/retry, logs, partial/dead-letter outcomes | `job`; `summary`, `progress`, `current-item`, `events`, `failures`, `controls`, `result` |
| Staged review | Core Manager components exist | Candidate comparison, diff/provenance, bulk decisions, undo boundary as plugin declarations | `review-queue`; `queue`, `candidate-list`, `comparison`, `provenance`, `decision`, `batch-summary` |
| Requests/approval | ActionSpec fields | Inbox, policy explanation, approval/deny reason, state timeline and fulfillment result | `approval`; `inbox`, `request`, `policy`, `decision`, `timeline`, `result` |
| Live/time-based media | LiveSource seam | Program grid, now/next, date/channel axes, tuner availability, degraded stream state | `schedule`; `time-axis`, `groups`, `entries`, `now-marker`, `details`, `session-status` |
| Queue/session/party | Core queues and party eligibility | Participant roster, rotation, now/next, per-entry actions, shared session state | `session`; `now`, `queue`, `participants`, `controls`, `history`, `connection-state` |
| Interactive runtime | Player shell and server session primitives | Launch prerequisites, controller/device assignment, input mappings, save/checkpoint lifecycle, runtime reconnect and failure recovery | `interactive-session`; `launch`, `devices`, `input-mapping`, `checkpoints`, `controls`, `stream`, `connection-state`, `diagnostics`, `recovery` |
| Playback companion | playback-affordances; player chrome | Chapters/lyrics/transcript/interactive tracks, adjustments, secondary-device state, capability fallback | `playback-companion`; `timeline`, `text-track`, `chapters`, `adjustments`, `device`, `status` |
| Generation/conversion | Action inputs; jobs | Option selection, sample preview, staged outputs, resource estimates, resumable progress and publish | `generation`; `input`, `options`, `estimate`, `preview`, `progress`, `outputs`, `publish` |
| Health/diagnostics | Console plugin card/status conventions | Structured issues, remediation, credential-safe evidence, per-item failures and retry | `health`; `summary`, `issues`, `evidence`, `remediation`, `history` |
| Spatial/temporal collections | grid/list | Map/calendar/timeline viewport, clustering, range selection and privacy degradation | `spatial-temporal`; `viewport`, `range`, `groups`, `items`, `details`, `controls` |

## State contract

Every template declares one state family rather than letting plugins invent empty/error pages:

1. `loading` and `refreshing`, with non-focusable skeletons and stable geometry;
2. `ready`, including partial data and pagination;
3. `empty` (no data yet) and `no-results` (query/filter removed all visible data);
4. `setup-required`, `auth-required` and `permission-required`, without accepting secrets in the
   manifest or leaking inaccessible capability;
5. `offline`, `stale` and `degraded`, with last-good data only where the surface register permits;
6. `error`, `partial-error`, `cancelled` and `retryable`, using sanitized typed error codes;
7. `unauthorized`, `restricted` and `relocked`, reveal-safe and existence-hiding;
8. `complete`, including result, undo/restore boundary and durable audit reference.

Plugins provide localized labels and host-known remediation/action descriptors. Core decides which
state is truthful and which actions are authorized.

## Child extensions

A template MAY expose bounded contribution points: `tab`, `toolbar-action`, `filter`,
`status-panel`, `detail-panel` and `review-suggestion`. A child declares:

- parent capability and template/slot version ranges;
- a stable contribution ID and localized label;
- one typed data binding and zero or more server-performed Action descriptors;
- ordering hints within a host-owned bounded region;
- permissions, store sensitivity and visibility policy no weaker than the parent.

The host validates compatibility and budgets, deduplicates IDs, applies authorization/reveal
filtering before delivery and renders the contribution with its own components. Children cannot
nest contributions recursively, replace required parent slots, read another plugin's private data,
or introduce script/style/network execution. Inactive or incompatible children cost no queries,
hydration, storage or render work.

## Performance and conformance

Each template version ships one semantic fixture suite shared by web, Apple and Android renderers.
It covers focus/touch order, accessibility roles, Reduce Motion, text expansion, state transitions,
unknown-slot fallback and authorization/relock behavior. A renderer advertises supported template
and slot versions; Core selects the highest common version or a declared fallback, never a
half-rendered workflow.

Budgets are part of the template schema:

- bounded slots, rows, actions, facets and child contributions;
- structure-first, independently cancellable slot hydration with priority and pagination;
- virtualized long lists/timelines, stable item keys and no layout shift;
- no request for hidden, collapsed, unsupported or off-screen expensive slots;
- cache keys include template version, binding, profile visibility epoch and query parameters;
- stale-while-revalidate only for reveal-safe data, with explicit freshness;
- payload byte, query-count, first-focusable/first-content and frame-time gates;
- no activation or runtime cost for an installed but inactive plugin.

The existing rendering conformance gaps remain release blockers for template expansion: semantic
kind parity on mobile, independent Section hydration, artwork-slot fidelity and honest offline
fallback must be closed or explicitly carried into the new fixture ledger.

## Delivery order

1. Wire contract, capability negotiation, state family, fixtures and `catalog`/`entity-detail`
   compatibility adapters.
2. `setup-flow`, `import-flow`, `job`, `health` and `review-queue`; these unlock every plugin and
   remove the most Console/Manager hardcoding.
3. `search`, `session`, `interactive-session`, `playback-companion`, `schedule` and `approval`.
4. `generation`, `spatial-temporal` and bounded child contributions after the security and budget
   model has conformance coverage.
5. Migrate hardcoded plugin IDs/branches to declarations, then reject new domain-special client
   surfaces in review.

