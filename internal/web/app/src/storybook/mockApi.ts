import type { LiveSource } from "@/lib/graphql/live";
import type { PartyEntry, PartySession, PartyStage } from "@/lib/graphql/party";
import type {
  ClientPref,
  ConsoleConfigInfo,
  DeviceInfo,
  EntityInfo,
  FolderEntryInfo,
  GenericMediaInfo,
  HostMetricsInfo,
  ItemStateInfo,
  LibraryHealthInfo,
  LibraryInfo,
  LiveSessionInfo,
  MuteInfo,
  PlayerDisplayInfo,
  PluginCatalogResultInfo,
  PluginSummary,
  PluginSurfaceActionResponse,
  PluginSurfaceDescriptor,
  PluginSurfaceQueryResponse,
  SourceItem,
  UnmatchedItemInfo,
} from "@/lib/graphql/types";
import {
  buildConsoleConfig,
  buildHostMetrics,
  buildPluginCatalog,
  buildPluginSurfaceQuery,
  buildStoryLetterIndex,
  buildStoryLiveSchedule,
  buildStoryLiveSources,
  buildStoryPartySession,
  buildStoryPartyStage,
  STORY_ADMIN_PROFILES,
  STORY_ALBUMS,
  STORY_BACKUP_HISTORY,
  STORY_BACKUP_KEY_STATUS,
  STORY_BACKUP_STATUS,
  STORY_CLIENT_PREFS,
  STORY_COLLECTIONS,
  STORY_DEVICES,
  STORY_EPISODES,
  STORY_FILMS,
  STORY_FIX_MATCH_CANDIDATES,
  STORY_FIX_MATCH_CURRENT,
  STORY_FIX_MATCH_SOURCES,
  STORY_INITIAL_ITEM_STATES,
  STORY_KARAOKE_FACETS,
  STORY_KARAOKE_RANGES,
  STORY_KARAOKE_SONGS,
  STORY_LIBRARIES,
  STORY_LIBRARIES_DEGRADED,
  STORY_LIBRARY_HEALTH,
  STORY_LIBRARY_HEALTH_DEGRADED,
  STORY_LIVE_SESSIONS,
  STORY_MANIFEST,
  STORY_MARKERS,
  STORY_MEDIA_DETAILS,
  STORY_MEDIA_FIELDS,
  STORY_MEDIA_FILES,
  STORY_MY_SESSIONS,
  STORY_PEOPLE,
  STORY_PHOTO_MEDIA_DETAILS,
  STORY_PHOTO_MEDIA_FIELDS,
  STORY_PLAYER_DISPLAYS,
  STORY_PLUGIN_DIAGNOSTICS,
  STORY_PLUGIN_REGISTRIES,
  STORY_PLUGIN_SURFACES,
  STORY_PLUGINS_LIST,
  STORY_PROFILES,
  STORY_REMOTE_ACCESS,
  STORY_SESSION,
  STORY_SLIDESHOW_PHOTOS,
  STORY_STAGE_WEBM_DATA_URI,
  STORY_SUBSCRIPTIONS,
  STORY_TRACKS,
  STORY_UNMATCHED_ITEMS,
} from "./fixtures";

export type StoryDataState = "populated" | "loading" | "empty" | "error" | "degraded";

export interface StoryMockStore {
  state: StoryDataState;
  films: SourceItem[];
  episodes: SourceItem[];
  tracks: SourceItem[];
  karaokeSongs: SourceItem[];
  photos: SourceItem[];
  entities: Record<string, EntityInfo>;
  mediaDetails: Record<string, GenericMediaInfo>;
  itemStates: Record<string, ItemStateInfo>;
  libraries: LibraryInfo[];
  plugins: PluginSummary[];
  libraryHealth: LibraryHealthInfo[];
  hostMetrics: HostMetricsInfo;
  liveSessions: LiveSessionInfo[];
  liveSources: LiveSource[];
  devices: DeviceInfo[];
  playerDisplays: PlayerDisplayInfo[];
  partySession: PartySession | null;
  partyStage: PartyStage | null;
  consoleConfig: ConsoleConfigInfo;
  pluginCatalog: PluginCatalogResultInfo;
  unmatchedItems: UnmatchedItemInfo[];
  clientPrefs: ClientPref[];
  mutes: MuteInfo[];
  musicQueue: SourceItem[];
  pluginSurfaces: PluginSurfaceDescriptor[];
  pluginSurfaceData: Record<string, PluginSurfaceQueryResponse>;
  folderTreeFiles: FolderEntryInfo[];
  renameBatches: Record<string, { path: string; name: string }[]>;
}

const STORY_RENAME_FILES: FolderEntryInfo[] = [
  {
    name: "the.meridian.protocol.2026.1080p.bluray.[x265].mkv",
    path: "/media/cinema/the.meridian.protocol.2026.1080p.bluray.[x265].mkv",
    kind: "file",
    size: 4_820_000_000,
    modifiedAt: "2026-12-10T18:00:00Z",
  },
  {
    name: "northern_array_s02e01_web-dl.mkv",
    path: "/media/cinema/northern_array_s02e01_web-dl.mkv",
    kind: "file",
    size: 1_940_000_000,
    modifiedAt: "2026-12-11T14:20:00Z",
  },
  {
    name: "northern_array_s02e02_web-dl.[hdr10].mkv",
    path: "/media/cinema/northern_array_s02e02_web-dl.[hdr10].mkv",
    kind: "file",
    size: 2_150_000_000,
    modifiedAt: "2026-12-11T14:25:00Z",
  },
  {
    name: "solstice.drift.2026.2160p.remux.[atmos].mkv",
    path: "/media/cinema/solstice.drift.2026.2160p.remux.[atmos].mkv",
    kind: "file",
    size: 14_200_000_000,
    modifiedAt: "2026-12-12T09:10:00Z",
  },
  {
    name: "01_tape_loops_for_late_trains_[flac].flac",
    path: "/media/cinema/01_tape_loops_for_late_trains_[flac].flac",
    kind: "file",
    size: 42_500_000,
    modifiedAt: "2026-12-12T16:45:00Z",
  },
  {
    name: "02.coastal.relay.master.[24bit].flac",
    path: "/media/cinema/02.coastal.relay.master.[24bit].flac",
    kind: "file",
    size: 58_100_000,
    modifiedAt: "2026-12-12T16:46:00Z",
  },
  {
    name: "arctic_relay_raw_transfer_1080p.mp4",
    path: "/media/cinema/arctic_relay_raw_transfer_1080p.mp4",
    kind: "file",
    size: 3_110_000_000,
    modifiedAt: "2026-12-13T11:30:00Z",
  },
  {
    name: "meridian.protocol.behind.the.scenes.[extras].mkv",
    path: "/media/cinema/meridian.protocol.behind.the.scenes.[extras].mkv",
    kind: "file",
    size: 1_180_000_000,
    modifiedAt: "2026-12-14T08:05:00Z",
  },
];

export interface StoryMockHandlerContext {
  state: StoryDataState;
  store: StoryMockStore;
  url: string;
  method: string;
  query?: string;
  operationName?: string;
  variables: Record<string, unknown>;
  body: unknown;
}

export type StoryMockHandler = (
  ctx: StoryMockHandlerContext,
) => Response | unknown | Promise<Response | unknown> | undefined;

export interface CreateStoryMockFetchOptions {
  dataState?: StoryDataState;
  mockHandlers?: Record<string, StoryMockHandler>;
  baseFetch?: typeof fetch;
}

function clone<T>(value: T): T {
  if (typeof structuredClone === "function") {
    return structuredClone(value);
  }
  return JSON.parse(JSON.stringify(value)) as T;
}

function stripArtworkForDegraded(items: SourceItem[]): SourceItem[] {
  return items.map((item, idx) =>
    idx % 2 === 1
      ? {
          ...item,
          artwork: undefined,
          artworkSlots: undefined,
        }
      : item,
  );
}

/** Build an isolated in-memory mutable store for one story mount. */
export function createStoryMockStore(state: StoryDataState): StoryMockStore {
  const degraded = state === "degraded";
  const empty = state === "empty";

  const films = empty
    ? []
    : degraded
      ? stripArtworkForDegraded(clone(STORY_FILMS))
      : clone(STORY_FILMS);
  const episodes = empty ? [] : clone(STORY_EPISODES);
  const tracks = empty
    ? []
    : degraded
      ? stripArtworkForDegraded(clone(STORY_TRACKS))
      : clone(STORY_TRACKS);

  const entities: Record<string, EntityInfo> = clone({
    ...STORY_PEOPLE,
    ...STORY_ALBUMS,
    ...STORY_COLLECTIONS,
  });

  const pluginSurfaces = empty
    ? []
    : clone(STORY_PLUGIN_SURFACES).map((surface) =>
        degraded ? { ...surface, healthy: false } : surface,
      );

  const pluginSurfaceData: Record<string, PluginSurfaceQueryResponse> = {};
  for (const surface of STORY_PLUGIN_SURFACES) {
    const key = `${surface.pluginID}:${surface.surfaceID}`;
    const response = buildPluginSurfaceQuery(surface.pluginID, surface.surfaceID, degraded);
    pluginSurfaceData[key] = empty ? { ...response, items: [] } : response;
  }

  const partySession = empty ? null : buildStoryPartySession();
  const partyStage = empty ? null : buildStoryPartyStage(Date.now(), partySession);

  return {
    state,
    films,
    episodes,
    tracks,
    karaokeSongs: empty ? [] : clone(STORY_KARAOKE_SONGS),
    photos: empty ? [] : clone(STORY_SLIDESHOW_PHOTOS),
    entities,
    mediaDetails: clone({ ...STORY_MEDIA_DETAILS, ...STORY_PHOTO_MEDIA_DETAILS }),
    itemStates: clone(STORY_INITIAL_ITEM_STATES),
    libraries: empty ? [] : clone(degraded ? STORY_LIBRARIES_DEGRADED : STORY_LIBRARIES),
    plugins: empty ? [] : clone(STORY_PLUGINS_LIST),
    libraryHealth: empty
      ? []
      : clone(degraded ? STORY_LIBRARY_HEALTH_DEGRADED : STORY_LIBRARY_HEALTH),
    hostMetrics: empty ? { intervalSeconds: 60, samples: [] } : buildHostMetrics(degraded),
    liveSessions: empty ? [] : clone(STORY_LIVE_SESSIONS),
    liveSources: empty ? [] : buildStoryLiveSources(),
    devices: empty ? [] : clone(STORY_DEVICES),
    playerDisplays: empty ? [] : clone(STORY_PLAYER_DISPLAYS),
    partySession,
    partyStage,
    consoleConfig: buildConsoleConfig(degraded),
    pluginCatalog: empty
      ? { stale: false, offlineMode: false, entries: [] }
      : buildPluginCatalog(degraded),
    unmatchedItems: empty ? [] : clone(STORY_UNMATCHED_ITEMS),
    clientPrefs: clone(STORY_CLIENT_PREFS),
    mutes: [],
    musicQueue: empty ? [] : clone(STORY_TRACKS.slice(0, 4)),
    pluginSurfaces,
    pluginSurfaceData,
    folderTreeFiles: empty ? [] : clone(STORY_RENAME_FILES),
    renameBatches: {},
  };
}

function jsonResponse(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function pendingForever(signal?: AbortSignal | null): Promise<Response> {
  return new Promise<Response>((_resolve, reject) => {
    const abortError = () => new DOMException("The operation was aborted.", "AbortError");
    if (signal?.aborted) {
      reject(abortError());
      return;
    }
    signal?.addEventListener(
      "abort",
      () => {
        reject(abortError());
      },
      { once: true },
    );
  });
}

function createLiveEventStreamResponse(): Response {
  let controllerRef: ReadableStreamDefaultController<Uint8Array> | null = null;
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controllerRef = controller;
      controller.enqueue(encoder.encode(": connected\n\n"));
    },
    cancel() {
      controllerRef = null;
    },
  });
  void controllerRef;
  return new Response(stream, {
    status: 200,
    headers: {
      "Content-Type": "text/event-stream",
      "Cache-Control": "no-cache",
    },
  });
}

function extractOperationName(query: string): string | undefined {
  const match = /\b(?:query|mutation)\s+([A-Za-z0-9_]+)/.exec(query);
  return match?.[1];
}

function matchesOp(opName: string | undefined, query: string, needle: string): boolean {
  if (opName?.toLowerCase() === needle.toLowerCase()) return true;
  return new RegExp(`\\b${needle}\\b`).test(query);
}

function allMediaSourceItems(store: StoryMockStore): SourceItem[] {
  return [...store.films, ...store.episodes, ...store.tracks];
}

function subtitleText(item: SourceItem): string {
  if (!item.subtitle) return "";
  return typeof item.subtitle === "string" ? item.subtitle : (item.subtitle.en ?? "");
}

function filterSourceItemsByQuery(items: SourceItem[], queryText?: string): SourceItem[] {
  const q = (queryText ?? "").trim().toLowerCase();
  if (!q) return items;
  return items.filter(
    (item) =>
      item.title.toLowerCase().includes(q) ||
      subtitleText(item).toLowerCase().includes(q) ||
      (item.summary?.toLowerCase().includes(q) ?? false) ||
      (item.byline?.some((b) => b.toLowerCase().includes(q)) ?? false),
  );
}

function buildKaraokeLetters(
  items: SourceItem[],
  byArtist: boolean,
): { letter: string; offset: number; count: number }[] {
  return buildStoryLetterIndex(items, (item) => (byArtist ? subtitleText(item) : item.title));
}

function filterKaraokeByFieldFilters(items: SourceItem[], fieldFilters: unknown): SourceItem[] {
  if (!Array.isArray(fieldFilters) || fieldFilters.length === 0) return items;
  const active = fieldFilters as { field?: string; value?: string }[];
  return items.filter((item) =>
    active.every(({ field, value }) => {
      if (!field || !value) return true;
      const meta = `${item.title} ${subtitleText(item)} ${item.id}`.toLowerCase();
      if (field === "singers" && value === "duet") {
        return (
          item.id === "kar-channel-fourteen" ||
          item.id === "kar-dockside-choir" ||
          item.id === "kar-sodium-lamps"
        );
      }
      if (field === "vocals" && value === "guide") {
        return item.id === "kar-bergen-ferry" || item.id === "kar-fjord-echo";
      }
      if (field === "class") {
        if (value === "cdg") return item.id === "kar-amber-wave" || item.id === "kar-fjord-echo";
        if (value === "lrc")
          return item.id === "kar-bergen-ferry" || item.id === "kar-midnight-relay";
        if (value === "video")
          return item.id === "kar-dockside-choir" || item.id === "kar-winter-frequency";
        if (value === "ultrastar")
          return item.id === "kar-channel-fourteen" || item.id === "kar-sodium-lamps";
      }
      return meta.includes(value.toLowerCase());
    }),
  );
}

function refreshPartyStage(store: StoryMockStore): PartyStage | null {
  if (!store.partySession) {
    store.partyStage = null;
    return null;
  }
  store.partyStage = buildStoryPartyStage(Date.now(), store.partySession);
  return store.partyStage;
}

function resolveGraphQL(
  store: StoryMockStore,
  query: string,
  operationName: string | undefined,
  variables: Record<string, unknown>,
): unknown {
  const op = operationName;

  // --- Session & Plugins & Libraries -------------------------------------
  if (matchesOp(op, query, "CurrentSession")) {
    return { currentSession: STORY_SESSION };
  }
  if (matchesOp(op, query, "ProfilesAdmin") || matchesOp(op, query, "PlayerProfiles")) {
    return { profiles: store.state === "empty" ? [] : STORY_ADMIN_PROFILES };
  }
  if (matchesOp(op, query, "Profiles")) {
    return { profiles: store.state === "empty" ? [] : STORY_PROFILES };
  }
  if (matchesOp(op, query, "ViewerPlugins")) {
    return {
      plugins: store.plugins.map((p) => ({
        id: p.id,
        displayName: p.displayName,
        mediaClasses:
          p.id === "musicbrainz-flac" || p.id === "oscillux-visuals" ? ["audio"] : ["video"],
        presentation: { resumeMedia: true, playsAlone: false, selectPlays: true },
        capabilities: p.capabilities,
      })),
    };
  }
  if (matchesOp(op, query, "HomeLibraries")) {
    return {
      libraries: store.libraries.map((l) => ({
        id: l.id,
        title: l.title,
        showOnHome: l.showOnHome ?? true,
      })),
    };
  }
  if (matchesOp(op, query, "Libraries")) {
    return { libraries: store.libraries };
  }
  if (matchesOp(op, query, "Plugins")) {
    return { plugins: store.plugins };
  }

  // --- Client Prefs & Mutes ----------------------------------------------
  if (matchesOp(op, query, "ClientPrefs")) {
    return { clientPrefs: store.clientPrefs };
  }
  if (matchesOp(op, query, "SetClientPref")) {
    const key = String(variables.key ?? "");
    const value = String(variables.value ?? "");
    const existing = store.clientPrefs.find((p) => p.key === key);
    if (existing) existing.value = value;
    else store.clientPrefs.push({ key, value });
    return { setClientPref: { key } };
  }
  if (matchesOp(op, query, "Mutes") || query.includes("mutes")) {
    return { mutes: store.mutes };
  }

  // --- Viewer Catalog / Entity / Media / Player --------------------------
  if (matchesOp(op, query, "PlaybackAdjustments")) {
    return {
      serverInfo: {
        playbackAdjustments: store.state === "empty" ? null : STORY_KARAOKE_RANGES,
      },
    };
  }
  if (matchesOp(op, query, "LibraryItems")) {
    const libraryID = String(variables.libraryID ?? "lib-films");
    const isKaraoke = libraryID === "lib-karaoke";
    const base =
      libraryID === "lib-karaoke"
        ? store.karaokeSongs
        : libraryID === "lib-music"
          ? store.tracks
          : libraryID === "lib-series"
            ? store.episodes
            : libraryID === "lib-photos"
              ? store.photos
              : store.films;
    let list = filterSourceItemsByQuery(base, variables.query as string | undefined);
    if (isKaraoke) {
      list = filterKaraokeByFieldFilters(list, variables.fieldFilters);
    }
    const watch = String(variables.watch ?? "");
    if (watch === "watched") {
      list = list.filter((it) => store.itemStates[it.id]?.watched || it.engagement?.completed);
    } else if (watch === "unwatched") {
      list = list.filter((it) => !(store.itemStates[it.id]?.watched || it.engagement?.completed));
    } else if (watch === "in-progress") {
      list = list.filter((it) => (it.engagement?.positionSeconds ?? 0) > 0);
    }
    const sort = String(variables.sort ?? "title");
    const direction = String(variables.direction ?? "asc");
    const dir = direction === "desc" ? -1 : 1;
    list = [...list].sort((a, b) => {
      if (isKaraoke && sort === "field:artist") {
        return (
          subtitleText(a).localeCompare(subtitleText(b)) * dir || a.title.localeCompare(b.title)
        );
      }
      if (isKaraoke && (sort === "plays" || sort === "added")) {
        return a.id.localeCompare(b.id) * dir;
      }
      if (sort === "year") return ((a.year ?? 0) - (b.year ?? 0)) * dir;
      if (sort === "audience-score") return ((a.audienceScore ?? 0) - (b.audienceScore ?? 0)) * dir;
      if (sort === "duration") return ((a.durationSeconds ?? 0) - (b.durationSeconds ?? 0)) * dir;
      return a.title.localeCompare(b.title) * dir;
    });
    const offset = Number(variables.offset ?? 0);
    const limit = Number(variables.limit ?? 100);
    const sliced = list.slice(offset, offset + limit);
    return {
      libraryItems: {
        total: list.length,
        items: sliced,
        facets: {
          groupings: [],
          decades: [2020],
          qualities: ["uhd", "hd1080"],
          fields: isKaraoke && store.state !== "empty" ? STORY_KARAOKE_FACETS : [],
        },
        letters: isKaraoke ? buildKaraokeLetters(list, sort === "field:artist") : [],
        dates: [],
      },
    };
  }

  if (matchesOp(op, query, "CollectionItems") || matchesOp(op, query, "CollectionLocks")) {
    const value = String(variables.value ?? "");
    const offset = Number(variables.offset ?? 0);
    if (offset > 0) return { sourceItems: [] };
    if (value === "col-photos") return { sourceItems: store.photos };
    return { sourceItems: store.films };
  }

  if (matchesOp(op, query, "SourceItems")) {
    const kind = String(variables.kind ?? "all-items");
    const entityID = String(variables.entityID ?? "");
    const libraryID = String(variables.libraryID ?? "");
    if (libraryID === "lib-photos" || kind === "on-this-day" || kind === "favorites") {
      return { sourceItems: store.photos };
    }
    if (kind === "collection") {
      return {
        sourceItems: String(variables.value ?? "") === "col-photos" ? store.photos : store.films,
      };
    }
    if (kind === "watchlist") {
      const watchlisted = allMediaSourceItems(store).filter(
        (it) => store.itemStates[it.id]?.watchlisted,
      );
      return { sourceItems: watchlisted };
    }
    if (kind === "continue-watching") {
      return {
        sourceItems: allMediaSourceItems(store).filter(
          (it) => (it.engagement?.positionSeconds ?? 0) > 0,
        ),
      };
    }
    if (entityID === "album-trains" || libraryID === "lib-music") {
      return { sourceItems: store.tracks };
    }
    if (entityID === "show-northern-array" || libraryID === "lib-series") {
      return { sourceItems: store.episodes };
    }
    return {
      sourceItems: filterSourceItemsByQuery(store.films, variables.query as string | undefined),
    };
  }

  if (matchesOp(op, query, "EntitySearch")) {
    const kind = String(variables.kind ?? "");
    const q = String(variables.query ?? "").toLowerCase();
    const limit = Number(variables.limit ?? 20);
    const list = Object.values(store.entities)
      .filter((e) => (!kind || e.kind === kind) && (!q || e.title.toLowerCase().includes(q)))
      .slice(0, limit)
      .map((e) => ({
        id: e.id,
        title: e.title,
        kind: e.kind,
        libraryID: e.kind === "artist" ? "lib-music" : "lib-films",
      }));
    return { entitySearch: store.state === "empty" ? [] : list };
  }

  if (matchesOp(op, query, "Entity")) {
    const id = String(variables.id ?? "col-arctic-cinema");
    return { entity: store.entities[id] ?? store.entities["col-arctic-cinema"] ?? null };
  }

  if (matchesOp(op, query, "SearchResult")) {
    const q = String(variables.query ?? "")
      .trim()
      .toLowerCase();
    const offset = Number(variables.offset ?? 0);
    const limit = Number(variables.limit ?? 16);
    const filterLibs = Array.isArray(variables.libraryIDs)
      ? (variables.libraryIDs as string[])
      : null;
    const mediaRows = [
      ...store.films,
      ...store.episodes,
      ...store.tracks,
      ...store.karaokeSongs,
    ].map((item) => {
      const isKaraoke = item.libraryID === "lib-karaoke" || item.id.startsWith("kar-");
      const isAudio = isKaraoke || item.id.startsWith("track-") || item.mediaClass === "audio";
      return {
        ...item,
        kind: "media" as const,
        mode: "keyword" as const,
        score: 0.95,
        libraryID: isKaraoke ? "lib-karaoke" : (item.libraryID ?? "lib-films"),
        libraryTitle: isKaraoke ? "Karaoke" : "Cinema",
        mediaClass: isAudio ? "audio" : "video",
      };
    });
    const entityRows = Object.values(store.entities).map((e) => ({
      id: e.id,
      kind: "entity" as const,
      title: e.title,
      artwork: e.artworkSlots?.poster ? { poster: e.artworkSlots.poster } : undefined,
      artworkSlots: e.artworkSlots,
      mode: "keyword" as const,
      score: 0.9,
      libraryID: e.kind === "artist" || e.kind === "album" ? "lib-music" : "lib-films",
      libraryTitle: e.kind === "artist" || e.kind === "album" ? "Lossless Audio" : "Cinema",
      entityKind: e.kind,
      entityKindDisplayName: e.kindDisplayName ? { en: e.kindDisplayName } : undefined,
    }));
    const all = [...mediaRows, ...entityRows].filter(
      (row) =>
        (!filterLibs || filterLibs.length === 0 || filterLibs.includes(row.libraryID)) &&
        (!q ||
          row.title.toLowerCase().includes(q) ||
          row.id.toLowerCase().includes(q) ||
          ("subtitle" in row &&
            typeof row.subtitle === "object" &&
            row.subtitle !== null &&
            "en" in row.subtitle &&
            typeof row.subtitle.en === "string" &&
            row.subtitle.en.toLowerCase().includes(q))),
    );
    const slice = store.state === "empty" ? [] : all.slice(offset, offset + limit);
    return {
      searchResult: {
        mode: "keyword",
        hasMore: offset + slice.length < all.length,
        restrictedResultsPresent: false,
        items: slice,
      },
    };
  }

  if (matchesOp(op, query, "MediaForEntity")) {
    const entityID = String(variables.entityID ?? "");
    if (entityID === "album-trains") return { mediaForEntity: store.tracks };
    if (entityID === "show-northern-array") return { mediaForEntity: store.episodes };
    return { mediaForEntity: store.films };
  }

  if (matchesOp(op, query, "MediaFields")) {
    const mediaID = String(variables.mediaID ?? "film-meridian");
    return {
      mediaFields: STORY_MEDIA_FIELDS[mediaID] ??
        STORY_PHOTO_MEDIA_FIELDS[mediaID] ?? [
          { name: "format", type: "text", value: "4K HEVC · Direct Play", label: "Format" },
        ],
    };
  }

  if (matchesOp(op, query, "MediaRelations")) {
    return { mediaRelations: [] };
  }

  if (matchesOp(op, query, "MediaTracks")) {
    return {
      mediaTracks: {
        versions: [
          {
            id: "ver-uhd",
            label: "2160p HDR10+",
            videoCodec: "hevc",
            hdr: "HDR10+",
            resolution: "3840x2160",
            audioTracks: [
              { streamIndex: 1, codec: "truehd", language: "eng", channels: 8, default: true },
              { streamIndex: 2, codec: "aac", language: "fra", channels: 2, default: false },
            ],
            captionTracks: [
              {
                id: "cap-en",
                format: "srt",
                streamIndex: 3,
                language: "eng",
                forced: false,
                sdh: true,
              },
            ],
          },
        ],
      },
    };
  }

  if (matchesOp(op, query, "MediaLyrics")) {
    return {
      mediaLyrics: {
        synced: true,
        source: "LRC",
        lines: [
          { startMs: 4000, text: "Sodium lamps along the harbour wall" },
          { startMs: 11000, text: "Last freight east before the fog sets in" },
          { startMs: 19000, text: "Carrier wave on channel fourteen" },
        ],
      },
    };
  }

  if (matchesOp(op, query, "MediaFiles")) {
    const mediaID = String(variables.mediaID ?? "");
    return { mediaFiles: STORY_MEDIA_FILES[mediaID] ?? [] };
  }

  if (matchesOp(op, query, "Media")) {
    const id = String(variables.id ?? "film-meridian");
    return { media: store.mediaDetails[id] ?? null };
  }

  if (matchesOp(op, query, "ItemState")) {
    const id = String(variables.mediaID ?? variables.entityID ?? "");
    const existing = store.itemStates[id] ?? {
      id,
      kind: variables.entityID ? "entity" : "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    };
    store.itemStates[id] = existing;
    return { itemState: existing };
  }

  if (matchesOp(op, query, "SetFavorite")) {
    const mediaID = String(variables.mediaID ?? "");
    const favorite = Boolean(variables.favorite);
    if (store.mediaDetails[mediaID]) {
      store.mediaDetails[mediaID].favorited = favorite;
    }
    return { setFavorite: { id: mediaID, favorited: favorite } };
  }

  if (matchesOp(op, query, "SetWatched")) {
    const id = String(variables.mediaID ?? variables.entityID ?? "");
    const watched = Boolean(variables.watched);
    const current = store.itemStates[id] ?? {
      id,
      kind: variables.entityID ? "entity" : "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    };
    const next = { ...current, watched };
    store.itemStates[id] = next;
    return { setWatched: next };
  }

  if (matchesOp(op, query, "SetWatchlisted")) {
    const id = String(variables.mediaID ?? variables.entityID ?? "");
    const watchlisted = Boolean(variables.watchlisted);
    const current = store.itemStates[id] ?? {
      id,
      kind: variables.entityID ? "entity" : "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    };
    const next = { ...current, watchlisted };
    store.itemStates[id] = next;
    return { setWatchlisted: next };
  }

  if (matchesOp(op, query, "SetRating")) {
    const id = String(variables.mediaID ?? variables.entityID ?? "");
    const rating = Number(variables.rating ?? 0);
    const current = store.itemStates[id] ?? {
      id,
      kind: variables.entityID ? "entity" : "media",
      watched: false,
      watchlisted: false,
      rating: 0,
    };
    const next = { ...current, rating };
    store.itemStates[id] = next;
    return { setRating: next };
  }

  if (matchesOp(op, query, "MusicQueue")) {
    return { musicQueue: store.musicQueue };
  }
  if (matchesOp(op, query, "PrePlayQueue")) {
    return {
      prePlayQueue: store.tracks.slice(0, 5).map((trk) => ({
        mediaID: trk.id,
        title: trk.title,
        durationSeconds: trk.durationSeconds ?? 210,
        role: "track",
        label: "Next Track",
      })),
    };
  }
  if (matchesOp(op, query, "Markers") || query.includes("markers(")) {
    const mediaID = String(variables.mediaID ?? "ep-northern-102");
    return { markers: STORY_MARKERS[mediaID] ?? [] };
  }

  // --- Console Operations ------------------------------------------------
  if (matchesOp(op, query, "HostMetrics")) {
    return { hostMetrics: store.hostMetrics };
  }
  if (matchesOp(op, query, "LiveSessions")) {
    return { liveSessions: store.liveSessions };
  }
  if (matchesOp(op, query, "MySessions")) {
    return {
      mySessions: {
        sessions: store.state === "empty" ? [] : STORY_MY_SESSIONS,
        streamTokens: [],
      },
    };
  }
  if (matchesOp(op, query, "TerminateSession")) {
    const sessionID = String(variables.sessionID ?? "");
    store.liveSessions = store.liveSessions.filter((s) => s.sessionID !== sessionID);
    return { terminateSession: { sessionID, terminated: true } };
  }
  if (matchesOp(op, query, "LibraryHealth")) {
    return { libraryHealth: store.libraryHealth };
  }
  if (matchesOp(op, query, "ConsolePluginStanding")) {
    return {
      consoleConfig: {
        plugins: store.consoleConfig.plugins.map((p) => ({
          id: p.id,
          provenance: "First-Party",
          trustState: "Trusted",
        })),
      },
    };
  }
  if (matchesOp(op, query, "ConsoleConfig")) {
    return { consoleConfig: store.consoleConfig };
  }
  if (matchesOp(op, query, "SetPluginActive")) {
    const id = String(variables.id ?? variables.pluginID ?? "");
    const active = Boolean(variables.active);
    store.consoleConfig = {
      ...store.consoleConfig,
      plugins: store.consoleConfig.plugins.map((p) => (p.id === id ? { ...p, active } : p)),
    };
    return { setPluginActive: store.consoleConfig };
  }
  if (matchesOp(op, query, "SetConsoleConfig")) {
    const patch = (variables.input as Record<string, unknown> | undefined) ?? variables;
    store.consoleConfig = {
      ...store.consoleConfig,
      ...patch,
    } as ConsoleConfigInfo;
    return { setConsoleConfig: store.consoleConfig };
  }
  if (matchesOp(op, query, "PluginCatalog")) {
    return { pluginCatalog: store.pluginCatalog };
  }
  if (matchesOp(op, query, "PluginRegistries")) {
    return { pluginRegistries: STORY_PLUGIN_REGISTRIES };
  }
  if (matchesOp(op, query, "FetchPluginRegistryKeys")) {
    return { fetchPluginRegistryKeys: STORY_PLUGIN_REGISTRIES.registries[0]?.publicKeys ?? [] };
  }
  if (matchesOp(op, query, "PluginDiagnostics")) {
    const pluginID = String(variables.pluginID ?? "tmdb-metadata");
    return {
      pluginDiagnostics:
        STORY_PLUGIN_DIAGNOSTICS[pluginID] ?? STORY_PLUGIN_DIAGNOSTICS["tmdb-metadata"],
    };
  }
  if (matchesOp(op, query, "Devices")) {
    return { devices: store.devices };
  }
  if (matchesOp(op, query, "RevokeDevice")) {
    const deviceID = String(variables.deviceID ?? "");
    store.devices = store.devices.map((d) =>
      d.deviceID === deviceID ? { ...d, revoked: true, signedIn: false } : d,
    );
    return { revokeDevice: { deviceID, revoked: true } };
  }
  if (matchesOp(op, query, "SetDeviceRole")) {
    const deviceID = String(variables.deviceID ?? "");
    const role = String(variables.role ?? "viewer");
    store.devices = store.devices.map((d) => (d.deviceID === deviceID ? { ...d, role } : d));
    return { setDeviceRole: { deviceID, role } };
  }
  if (matchesOp(op, query, "MintPairingCode")) {
    return {
      mintPairingCode: {
        code: "BF-4829-KX",
        expiresAt: new Date(Date.now() + 10 * 60_000).toISOString(),
      },
    };
  }
  if (matchesOp(op, query, "PairingRequests")) {
    return { pairingRequests: [] };
  }
  if (matchesOp(op, query, "RemoteAccess")) {
    return { remoteAccess: STORY_REMOTE_ACCESS };
  }

  // --- Manage Operations (Unmatched, Libraries, Subscriptions, Backups) ---
  if (matchesOp(op, query, "UnmatchedQueue")) {
    const offset = Number(variables.offset ?? 0);
    const limit = Number(variables.limit ?? 200);
    return { unmatchedQueue: store.unmatchedItems.slice(offset, offset + limit) };
  }
  if (matchesOp(op, query, "FixMatchSources")) {
    return { fixMatchSources: STORY_FIX_MATCH_SOURCES };
  }
  if (matchesOp(op, query, "FixMatchCurrent")) {
    const mediaID = String(variables.mediaID ?? "");
    return { fixMatchCurrent: STORY_FIX_MATCH_CURRENT[mediaID] ?? null };
  }
  if (matchesOp(op, query, "FixMatchLockedFields")) {
    return { fixMatchLockedFields: [] };
  }
  if (matchesOp(op, query, "IdentifySearch")) {
    const q = String(variables.query ?? "").toLowerCase();
    const all = Object.values(STORY_FIX_MATCH_CANDIDATES).flat();
    const hits = q ? all.filter((c) => c.title.toLowerCase().includes(q)) : all;
    return { identifySearch: hits.length > 0 ? hits : all.slice(0, 2) };
  }
  if (matchesOp(op, query, "FixMatch") && query.includes("mutation")) {
    const mediaID = String(variables.mediaID ?? "");
    store.unmatchedItems = store.unmatchedItems.filter((item) => item.mediaID !== mediaID);
    return { fixMatch: { mediaID, matched: true } };
  }
  if (matchesOp(op, query, "DismissUnmatched")) {
    const mediaID = String(variables.mediaID ?? "");
    store.unmatchedItems = store.unmatchedItems.filter((item) => item.mediaID !== mediaID);
    return { dismissUnmatched: true };
  }
  if (matchesOp(op, query, "RunHealthBulkOp")) {
    const affected = store.unmatchedItems.length;
    return { runHealthBulkOp: { affected } };
  }
  if (matchesOp(op, query, "SetLibraryPreviewClips")) {
    const id = String(variables.libraryID ?? variables.id ?? "");
    const previewClips = Boolean(variables.previewClips ?? variables.enabled);
    store.libraries = store.libraries.map((lib) =>
      lib.id === id ? { ...lib, previewClips } : lib,
    );
    return { setLibraryPreviewClips: { id, previewClips } };
  }
  if (matchesOp(op, query, "SetLibraryShowOnHome")) {
    const id = String(variables.libraryID ?? variables.id ?? "");
    const showOnHome = Boolean(variables.enabled);
    store.libraries = store.libraries.map((lib) => (lib.id === id ? { ...lib, showOnHome } : lib));
    return { setLibraryShowOnHome: { id, showOnHome } };
  }
  if (matchesOp(op, query, "SetLibraryWatchHistory")) {
    const id = String(variables.libraryID ?? "");
    const watchHistory = Boolean(variables.enabled);
    store.libraries = store.libraries.map((lib) =>
      lib.id === id ? { ...lib, watchHistory } : lib,
    );
    return { setLibraryWatchHistory: { id, watchHistory } };
  }
  if (matchesOp(op, query, "ScanLibrary")) {
    return { scanLibrary: { started: true } };
  }
  if (matchesOp(op, query, "Subscriptions")) {
    return { subscriptions: store.state === "empty" ? [] : STORY_SUBSCRIPTIONS };
  }
  if (matchesOp(op, query, "BackupStatus")) {
    return { backupStatus: STORY_BACKUP_STATUS };
  }
  if (matchesOp(op, query, "BackupKeyStatus")) {
    return { backupKeyStatus: STORY_BACKUP_KEY_STATUS };
  }
  if (matchesOp(op, query, "BackupHistory")) {
    return { backupHistory: store.state === "empty" ? [] : STORY_BACKUP_HISTORY };
  }

  if (matchesOp(op, query, "AdminSession")) {
    return {
      adminSession: {
        active: store.state !== "empty",
        expiresAt: "2099-01-01T00:00:00Z",
      },
    };
  }
  if (matchesOp(op, query, "Jobs")) {
    return {
      jobs:
        store.state === "empty"
          ? []
          : [
              {
                id: "job-scan-cinema",
                kind: "scan",
                status: "running",
                error: "",
                progress: {
                  current: 42,
                  total: 120,
                  unit: "files",
                  message: "Scanning /media/cinema",
                },
                target: {
                  libraryID: "lib-films",
                  libraryTitle: "Cinema",
                  root: "/media/cinema",
                  backfill: false,
                },
              },
            ],
    };
  }
  if (matchesOp(op, query, "MediaMetadata")) {
    const mediaID = String(variables.mediaID ?? "film-meridian");
    const detail = store.mediaDetails[mediaID] ?? Object.values(store.mediaDetails)[0];
    return {
      mediaMetadata: {
        mediaID,
        title: detail?.title ?? "The Meridian Protocol",
        sortTitle: detail?.title ?? "Meridian Protocol, The",
        summary: detail?.summary ?? "Archived film metadata.",
        year: detail?.year ?? 2026,
        refreshable: true,
        locks: [
          { field: "title", locked: true },
          { field: "summary", locked: false },
          { field: "year", locked: false },
        ],
        operatorOrdinal: null,
      },
    };
  }
  if (matchesOp(op, query, "EditMediaMetadata")) {
    const mediaID = String(variables.mediaID ?? "film-meridian");
    const detail = store.mediaDetails[mediaID];
    if (detail) {
      if (typeof variables.title === "string") detail.title = variables.title;
      if (typeof variables.summary === "string") detail.summary = variables.summary;
      if (typeof variables.year === "number") detail.year = variables.year;
    }
    return {
      editMediaMetadata: {
        mediaID,
        title: String(variables.title ?? detail?.title ?? "The Meridian Protocol"),
        sortTitle: String(variables.sortTitle ?? detail?.title ?? "Meridian Protocol, The"),
        summary: String(variables.summary ?? detail?.summary ?? ""),
        year: Number(variables.year ?? detail?.year ?? 2026),
        refreshable: true,
        locks: [
          { field: "title", locked: true },
          { field: "summary", locked: true },
          { field: "year", locked: true },
        ],
        operatorOrdinal: null,
      },
    };
  }
  if (matchesOp(op, query, "SetMediaFieldLock")) {
    return {
      setMediaFieldLock: [
        { field: String(variables.field ?? "title"), locked: Boolean(variables.locked) },
      ],
    };
  }
  if (matchesOp(op, query, "RefreshMediaMetadata")) {
    const mediaID = String(variables.mediaID ?? "film-meridian");
    const detail = store.mediaDetails[mediaID];
    return {
      refreshMediaMetadata: {
        mediaID,
        title: detail?.title ?? "The Meridian Protocol",
        sortTitle: detail?.title ?? "Meridian Protocol, The",
        summary: detail?.summary ?? "",
        year: detail?.year ?? 2026,
        refreshable: true,
        locks: [],
        operatorOrdinal: null,
      },
    };
  }
  if (matchesOp(op, query, "BulkEditApply")) {
    return { bulkEditApply: { applied: 1 } };
  }
  if (matchesOp(op, query, "ArtworkCandidates")) {
    const slot = String(variables.slot ?? "poster");
    return {
      artworkCandidates:
        store.state === "empty"
          ? []
          : [
              {
                id: `cand-${slot}-1`,
                slot,
                applied: true,
                pluginID: "tmdb-metadata",
                scraperID: "tmdb-film",
                previewURL: "",
              },
              {
                id: `cand-${slot}-2`,
                slot,
                applied: false,
                pluginID: "tmdb-metadata",
                scraperID: "tmdb-film",
                previewURL: "",
              },
            ],
    };
  }
  if (matchesOp(op, query, "PinArtworkCandidate")) {
    const slot = String(variables.slot ?? "poster");
    const candidateID = String(variables.candidateID ?? `cand-${slot}-1`);
    return {
      pinArtworkCandidate: {
        id: candidateID,
        slot,
        applied: true,
        pluginID: "tmdb-metadata",
        scraperID: "tmdb-film",
        previewURL: "",
      },
    };
  }
  if (matchesOp(op, query, "PathPicker")) {
    const role = String(variables.role ?? "libraryRoot");
    const path = typeof variables.path === "string" && variables.path ? variables.path : "";
    const roots = [
      { name: "media", path: "/media", entryClass: "folder" },
      { name: "mnt", path: "/mnt", entryClass: "folder" },
    ];
    if (!path) {
      return {
        pathPicker: {
          runtime: "linux",
          roles: ["libraryRoot", "downloadDestination", "incomingFolder"],
          role,
          purposeKey: null,
          previewTimeoutMs: 2000,
          maxPreviewEntries: 100,
          roots,
          entries: roots.map((r) => ({
            name: r.name,
            path: r.path,
            kind: "folder",
            accessError: null,
            entryClass: r.entryClass,
            selectable: true,
            reasonCode: null,
            mediaCount: 42,
            sampleNames: ["Cinema", "Series", "Lossless Audio"],
            previewTimeoutMs: 2000,
            maxPreviewEntries: 100,
            truncated: false,
            children: [],
          })),
        },
      };
    }
    return {
      pathPicker: {
        runtime: "linux",
        roles: ["libraryRoot", "downloadDestination", "incomingFolder"],
        role,
        purposeKey: null,
        previewTimeoutMs: 2000,
        maxPreviewEntries: 100,
        roots,
        entries: [
          {
            name: path.split("/").pop() || "media",
            path,
            kind: "folder",
            accessError: null,
            entryClass: "folder",
            selectable: true,
            reasonCode: null,
            mediaCount: 42,
            sampleNames: ["The Meridian Protocol (2026)"],
            previewTimeoutMs: 2000,
            maxPreviewEntries: 100,
            truncated: false,
            children: [
              {
                name: "cinema",
                path: `${path}/cinema`,
                kind: "folder",
                accessError: null,
                entryClass: "folder",
                selectable: true,
                reasonCode: null,
                mediaCount: 18,
                sampleNames: ["The Meridian Protocol (2026)"],
                previewTimeoutMs: 2000,
                maxPreviewEntries: 100,
                truncated: false,
                children: [],
              },
              {
                name: "flac",
                path: `${path}/flac`,
                kind: "folder",
                accessError: null,
                entryClass: "folder",
                selectable: true,
                reasonCode: null,
                mediaCount: 24,
                sampleNames: ["Tape Loops for Late Trains"],
                previewTimeoutMs: 2000,
                maxPreviewEntries: 100,
                truncated: false,
                children: [],
              },
            ],
          },
        ],
      },
    };
  }
  if (matchesOp(op, query, "AddPathPickerRoot")) {
    const path = String(variables.path ?? "/media");
    return {
      addPathPickerRoot: { name: path.split("/").pop() || "root", path, entryClass: "folder" },
    };
  }
  if (matchesOp(op, query, "FixMatchChildren")) {
    return {
      fixMatchChildren: [
        {
          key: "season-1",
          label: "Season 1",
          sequence: "1",
          index: 1,
          year: 2026,
          artworkURL: "",
          detail: ["8 episodes"],
        },
      ],
    };
  }
  if (matchesOp(op, query, "FixMatchPreview")) {
    return {
      fixMatchPreview: [
        { field: "title", current: "Night.Ferry.1998", proposed: "Night Ferry", changed: true },
        { field: "year", current: "", proposed: "1998", changed: true },
      ],
    };
  }
  if (matchesOp(op, query, "IdentifyLookup")) {
    return { identifyLookup: Object.values(STORY_FIX_MATCH_CANDIDATES).flat().slice(0, 1) };
  }
  if (matchesOp(op, query, "SetMediaRelation")) {
    return {
      setMediaRelation: {
        relation: String(variables.relation ?? "contains-book"),
        sourceID: String(variables.mediaID ?? ""),
        targetID: String(variables.entityID ?? "new-entity"),
      },
    };
  }
  if (matchesOp(op, query, "RemoveMediaRelation")) {
    return {
      removeMediaRelation: {
        relation: String(variables.relation ?? "contains-book"),
        sourceID: String(variables.mediaID ?? ""),
        targetID: String(variables.entityID ?? ""),
      },
    };
  }
  if (matchesOp(op, query, "SetMediaOrdinal")) {
    return { setMediaOrdinal: true };
  }
  if (matchesOp(op, query, "CombineMedia")) {
    return { combineMedia: { batchID: "batch-combine-1", kind: "parts", affected: 2 } };
  }
  if (matchesOp(op, query, "SplitMedia")) {
    return { splitMedia: { batchID: "batch-split-1", kind: "parts", affected: 1 } };
  }
  if (matchesOp(op, query, "ReorderParts")) {
    return { reorderParts: { batchID: "batch-reorder-1", kind: "parts", affected: 2 } };
  }
  if (matchesOp(op, query, "FolderTree")) {
    const root =
      typeof variables.root === "string" && variables.root ? variables.root : "/media/cinema";
    const name = root.split("/").filter(Boolean).pop() ?? "cinema";
    return {
      folderTree: {
        name,
        path: root,
        kind: "folder",
        size: 0,
        modifiedAt: "2026-12-15T12:00:00Z",
        children: store.folderTreeFiles,
      },
    };
  }
  if (matchesOp(op, query, "BatchRenameManagedPaths")) {
    const renames = Array.isArray(variables.renames)
      ? (variables.renames as { path: string; name: string }[])
      : [];
    const batchID = `batch-rename-${Object.keys(store.renameBatches).length + 1}`;
    const undoEntries: { path: string; name: string }[] = [];
    for (const entry of renames) {
      const target = store.folderTreeFiles.find((f) => f.path === entry.path);
      if (!target) continue;
      const dir = target.path.slice(0, target.path.lastIndexOf("/") + 1);
      const nextPath = `${dir}${entry.name}`;
      undoEntries.push({ path: nextPath, name: target.name });
      target.name = entry.name;
      target.path = nextPath;
    }
    store.renameBatches[batchID] = undoEntries;
    return {
      batchRenameManagedPaths: {
        batchID,
        kind: "rename",
        affected: undoEntries.length,
      },
    };
  }
  if (matchesOp(op, query, "UndoBatch")) {
    const batchID = String(variables.batchID ?? "");
    const entries = store.renameBatches[batchID];
    if (entries) {
      let affected = 0;
      for (const entry of entries) {
        const target = store.folderTreeFiles.find((f) => f.path === entry.path);
        if (!target) continue;
        const dir = target.path.slice(0, target.path.lastIndexOf("/") + 1);
        target.name = entry.name;
        target.path = `${dir}${entry.name}`;
        affected += 1;
      }
      delete store.renameBatches[batchID];
      return { undoBatch: { batchID, kind: "rename", affected } };
    }
    return { undoBatch: { batchID, kind: "rename", affected: 0 } };
  }
  if (matchesOp(op, query, "DeleteLibrary")) {
    const id = String(variables.libraryID ?? variables.id ?? "");
    store.libraries = store.libraries.filter((l) => l.id !== id);
    return { deleteLibrary: true };
  }

  // --- Plugin Surfaces ---------------------------------------------------
  if (matchesOp(op, query, "PluginSurfaces")) {
    const placement = variables.placement as string | undefined;
    const list = placement
      ? store.pluginSurfaces.filter((s) => s.placement === placement)
      : store.pluginSurfaces;
    return { pluginSurfaces: list };
  }

  if (matchesOp(op, query, "PluginSurfaceQuery")) {
    const pluginID = String(variables.pluginID ?? "tmdb-metadata");
    const surfaceID = String(variables.surfaceID ?? "discovery-queue");
    const key = `${pluginID}:${surfaceID}`;
    const base =
      store.pluginSurfaceData[key] ??
      buildPluginSurfaceQuery(pluginID, surfaceID, store.state === "degraded");
    const q = String(variables.query ?? "")
      .trim()
      .toLowerCase();
    const filter = String(variables.filter ?? "")
      .trim()
      .toLowerCase();
    let items = base.items;
    if (q) {
      items = items.filter(
        (it) =>
          it.title.toLowerCase().includes(q) ||
          (it.subtitle?.toLowerCase().includes(q) ?? false) ||
          (it.description?.toLowerCase().includes(q) ?? false),
      );
    }
    if (filter && filter !== "all") {
      items = items.filter((it) => {
        const badge = (it.badgeLabel ?? "").toLowerCase();
        if (filter === "ready") return badge.includes("ready") || badge.includes("pending");
        if (filter === "pinned") return badge.includes("pinned") || badge.includes("synced");
        return badge.includes(filter);
      });
    }
    return {
      pluginSurfaceQuery: {
        ...base,
        items,
      },
    };
  }

  if (matchesOp(op, query, "InvokePluginSurfaceAction")) {
    const pluginID = String(variables.pluginID ?? "tmdb-metadata");
    const surfaceID = String(variables.surfaceID ?? "discovery-queue");
    const actionID = String(variables.actionID ?? "");
    const note = typeof variables.note === "string" ? variables.note : undefined;
    const key = `${pluginID}:${surfaceID}`;
    const current = store.pluginSurfaceData[key];

    if (actionID === "toggle-auto-artwork" && current?.headerToggles) {
      current.headerToggles = current.headerToggles.map((toggle) =>
        toggle.actionID === actionID ? { ...toggle, checked: !toggle.checked } : toggle,
      );
      const nextChecked = current.headerToggles.find((t) => t.actionID === actionID)?.checked;
      return {
        invokePluginSurfaceAction: {
          ok: true,
          message: nextChecked ? "Auto-refresh enabled." : "Auto-refresh paused.",
          refresh: true,
          item: null,
        } satisfies PluginSurfaceActionResponse,
      };
    }

    if (actionID === "sync-all" && current) {
      current.items = current.items.map((it) => ({
        ...it,
        badgeLabel: "Synced",
        badgeTone: "success",
      }));
      return {
        invokePluginSurfaceAction: {
          ok: true,
          message: `Synced ${current.items.length} catalog entries.`,
          refresh: true,
          item: null,
        } satisfies PluginSurfaceActionResponse,
      };
    }

    if (current) {
      const target =
        current.items.find((it) => it.actions?.some((a) => a.id === actionID)) ?? current.items[0];
      if (target) {
        const updatedItem = {
          ...target,
          badgeLabel: actionID === "pin-note" ? "Pinned" : "Synced",
          badgeTone: actionID === "pin-note" ? "accent" : "success",
          description: note ? `${target.description ?? ""} · Note: ${note}` : target.description,
        };
        current.items = current.items.map((it) => (it.id === target.id ? updatedItem : it));
        return {
          invokePluginSurfaceAction: {
            ok: true,
            message: note ? `Saved note "${note}" on ${target.title}.` : `Updated ${target.title}.`,
            refresh: false,
            item: updatedItem,
          } satisfies PluginSurfaceActionResponse,
        };
      }
    }

    return {
      invokePluginSurfaceAction: {
        ok: true,
        message: "Action completed.",
        refresh: false,
        item: null,
      } satisfies PluginSurfaceActionResponse,
    };
  }

  // --- Karaoke Party & Stage (CORE-1662 / CORE-2945) ----------------------
  if (matchesOp(op, query, "PartySession")) {
    return { partySession: store.partySession };
  }
  if (matchesOp(op, query, "PartyStage")) {
    return { partyStage: store.partyStage };
  }
  if (matchesOp(op, query, "PartyStart")) {
    const libraryIDs = Array.isArray(variables.libraryIDs)
      ? (variables.libraryIDs as string[])
      : ["lib-karaoke"];
    const base = buildStoryPartySession();
    base.libraryIDs = libraryIDs.length > 0 ? libraryIDs : ["lib-karaoke"];
    if (variables.fairness === "fifo" || variables.fairness === "round-robin") {
      base.fairness = variables.fairness;
    }
    if (typeof variables.autoAdd === "boolean") base.autoAdd = variables.autoAdd;
    store.partySession = base;
    refreshPartyStage(store);
    return { partyStart: store.partySession };
  }
  if (matchesOp(op, query, "PartyEnd")) {
    store.partySession = null;
    refreshPartyStage(store);
    return { partyEnd: true };
  }
  if (matchesOp(op, query, "PartyUpdate") && store.partySession) {
    if (variables.fairness === "fifo" || variables.fairness === "round-robin") {
      store.partySession.fairness = variables.fairness;
    }
    if (typeof variables.autoAdd === "boolean") store.partySession.autoAdd = variables.autoAdd;
    if (typeof variables.joinOpen === "boolean") store.partySession.joinOpen = variables.joinOpen;
    refreshPartyStage(store);
    return { partyUpdate: store.partySession };
  }
  if (matchesOp(op, query, "PartyRotateCode") && store.partySession) {
    const nextCode = store.partySession.joinCode === "K7M4P2" ? "R9W3N8" : "K7M4P2";
    store.partySession.joinCode = nextCode;
    store.partySession.joinPath = `/web/join/${nextCode}`;
    refreshPartyStage(store);
    return { partyRotateCode: store.partySession };
  }
  if (matchesOp(op, query, "PartyAdd") && store.partySession) {
    const mediaID = String(variables.mediaID ?? "");
    const song =
      store.karaokeSongs.find((s) => s.id === mediaID) ??
      store.tracks.find((s) => s.id === mediaID) ??
      store.karaokeSongs[0];
    const participantID = String(variables.participantID ?? "");
    const participantName =
      String(variables.participantName ?? "").trim() ||
      store.partySession.participants.find((p) => p.id === participantID)?.name ||
      "Guest";
    const resolvedParticipantID = participantID || `pp-${Date.now()}`;
    if (!store.partySession.participants.some((p) => p.id === resolvedParticipantID)) {
      store.partySession.participants.push({
        id: resolvedParticipantID,
        name: participantName,
        guest: true,
        waiting: 1,
        lastTurnAt: new Date().toISOString(),
      });
    }
    const position = store.partySession.entries.length + 1;
    const entry: PartyEntry = {
      id: `pe-${Date.now()}`,
      mediaID: song?.id ?? mediaID,
      title: song?.title ?? "Requested Song",
      subtitle: song ? subtitleText(song) : "",
      durationSeconds: song?.durationSeconds ?? 210,
      artworkURL: song?.artworkSlots?.poster ?? "",
      participantID: resolvedParticipantID,
      participantName,
      state: "waiting",
      pinned: false,
      position,
      etaSeconds: position * 210,
      pitchSemitones: 0,
      addedAt: new Date().toISOString(),
      lastPlayedAt: "",
    };
    store.partySession.entries = [...store.partySession.entries, entry];
    refreshPartyStage(store);
    return { partyAdd: store.partySession };
  }
  if (matchesOp(op, query, "PartyReview") && store.partySession) {
    const entryID = String(variables.entryID ?? "");
    const approve = Boolean(variables.approve);
    const target = store.partySession.requests.find((r) => r.id === entryID);
    store.partySession.requests = store.partySession.requests.filter((r) => r.id !== entryID);
    if (approve && target) {
      const nextPos = store.partySession.entries.length + 1;
      store.partySession.entries.push({ ...target, state: "waiting", position: nextPos });
    }
    refreshPartyStage(store);
    return { partyReview: store.partySession };
  }
  if (matchesOp(op, query, "PartyMove") && store.partySession) {
    const entryID = String(variables.entryID ?? "");
    const pos = Math.max(1, Number(variables.position ?? 1));
    const idx = store.partySession.entries.findIndex((e) => e.id === entryID);
    if (idx >= 0) {
      const [item] = store.partySession.entries.splice(idx, 1);
      store.partySession.entries.splice(
        Math.min(pos - 1, store.partySession.entries.length),
        0,
        item,
      );
      store.partySession.entries = store.partySession.entries.map((e, i) => ({
        ...e,
        position: i + 1,
      }));
    }
    refreshPartyStage(store);
    return { partyMove: store.partySession };
  }
  if (matchesOp(op, query, "PartyRemove") && store.partySession) {
    const entryID = String(variables.entryID ?? "");
    const removed = store.partySession.entries.find((e) => e.id === entryID);
    store.partySession.entries = store.partySession.entries
      .filter((e) => e.id !== entryID)
      .map((e, i) => ({ ...e, position: i + 1 }));
    if (removed) store.partySession.removed.unshift({ ...removed, state: "removed", position: 0 });
    refreshPartyStage(store);
    return { partyRemove: store.partySession };
  }
  if (matchesOp(op, query, "PartyRestore") && store.partySession) {
    const entryID = String(variables.entryID ?? "");
    const fromRemoved = store.partySession.removed.find((e) => e.id === entryID);
    const fromSkipped = store.partySession.skipped.find((e) => e.id === entryID);
    const target = fromRemoved ?? fromSkipped;
    store.partySession.removed = store.partySession.removed.filter((e) => e.id !== entryID);
    store.partySession.skipped = store.partySession.skipped.filter((e) => e.id !== entryID);
    if (target) {
      store.partySession.entries.unshift({ ...target, state: "waiting", position: 1 });
      store.partySession.entries = store.partySession.entries.map((e, i) => ({
        ...e,
        position: i + 1,
      }));
    }
    refreshPartyStage(store);
    return { partyRestore: store.partySession };
  }
  if (matchesOp(op, query, "PartySkip") && store.partySession) {
    const entryID = String(variables.entryID ?? "");
    if (store.partySession.current?.id === entryID) {
      store.partySession.skipped.unshift({
        ...store.partySession.current,
        state: "skipped",
        position: 0,
      });
      const next = store.partySession.entries.shift() ?? null;
      store.partySession.current = next ? { ...next, state: "current", position: 0 } : null;
      store.partySession.entries = store.partySession.entries.map((e, i) => ({
        ...e,
        position: i + 1,
      }));
      store.partySession.playback = store.partySession.current
        ? {
            entryID: store.partySession.current.id,
            state: "playing",
            positionMS: 0,
            anchorAtMS: Date.now(),
            tempo: 1,
            pitchSemitones: store.partySession.current.pitchSemitones,
          }
        : null;
    }
    refreshPartyStage(store);
    return { partySkip: store.partySession };
  }
  if (matchesOp(op, query, "PartyAdvance") && store.partySession) {
    const next = store.partySession.entries.shift() ?? null;
    store.partySession.current = next ? { ...next, state: "current", position: 0 } : null;
    store.partySession.entries = store.partySession.entries.map((e, i) => ({
      ...e,
      position: i + 1,
    }));
    store.partySession.playback = store.partySession.current
      ? {
          entryID: store.partySession.current.id,
          state: "playing",
          positionMS: 0,
          anchorAtMS: Date.now(),
          tempo: 1,
          pitchSemitones: store.partySession.current.pitchSemitones,
        }
      : null;
    refreshPartyStage(store);
    return { partyAdvance: store.partySession };
  }
  if (matchesOp(op, query, "PartyPlayback") && store.partySession) {
    store.partySession.playback = {
      entryID: String(variables.entryID ?? store.partySession.current?.id ?? ""),
      state: variables.state === "paused" ? "paused" : "playing",
      positionMS: Number(variables.positionMS ?? 0),
      anchorAtMS: Date.now(),
      tempo: Number(variables.tempo ?? 1),
      pitchSemitones: Number(variables.pitchSemitones ?? 0),
    };
    refreshPartyStage(store);
    return { partyPlayback: store.partySession };
  }
  if (matchesOp(op, query, "PartyRemoveParticipant") && store.partySession) {
    const participantID = String(variables.participantID ?? "");
    store.partySession.participants = store.partySession.participants.filter(
      (p) => p.id !== participantID,
    );
    store.partySession.entries = store.partySession.entries
      .filter((e) => e.participantID !== participantID)
      .map((e, i) => ({ ...e, position: i + 1 }));
    refreshPartyStage(store);
    return { partyRemoveParticipant: store.partySession };
  }
  if (matchesOp(op, query, "PartyScreenRegister")) {
    const existing = store.partySession?.screens[0] ?? {
      id: "scr-popout",
      name: String(variables.name ?? "Stage Screen"),
      kind: variables.kind === "joined" ? "joined" : "popout",
      carrier: "local",
      lead: true,
      ticker: true,
      qrCorner: "bottom-right",
      muted: false,
      offsetMS: 0,
      rttMS: 2,
      reportedAt: new Date().toISOString(),
    };
    return { partyScreenRegister: existing };
  }
  if (matchesOp(op, query, "PartyScreenReport")) {
    return { partyScreenReport: true };
  }
  if (matchesOp(op, query, "PartyScreenDisplay") && store.partySession) {
    const screenID = String(variables.screenID ?? "");
    store.partySession.screens = store.partySession.screens.map((scr) =>
      scr.id === screenID
        ? {
            ...scr,
            qrCorner: (variables.qrCorner as typeof scr.qrCorner) ?? scr.qrCorner,
            muted: typeof variables.muted === "boolean" ? variables.muted : scr.muted,
          }
        : scr,
    );
    refreshPartyStage(store);
    return { partyScreenDisplay: store.partySession };
  }
  if (matchesOp(op, query, "PartyScreenTicker") && store.partySession) {
    const screenID = String(variables.screenID ?? "");
    store.partySession.screens = store.partySession.screens.map((scr) =>
      scr.id === screenID ? { ...scr, ticker: Boolean(variables.ticker) } : scr,
    );
    refreshPartyStage(store);
    return { partyScreenTicker: store.partySession };
  }
  if (matchesOp(op, query, "PartyScreenLead") && store.partySession) {
    const screenID = String(variables.screenID ?? "");
    store.partySession.screens = store.partySession.screens.map((scr) => ({
      ...scr,
      lead: scr.id === screenID,
    }));
    refreshPartyStage(store);
    return { partyScreenLead: store.partySession };
  }
  if (matchesOp(op, query, "PartyScreenDrop") && store.partySession) {
    const screenID = String(variables.screenID ?? "");
    store.partySession.screens = store.partySession.screens.filter((scr) => scr.id !== screenID);
    refreshPartyStage(store);
    return { partyScreenDrop: store.partySession };
  }
  if (matchesOp(op, query, "PartyScreenAddDisplay") && store.partySession) {
    const handle = String(variables.handle ?? "");
    const display = store.partySession.availableDisplays?.find((d) => d.handle === handle);
    const screen = {
      id: `scr-${handle}`,
      name: display?.displayName ?? "Player Display",
      kind: "joined" as const,
      carrier: "local" as const,
      lead: false,
      ticker: true,
      qrCorner: "off" as const,
      muted: true,
      offsetMS: 0,
      rttMS: 5,
      reportedAt: new Date().toISOString(),
      playerDisplay: true,
      playerDisplayHandle: handle,
    };
    store.partySession.screens = [...store.partySession.screens, screen];
    store.partySession.availableDisplays = store.partySession.availableDisplays?.map((d) =>
      d.handle === handle ? { ...d, joined: true } : d,
    );
    refreshPartyStage(store);
    return {
      partyScreenAddDisplay: {
        screen,
        session: store.partySession,
        coversLibraries: true,
        missingLibraryIDs: [],
      },
    };
  }

  // --- Watch Party (CORE-1677) -------------------------------------------
  if (matchesOp(op, query, "CreateWatchParty")) {
    return {
      createWatchParty: {
        partyID: "wp-1",
        content: String(variables.content ?? "film-meridian"),
        relaxed: Boolean(variables.relaxed),
        members: [{ displayName: "Russell", present: true }],
      },
    };
  }
  if (matchesOp(op, query, "InviteToWatchParty")) {
    const name = String(variables.displayName ?? "Elena");
    return {
      inviteToWatchParty: {
        partyID: String(variables.partyID ?? "wp-1"),
        content: "film-meridian",
        relaxed: true,
        members: [
          { displayName: "Russell", present: true },
          { displayName: name, present: false },
        ],
      },
    };
  }
  if (matchesOp(op, query, "AcceptWatchParty")) {
    return {
      acceptWatchParty: {
        partyID: String(variables.partyID ?? "wp-1"),
        item: "film-meridian",
        positionMS: 120_000,
        presentAtMS: Date.now(),
        degraded: false,
      },
    };
  }
  if (matchesOp(op, query, "IssueWatchPartyJoinCode")) {
    return {
      issueWatchPartyJoinCode: {
        partyID: String(variables.partyID ?? "wp-1"),
        code: "7K4M2P",
        expiresAtMS: Date.now() + 900_000,
      },
    };
  }
  if (matchesOp(op, query, "RevokeWatchPartyJoinCode")) {
    return {
      revokeWatchPartyJoinCode: {
        partyID: String(variables.partyID ?? "wp-1"),
        revoked: true,
      },
    };
  }
  if (matchesOp(op, query, "JoinWatchPartyByCode")) {
    return {
      joinWatchPartyByCode: {
        partyID: "wp-1",
        item: "film-meridian",
        positionMS: 120_000,
        presentAtMS: Date.now(),
        degraded: false,
      },
    };
  }
  if (
    matchesOp(op, query, "WatchPartyTransport") ||
    matchesOp(op, query, "DecideWatchPartyRequest")
  ) {
    return {
      watchPartyTransport: {
        item: String(variables.item ?? "film-meridian"),
        positionMS: Number(variables.positionMS ?? 120_000),
        presentAtMS: Date.now(),
      },
    };
  }
  if (matchesOp(op, query, "WatchPartyAutoSkip")) {
    return {
      watchPartyAutoSkip: {
        partyID: String(variables.partyID ?? "wp-1"),
        applied: true,
        item: String(variables.item ?? "film-meridian"),
        positionMS: Number(variables.positionMS ?? 120_000),
        presentAtMS: Date.now(),
      },
    };
  }
  if (matchesOp(op, query, "RequestWatchPartyTransport")) {
    return {
      requestWatchPartyTransport: {
        partyID: String(variables.partyID ?? "wp-1"),
        approved: true,
      },
    };
  }
  if (matchesOp(op, query, "ReportDrift")) {
    return {
      reportDrift: {
        groupID: String(variables.groupID ?? "wp-1"),
        action: "none",
        rate: 1,
      },
    };
  }
  if (matchesOp(op, query, "LeaveWatchParty")) {
    return {
      leaveWatchParty: {
        partyID: String(variables.partyID ?? "wp-1"),
      },
    };
  }

  // --- Live TV (CORE-3778) -----------------------------------------------
  if (matchesOp(op, query, "LiveSources")) {
    return { liveSources: store.liveSources };
  }
  if (matchesOp(op, query, "LiveSchedule")) {
    const libraryID = String(variables.libraryID ?? "lib-live");
    const fromMs = Date.parse(String(variables.from ?? "")) || Date.now() - 30 * 60_000;
    const toMs = Date.parse(String(variables.to ?? "")) || fromMs + 4 * 3600_000;
    if (store.state === "empty") {
      return {
        liveSchedule: {
          from: new Date(fromMs).toISOString(),
          to: new Date(toMs).toISOString(),
          truncated: false,
          slots: [],
        },
      };
    }
    return { liveSchedule: buildStoryLiveSchedule(libraryID, fromMs, toMs) };
  }

  // --- Remote / Cast & Ambient Slideshow (CORE-1678 / CORE-2989 / 2990) ---
  if (matchesOp(op, query, "PlayerDisplays")) {
    return { playerDisplays: store.playerDisplays };
  }
  if (matchesOp(op, query, "ProfileSessions")) {
    return {
      profileSessions:
        store.state === "empty"
          ? []
          : [
              {
                sessionID: "my-sess-2",
                deviceID: "dev-appletv",
                deviceName: "Living Room Apple TV",
                deviceRole: "viewer",
                current: false,
                mediaID: "film-meridian",
                title: "The Meridian Protocol",
                positionSeconds: 2940,
                durationSeconds: 8340,
              },
            ],
    };
  }
  if (matchesOp(op, query, "ControlSession")) {
    return {
      controlSession: {
        sessionID: String(variables.sessionID ?? ""),
        command: String(variables.command ?? ""),
      },
    };
  }
  if (matchesOp(op, query, "ControlRendererSession")) {
    return {
      controlRendererSession: {
        status: "APPLIED",
        sessionID: String(variables.sessionID ?? ""),
        command: String(variables.command ?? ""),
        revision: Number(variables.expectedRevision ?? 0) + 1,
      },
    };
  }
  if (matchesOp(op, query, "JoinGroup")) {
    return {
      joinGroup: {
        groupID: String(variables.groupID ?? "grp-ambient-1"),
      },
    };
  }
  if (matchesOp(op, query, "TransitionGroup") || matchesOp(op, query, "SlideAction")) {
    return {
      transitionGroup: {
        groupID: String(variables.groupID ?? "grp-ambient-1"),
        item: String(variables.item || store.photos[0]?.id || "photo-lofoten-dawn"),
        presentAtMS: Date.now(),
      },
    };
  }

  return {};
}

function resolveRestEndpoint(
  store: StoryMockStore,
  url: string,
  method: string,
  body: unknown,
): Response | undefined {
  const path = url.split("?")[0] ?? url;
  if (path === "/api/manifest" && method === "GET") {
    if (store.state === "empty") {
      return jsonResponse({ ...STORY_MANIFEST, libraries: [], navigation: [] });
    }
    return jsonResponse(STORY_MANIFEST);
  }
  if (path === "/api/compatibility") {
    return jsonResponse({ compatible: true, messageClass: "ok", minClientVersion: "1.0.0" });
  }
  if (path === "/api/setup") {
    return jsonResponse({ required: false, tokenRequired: false, securityMode: "home" });
  }
  if (path === "/api/web/oidc/status") {
    return jsonResponse({ enabled: false });
  }
  if (path === "/api/media/upload-grants") {
    return jsonResponse({ grants: [] });
  }
  if (path === "/api/events") {
    return createLiveEventStreamResponse();
  }
  if (path === "/api/group/calibrate") {
    const now = Date.now();
    return jsonResponse({ t2MS: now, t3MS: now });
  }
  if (path === "/api/playback-info") {
    const reqMediaID =
      typeof body === "object" && body !== null && "mediaID" in body
        ? String((body as { mediaID?: unknown }).mediaID ?? "kar-sodium-lamps")
        : "kar-sodium-lamps";
    return jsonResponse({
      mediaID: reqMediaID,
      mediaClass: "video",
      decision: "direct-play",
      streams: [{ kind: "direct-play", url: STORY_STAGE_WEBM_DATA_URI }],
      durationSeconds: 251,
      audioTracks: [],
      captionTracks: [],
      adjustment: { pitchShiftSemitones: 1, tempo: 1 },
    });
  }
  if (path === "/api/preview-info") {
    return jsonResponse({ assets: {} });
  }
  if (path === "/api/playback-prewarm") {
    return jsonResponse({ ok: true });
  }
  if (path.startsWith("/api/")) {
    return jsonResponse({ ok: true });
  }
  return undefined;
}

/**
 * Create a deterministic, stateful `fetch` implementation for Storybook stories
 * and jsdom tests. Intercepts `/api/graphql` and `/api/*` REST calls.
 */
export function createStoryMockFetch(options: CreateStoryMockFetchOptions = {}): typeof fetch {
  const state: StoryDataState = options.dataState ?? "populated";
  const store = createStoryMockStore(state);
  const customHandlers = options.mockHandlers ?? {};
  const fallbackFetch = options.baseFetch;

  const mockFetch = async (input: RequestInfo | URL, init?: RequestInit): Promise<Response> => {
    const rawUrl =
      typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
    const method = (
      init?.method ?? (input instanceof Request ? input.method : "GET")
    ).toUpperCase();
    const signal = init?.signal ?? (input instanceof Request ? input.signal : undefined);

    const parsedPath = rawUrl.startsWith("http")
      ? new URL(rawUrl).pathname
      : (rawUrl.split("?")[0] ?? rawUrl);
    const isApiRequest = parsedPath === "/api/graphql" || parsedPath.startsWith("/api/");

    if (!isApiRequest) {
      if (fallbackFetch) return fallbackFetch(input, init);
      return jsonResponse({ error: `Unmocked URL: ${rawUrl}` }, 404);
    }

    if (state === "loading") {
      // Event stream does not need to block forever on error/loading, or can remain pending cleanly.
      return pendingForever(signal);
    }

    let parsedBody: unknown;
    let query = "";
    let operationName: string | undefined;
    let variables: Record<string, unknown> = {};

    if (typeof init?.body === "string") {
      try {
        parsedBody = JSON.parse(init.body) as unknown;
      } catch {
        parsedBody = init.body;
      }
    }

    if (parsedPath === "/api/graphql" && typeof parsedBody === "object" && parsedBody !== null) {
      const gqlBody = parsedBody as {
        query?: unknown;
        operationName?: unknown;
        variables?: unknown;
      };
      query = typeof gqlBody.query === "string" ? gqlBody.query : "";
      operationName =
        typeof gqlBody.operationName === "string"
          ? gqlBody.operationName
          : extractOperationName(query);
      if (typeof gqlBody.variables === "object" && gqlBody.variables !== null) {
        variables = gqlBody.variables as Record<string, unknown>;
      }
    }

    const ctx: StoryMockHandlerContext = {
      state,
      store,
      url: rawUrl,
      method,
      query,
      operationName,
      variables,
      body: parsedBody,
    };

    const customHandler =
      (operationName ? customHandlers[operationName] : undefined) ??
      customHandlers[parsedPath] ??
      customHandlers["*"];

    if (customHandler) {
      const customResult = await customHandler(ctx);
      if (customResult !== undefined) {
        if (customResult instanceof Response) return customResult;
        if (
          parsedPath === "/api/graphql" &&
          typeof customResult === "object" &&
          customResult !== null &&
          !("data" in customResult) &&
          !("errors" in customResult)
        ) {
          return jsonResponse({ data: customResult });
        }
        return jsonResponse(customResult);
      }
    }

    if (state === "error") {
      if (parsedPath === "/api/graphql") {
        return jsonResponse(
          {
            errors: [
              {
                message: `Simulated server error for ${operationName ?? "GraphQL operation"}: upstream store unavailable`,
                extensions: { code: "UNAVAILABLE" },
              },
            ],
          },
          200,
        );
      }
      return jsonResponse({ error: `Simulated HTTP 503 for ${parsedPath}` }, 503);
    }

    if (parsedPath === "/api/graphql") {
      const data = resolveGraphQL(store, query, operationName, variables);
      return jsonResponse({ data }, 200);
    }

    const restResponse = resolveRestEndpoint(store, rawUrl, method, parsedBody);
    if (restResponse) return restResponse;

    return jsonResponse({ error: "Not found" }, 404);
  };

  Object.defineProperty(mockFetch, "__isStoryMockFetch", { value: true });
  return mockFetch as typeof fetch;
}
