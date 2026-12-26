package store

// schemaFreezeCatalogMigrations is the ADR-0011/FREEZE-4 catalog marker.
//
// The catalog is append-only after freeze: existing migration SQL is never
// rewritten, new schema lands as the next embedded migration, and entity-query
// hot-path changes require benchmark evidence before this marker moves.
//
// Reservation audit, compacted from the former monolithic schema_freeze.go:
//   - 0057-0067 added recoverable Entity trash, sidecars, private subscription
//     auth references, push/extension state, Marker provenance/suppression,
//     decode state, encrypted-library attributes, and scrobble state.
//   - 0068-0079 narrowed skip kinds; added Profile ownership, playback
//     renditions, Beam handoff, import provenance, stream metadata, backup
//     policy, tags, navigation overrides, Collections, and Marker trash.
//   - 0080-0090 added Integration Worker state/signing, Stations, Offline
//     Packs, access visibility/requests/grants, feed GUID scheme, device
//     distribution class, node-host registry, and last-seen indexing.
//   - 0091-0098 added Offline Pack invariants, Beam reveal class, import and
//     unmatched provenance, field provenance/search policy, stream
//     dispositions, photo search support, encrypted relation indexes, and
//     Channels.
//   - 0099 added the `ad` Marker kind, internal flavor, and never-served
//     segment_detection evidence.
//   - 0100 added subtitle_choice_record.
//   - 0101 added subtitle_offset_nudge.
//   - 0102 added unmatched_suppression.
//   - 0103 added Offline Pack grant protocol bindings (ADR-0157/0208).
//   - 0106 added compat_decision_invalidation — durable refusal tombstones so a
//     restart cannot revive a pre-binding Stream Token — and 0107 added its
//     staged-promotion table making invalidation batches atomic across process
//     death (HANDSHAKE-0063-COMPAT-DECISION-DURABILITY-1 / ADR-0063; each rode
//     its own `make bench` gate at landing). Ordinals 0104/0105 in older prose
//     refer to these tables' pre-renumber names.
//   - 0108 adds immutable detection_run receipts, the append-only catalog
//     lifecycle ledger, candidate boundary/served evidence, and nullable
//     originating-run links on segment_detection and detected Marker rows
//     (PODAD-2-PROVENANCE-1 / ADR-0179 §2 / ADR-0193 Decisions 3/5). The tables
//     are off the entity-query hot path and keyed by Media/method or exact model
//     identity.
//   - 0109 adds the closed device_surface binding used to fail native-client
//     compatibility decisions closed.
//   - 0110 adds the integration Session kind, nullable device binding for that
//     kind, immutable integration scope set, and per-Profile opt-in.
//   - 0111 adds Circle membership, owner-created shadow-principal mappings,
//     disposable session cache, and durable revoke-notice obligations
//     .
//   - 0112 adds device_build_binding, the exact device-to-native-build
//     mapping ADR-0063 provenance requires (COMPAT-ENROLLMENT-BUILD-MAPPING-1).
//     It is read once per native compatibility handshake by primary key and
//     written once at enrollment, off every entity-query path.
//   - 0113 adds media_metadata_provenance, one row per identified Media item
//     naming the plugin scraper that supplied its metadata (CORE-1126). It is
//     keyed by Media ID, read only by the media(id) detail read, and off the
//     entity-query hot path.
//   - 0114 adds playback_keyframes, the disposable per-file keyframe index the
//     audio-copy HLS rung builds its playlist from (CORE-0021). It is read by
//     primary key once per audio-copy session start and written once per file
//     generation, off every entity-query path.
//   - 0115 rebuilds offline_pack_item without its catalog-only media foreign
//     key so a pack can hold Encrypted Library Media (CORE-1742); a trigger
//     keeps the catalog Media delete cascade. Same columns and index, off
//     every entity-query path.
//   - 0116 adds offline_pack_build, the pending row for an Offline Pack whose
//     background build has not sealed yet (CORE-1743). It is keyed by pack ID,
//     read only by the offlinePacks list and retry paths, written a few times
//     per build, and off every entity-query path.
//   - 0117 adds profile.remote_max_bitrate, the per-Profile remote playback
//     bitrate cap (CORE-1717). It is a defaulted scalar column read with the
//     Profile row at playback decision time; it adds no index and touches no
//     entity-query table.
//   - 0118 adds the gapless columns (sample rate, encoder delay, end padding,
//     decoded length) to media_file_stream (CORE-1626). They ride the
//     existing fingerprint-keyed inventory read once per playback decision;
//     no index and no entity-query table changes.
//   - 0119 adds media_metadata_provenance.candidate_id, the provider candidate
//     a per-item refresh re-runs, and media_sort_title, one row per Media item
//     with an admin-set sort title (CORE-1715). The sort-title table is read
//     once per catalog-plane library browse, by library, and is empty unless an
//     admin set a sort title; neither touches an entity-query path.
//   - 0120 adds api_token.access, the cli/diagnostics/agent tier that bounds
//     the Console fields a token runs (CORE-2095). It is read once per
//     token-authenticated request by the existing token-hash lookup; no index
//     and no entity-query table changes.
//   - 0121 adds library.show_on_home, the per-Library Home surfacing policy
//     (CORE-2360). It is read with the other Library columns and, for Home
//     shelf requests only, by one scan of the small library table; no index
//     and no entity-query table changes.
//   - 0122 adds profile.sort_order, the manager-chosen picker order
//     (CORE-2477), and the profile_picture table holding each Profile's
//     normalized picture (CORE-1240). Both are read only by the small
//     Profile list and the picture route; no index and no entity-query
//     table changes.
//   - 0123 adds media_field_provenance.parser_owned, which marks the fields a
//     rescan parse refreshes (CORE-2554). It is read per Media by the scan
//     write and once per Library scan by a media(library_id) lookup with a
//     provenance primary-key probe; no index and no entity-query table
//     changes.
//   - 0124 adds media_insert_seq and Media insert/delete triggers (CORE-2583)
//     for durable post-scan catch-up cursors. The sequence is read only by
//     scan watermarks and catch-up paging, off the entity-query hot path.
//
// `make bench` passed on 2026-08-11 for the 0108 bump; the worst measured
// query was search/fts/revealed at 30.875084 ms against a 60 ms budget (P95
// across the full bench suite). The original transcript was lost before landing;
// these are the numbers reported at landing time.
//
// The latency bench (`make bench`'s TestEntityQueryLatencyBudget) passed on
// 2026-11-13 for the 0112 bump; the worst measured query was search/fts/revealed
// at 27.728167 ms against a 60 ms budget. The host load average was 60-90 and
// single queries crossed their budgets on both this tree and its base d658ad5b
// in other runs, so the bench was compared base against head back to back.
//
// The same bench passed on 2026-11-13 for the 0113 bump; the worst measured
// query was search/fts/revealed at 50.56275 ms against a 60 ms budget, on a
// loaded shared host. 0113 adds no index or column on any benched table: the
// provenance table is read only by the media(id) detail read.
// CORE-2380 adds 0125_source_end_observation, keyed by file fingerprint and
// generation. It is consulted by playback and the in-progress shelf only.
// `GOWORK=off make bench` passed on 2026-11-18 for this bump: worst P95 was
// search/fts/revealed at 39.970167 ms against 60 ms; performance-scale passed.
// CORE-2675 adds 0126_integration_auth_attempt so integration Session
// issuance and throttle settlement share a transaction, off the entity-query hot path.
// CORE-2725 adds 0127_compat_integration_key, read by digest on compatibility
// requests and listed in the Console only, off the entity-query hot path.
// CORE-2884 adds 0128_entity_enrichment, keyed by entity and read only by the
// background enrichment job, off the entity-query hot path.
// CORE-2955 adds 0129_subscription_feed_health for polling and Console reads.
// CORE-2953 adds 0130_subscription_catalogue_health for download policy, the feed catalogue and scan binding.
// CORE-3152 adds 0131_entity_relation_writer, a nullable entity_relation
// column with no index: entity queries never select or filter on it, and only
// the identify cleanup reads it, by target Media through the existing
// to_media index.
// CORE-3128 adds 0132_media_operator_ordinal, keyed by Media ID and read off the entity-query hot path.
// CORE-3131 adds 0133_media_relation_operator_lock, with relation locks and catalog-local recovery history.
// CORE-3016 adds 0134_offline_pack_item_parts, keying offline pack items by
// Media Part; read only by offline pack builds and grants, off the
// entity-query hot path.
// CORE-2968 adds 0135_subscription_seen_feed_position for Subscription
// retention ranking and audit recovery, off the entity-query hot path.
// CORE-3310 adds 0136_player_profile_binding for durable Device player bindings
// and Player Profile walk-up policy, off the entity-query hot path.
// CORE-3311 adds 0137_player_controllers for Player Profile controller lists
// and display last-seen tracking, off the entity-query hot path.
// CORE-3313 adds 0138_reveal_generation on auth_session for restricted streams.
// Home customization adds 0139_home_config for per-Profile and template Home layouts.
// CORE-0706 adds 0140_subscription_entry_collision, the durable review queue
// for a feed GUID offered for a second file, off the entity-query hot path.
// CORE-0706 adds 0141_identification_revision, the immutable per-Media
// identification revisions and idempotency receipts, written by identification
// commits and read by their replay check, off the entity-query hot path.
// CORE-0706 adds 0142_artwork_action, the pending post-commit artwork actions
// written by identification commits and drained by the artwork worker and its
// restart replay, off the entity-query hot path.
// CORE-3618 adds 0143_profile_owner_and_fixed_session: immutable per-Profile
// owner_id, retired_profile_id table, and auth_session.profile_fixed with
// immutability triggers, off the entity-query hot path.
// CORE-3647 adds 0144_multipart_duration for the precise grouped Media runtime.
// CORE-3652 adds 0145_library_download_root, the roots Subscriptions downloaded
// into, read by Library on the direct byte route's open, off the entity-query
// hot path.
// CORE-3667 adds 0146 subscription notification preferences, inbox batch size
// and a receipt ledger scoped to the catalogue write path.
// CORE-2654 adds 0147 to cover the per-device auth session lookup.
// CORE-3736 adds 0148 for single-use Offline Pack ciphertext download grants.
// CORE-3736 adds 0149 to bind download grants to frozen Parts and member
// Libraries and scope relock invalidation, off the entity-query hot path.
// CORE-3736 adds 0150 to revoke outstanding grants on Library restriction,
// off the entity-query hot path.
// CORE-2965 adds 0151_media_document, the chapters and transcript documents
// feed items link, written by the subscription poller and read by the lyrics
// read, off the entity-query hot path.
// CORE-2965 adds 0152_media_document_publication to retry legacy document
// rows whose derived data may be missing, off the entity-query hot path.
// CORE-2965 adds 0153_marker_source_identity for feed chapter overrides,
// off the entity-query hot path.
// CORE-2794 adds 0154_artwork_action_owner to bind pending artwork actions to
// the Library that queued them, off the entity-query hot path.
// CORE-3748 adds 0155_activity_outbox, audit rows committed with an artwork
// pick and appended to the events log from there, off the entity-query hot
// path.
// CORE-3772 adds 0156_live_source: the media.live flag, the live_lineup window,
// live_source rows holding opaque locators and rolling schedule_slot rows.
// CORE-3773 adds 0157_live_refresh, one guide refresh outcome row per live
// Library read by Library health, off the entity-query hot path.
// CORE-2992 adds 0158_collection_owner_cover, the private owner Profile and
// chosen cover of a static Collection, read only by Collection reads and the
// collection Source, off the entity-query hot path.
// Catalog 0159 adds the partial index for the entity-card year existence check.
// Catalog 0160 adds the live Library, Entity kind and title prefix index.
// CORE-245 adds 0161_live_source_identity, a singleton public server scope,
// keyed aliases and a bounded rotation cursor. Both are off query hot paths.
// Catalog 0162 adds keyset-order indexes for bounded Live Source lineup and
// guide pages; no stored row shape changes.
// Catalog 0163 adds plugin_worker_state for generic Integration Worker state
// persistence, off catalog entity/media hot paths.
// CORE-3876 adds 0164_player_spec_overrides, Profile overrides per (profile,
// plugin, spec) and one Library playback override row, read once per Player
// Spec resolution by primary key, off the entity-query hot path. It copies a
// set legacy Profile skip interval into the video-stage override.
// CORE-3878 adds 0165_copy_peak_facts, measured copy-video HLS peak evidence
// keyed by content fingerprint, read by playback decisions and written by a
// background scan, off the entity-query hot path.
// CORE-3620 adds 0166_offline_pack_owner_generation: owner ID and client key on
// pack and build rows, and one pack generation row per owner, read only by the
// Offline Pack create, seal and list paths, off the entity-query hot path.
// CORE-3137 adds 0167_media_file_part_pin, the media_file.part_pinned flag an
// operator Part edit sets so a rescan keeps the combined or reordered Parts.
// CORE-2988 adds 0168_collection_share, read shares of a private Collection to
// Profiles and shared screens, read only by Collection visibility checks.
// CORE-2991 adds 0169_media_orientation_override, one optional row per rotated
// photo read by primary key while deriving artwork, off the entity-query hot path.
// CORE-0087 adds 0170_backup_upload_session, the resumable camera-backup
// upload cursor read only by the v1 backup upload routes and the sweep, off
// the entity-query hot path.
// CORE-3511 adds 0171_identification_erasure_artwork_retry: a revision's actor
// may be cleared by a Profile erasure, and artwork actions carry retry columns
// read through a partial due index by the artwork worker only.
// CORE-4184 adds 0174_governor_kind_state, one row per background job kind
// with its governor slot, waiting and yield state, read once at startup and
// rewritten by the governor on change, off the entity-query hot path.
// CORE-4044 adds 0175_api_token_expiry, an expiry column on admin API tokens
// that VerifyAPIToken enforces.
// CORE-4203 adds 0176_media_file_part_role, the media_file.part_role column
// (empty or 'motion') and a partial unique index allowing one live motion Part per
// Version, read with the file rows already fetched, off the entity-query hot path.
// CORE-4190 adds 0177_home_layout_document: Home layout documents, their
// revisions and lock records, keyed by (scope, scope ID) and read only by the
// Home layout resolver and editor, off the entity-query hot path.
// CORE-2984 adds 0178_media_field_date_covering_index, replacing the
// media_field_date (field, value_ms) index with (field, value_ms, media_id) so
// a date-field browse pages in date order from the index alone; benchmarked by
// BenchmarkLibraryBrowseDateHistogram100k.
// CORE-1178 adds 0179_profile_theme: per-Profile theme documents and the
// owner's single-row server default theme, read by the theme API only, off
// the entity-query hot path.
// CORE-1205 adds 0180_identify_request: the per-Media identification requests
// a scan leaves for its Library's identify job, read and deleted by that job
// only, off the entity-query hot path.
// CORE-2964 adds 0181_subscription_seed_folder: one row per folder the
// seed-from-folder job evaluated (accepted, pending review or skipped), read
// by that job and its review list only, off the entity-query hot path.
// CORE-0410 adds 0184_media_file_stream_sar_field_order, two defaulted text
// columns on media_file_stream read with the existing fingerprint-keyed stream
// inventory once per playback decision; no index, off the entity-query hot path.
// CORE-0701 adds 0185_media_file_stat_identity: three defaulted integer
// columns on media_file (device, inode, ctime) and a partial (device, inode)
// index, read by the scan's per-file fast-path lookup and its moved-file
// relink only, off the entity-query hot path.
// CORE-4256 adds 0186_item_reports, Profile problem reports on Media and their
// admin comments, read only by the report surfaces, off the entity-query hot
// path.
// CORE-4257 adds 0187_notification_preferences, a per-Profile kind × delivery
// matrix read when a notification is created, and the watchlist arrival
// container and seen tables written by a background pass. A partial index and
// a media delete trigger cover watchlist-arrival rows only; neither table is
// read on the entity-query hot path.
// CORE-0619 adds 0189_library_min_file_size, one defaulted integer column on
// library read with the Library list and once per scan; no index.
// CORE-2775 adds 0190_media_file_copy: one row per further path holding a
// file's bytes, keyed by path with a fingerprint index, read by the scan's
// import and missing pass and by folder browse, off the entity-query hot path.
// CORE-4299 adds 0191_media_file_copy_sidecar: sidecar tracks discovered beside
// a copy path in media_file_copy, keyed by (path, rel_path), read by copy
// sidecar reads and promotion only, off the entity-query hot path.
// CORE-3814 adds 0192_media_operator_ordinal_parent, the parent row key of a
// manual ordinal, read with the ordinal by Media ID off the entity-query hot
// path.
// CORE-3671 adds 0193_subscription_share_links, two defaulted link columns on
// subscription and subscription_entry read by mediaShareLinks by Media ID, off
// the entity-query hot path.
// CORE-3122 adds 0194_smart_collection_trash, a nullable smart_collection
// column with no index: Smart Collection list and by-ID reads filter on it
// beside their existing library and primary-key lookups, off the entity-query
// hot path.
// CORE-3103 adds 0195_media_file_sidecar_managed, a defaulted owner column on
// media_file_sidecar_caption read with the sidecar list by content fingerprint,
// off the entity-query hot path.
// 0196_media_document_lyrics widens media_document.kind CHECK to permit
// 'lyrics' rows for cached online lyrics lookups, off the entity-query hot path.
// CORE-4642 adds 0197_origin_library for per-library node authorization,
// outside entity queries. The ADR-0011 latency and scale benchmarks passed.
// CORE-5034 adds 0198_library_watch_history, one defaulted integer column on
// library read with the Library list and by one primary-key lookup per playback
// report, off the entity-query hot path.
// CORE-5153 adds 0199_library_follow_external_symlinks, one defaulted integer
// column on library read with the Library list and once per scan; no index.
// CORE-5170 adds device messaging metadata and per-device retry work.
// CORE-5170 adds 0201, an isolated notification-service grant table.
// CORE-5068 adds 0202_device_oidc_subject_key on device for OIDC unlink
// revocation, off the entity-query hot path.
// CORE-5068 adds 0203_integration_session_hash, verified by session primary
// key only during compatibility authentication, outside entity queries.
// CORE-5068 adds 0204_revoke_unattributed_oidc_devices, a one-time data
// revocation with no schema or query change.
// ADR-0258 adds 0205_file_management: library_file_policy, op_batch_path_item,
// and two defaulted tag-writeback tracking columns on media_file, all off the
// entity-query hot path.
// CORE-5053 adds 0206_offline_pack_lease_meter on download grants only,
// outside entity queries.
// CORE-5048 adds 0207_media_fts_update_when, adding WHEN old.title <> new.title
// to the media_fts_update trigger so unchanged title updates skip FTS5 rewrites.
const schemaFreezeCatalogMigrations = 198
