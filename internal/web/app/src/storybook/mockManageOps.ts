import type {
  MediaUploadCommitResult,
  MediaUploadProposal,
  MediaUploadStatus,
  MediaUploadTarget,
} from "@/areas/manage/lib/mediaUpload";
import { CONVERT_JOB_KIND } from "@/areas/manage/lib/powertools";
import { KARAOKE_PLUGIN_ID } from "@/areas/viewer/lib/karaoke";
import type { ActivityRecord } from "@/lib/graphql/activity";
import type {
  ArtworkCandidate,
  BackupContentsInfo,
  BackupHistoryEntry,
  BackupKeyStatusInfo,
  BackupStatusInfo,
  BatchEditDiffInfo,
  BatchEditItemInput,
  BatchEditResultInfo,
  CollectionInfo,
  DuplicateCopySet,
  EntityFieldInfo,
  EntityRelationDetail,
  FeedSettingsInfo,
  FieldLockInfo,
  FolderEntryInfo,
  JobInfo,
  LibraryInfo,
  LibraryTypeInfo,
  MarkerInfo,
  MediaFileDetail,
  MediaRelationDetail,
  MetadataExportInfo,
  NavOverrideHistoryInfo,
  NavOverrideInfo,
  ScheduleInfo,
  SeedFolderInfo,
  SmartCollectionInfo,
  StagedRestoreInfo,
  SubscriptionInfo,
  TagInfo,
  TagTargetType,
  TrashEntry,
  WatcherStatusInfo,
} from "@/lib/graphql/types";
import {
  createBackdropSvgDataUri,
  createPosterSvgDataUri,
  STORY_ADMIN_PROFILES,
  STORY_BACKUP_HISTORY,
  STORY_BACKUP_KEY_STATUS,
  STORY_BACKUP_STATUS,
  STORY_FILMS,
  STORY_KARAOKE_SONGS,
  STORY_LIBRARIES,
  STORY_MANIFEST,
  STORY_MEDIA_DETAILS,
  STORY_MEDIA_FILES,
  STORY_PEOPLE,
  STORY_SESSION,
  STORY_SUBSCRIPTIONS,
} from "./fixtures";
import type { StoryMockHandler, StoryMockHandlerContext, StoryMockStore } from "./mockApi";

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function clone<T>(value: T): T {
  if (typeof structuredClone === "function") {
    return structuredClone(value);
  }
  return JSON.parse(JSON.stringify(value)) as T;
}

function matchesOp(opName: string | undefined, query: string, needle: string): boolean {
  if (opName?.toLowerCase() === needle.toLowerCase()) return true;
  return new RegExp(`\\b${needle}\\b`).test(query);
}

// ---------------------------------------------------------------------------
// Manage-Specific Offline Fixtures
// ---------------------------------------------------------------------------

export const STORY_KARAOKE_LIBRARY: LibraryInfo = {
  id: "lib-karaoke",
  title: "Karaoke Stage",
  pluginID: KARAOKE_PLUGIN_ID,
  previewClips: false,
  showOnHome: true,
  restricted: false,
  roots: ["/media/karaoke"],
  icon: "music",
  defaultIcon: "music",
  mediaClasses: ["audio", "video"],
  capabilities: ["metadata", "lyrics"],
  sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T04:15:00Z" },
};

export const STORY_MANAGE_LIBRARIES: LibraryInfo[] = [...STORY_LIBRARIES, STORY_KARAOKE_LIBRARY];

export const STORY_MANAGE_TAGS: TagInfo[] = [
  {
    id: "tag-format",
    name: "Mastering & Format",
    createdAt: "2026-11-10T10:00:00Z",
    updatedAt: "2026-12-10T12:00:00Z",
    assignmentCount: 2,
  },
  {
    id: "tag-4k-hdr",
    name: "4K HDR10+",
    parentTagID: "tag-format",
    createdAt: "2026-11-12T10:00:00Z",
    updatedAt: "2026-12-12T08:00:00Z",
    assignmentCount: 14,
  },
  {
    id: "tag-directors-cut",
    name: "Director's Cut",
    parentTagID: "tag-format",
    createdAt: "2026-11-14T10:00:00Z",
    updatedAt: "2026-12-12T09:00:00Z",
    assignmentCount: 6,
  },
  {
    id: "tag-festival",
    name: "Festival Selection",
    createdAt: "2026-11-20T14:00:00Z",
    updatedAt: "2026-12-14T11:00:00Z",
    assignmentCount: 9,
  },
  {
    id: "tag-commentary",
    name: "Director Commentary",
    createdAt: "2026-11-22T16:30:00Z",
    updatedAt: "2026-12-13T18:00:00Z",
    assignmentCount: 4,
  },
  {
    id: "tag-legacy-dvd",
    name: "Legacy DVD Rip",
    trashedAt: "2026-12-08T15:20:00Z",
    createdAt: "2026-10-05T09:00:00Z",
    updatedAt: "2026-12-08T15:20:00Z",
    assignmentCount: 0,
  },
];

export const STORY_MANAGE_COLLECTIONS: CollectionInfo[] = [
  {
    id: "mcol-arctic",
    libraryID: "lib-films",
    name: "Arctic & Orbital Cinema",
    sortOrder: 0,
    createdAt: "2026-11-01T12:00:00Z",
    updatedAt: "2026-12-14T09:00:00Z",
    memberCount: 2,
    members: [
      { mediaID: "film-meridian", sortOrder: 0, addedAt: "2026-11-01T12:05:00Z" },
      { mediaID: "film-harbor", sortOrder: 1, addedAt: "2026-11-05T15:20:00Z" },
    ],
  },
  {
    id: "mcol-orbital-cuts",
    libraryID: "lib-films",
    parentID: "mcol-arctic",
    name: "Orbital Telemetry Cuts",
    sortOrder: 1,
    createdAt: "2026-11-18T14:00:00Z",
    updatedAt: "2026-12-12T10:30:00Z",
    memberCount: 1,
    members: [{ mediaID: "film-ferry", sortOrder: 0, addedAt: "2026-11-18T14:15:00Z" }],
  },
  {
    id: "mcol-noir-slate",
    libraryID: "lib-films",
    name: "Nordic Restoration Slate",
    sortOrder: 2,
    createdAt: "2026-12-01T11:00:00Z",
    updatedAt: "2026-12-14T16:40:00Z",
    memberCount: 2,
    members: [
      { mediaID: "film-harbor", sortOrder: 0, addedAt: "2026-12-01T11:05:00Z" },
      { mediaID: "film-meridian", sortOrder: 1, addedAt: "2026-12-03T08:15:00Z" },
    ],
  },
  {
    id: "mcol-winter-archive",
    libraryID: "lib-films",
    name: "2025 Winter Showcase",
    sortOrder: 3,
    trashedAt: "2026-12-10T18:00:00Z",
    createdAt: "2025-12-01T10:00:00Z",
    updatedAt: "2026-12-10T18:00:00Z",
    memberCount: 1,
    members: [{ mediaID: "film-meridian", sortOrder: 0, addedAt: "2025-12-01T10:05:00Z" }],
  },
];

export const STORY_SMART_COLLECTIONS: SmartCollectionInfo[] = [
  {
    id: "scol-uhd-cinema",
    libraryID: "lib-films",
    name: "4K HDR Cinema",
    sourceExpr: 'year >= 2024 && tag == "4K HDR10+"',
    sortExpr: "year desc, title asc",
    createdAt: "2026-11-15T10:00:00Z",
  },
  {
    id: "scol-festival-picks",
    libraryID: "lib-films",
    name: "Festival & Award Picks",
    sourceExpr: 'tag == "Festival Selection"',
    sortExpr: "addedAt desc",
    createdAt: "2026-11-28T16:45:00Z",
  },
];

export const STORY_MEDIA_RELATIONS: Record<
  string,
  { extraOf: MediaRelationDetail[]; editionOf: MediaRelationDetail[] }
> = {
  "film-meridian": {
    extraOf: [
      {
        relation: "extra-of",
        media: {
          id: "film-harbor",
          title: "Harbor of Glass — Scoring Session Featurette",
          summary: "Behind-the-scenes acoustic recording with the Bergen chamber ensemble.",
          year: 2024,
          favorited: false,
        },
      },
    ],
    editionOf: [
      {
        relation: "edition-of",
        media: {
          id: "film-ferry",
          title: "The Meridian Protocol (Director's Workprint)",
          summary: "Uncompressed festival workprint with alternate telemetry score.",
          year: 2026,
          favorited: false,
        },
      },
    ],
  },
};

export const STORY_ENTITY_RELATIONS: Record<string, EntityRelationDetail[]> = {
  "show-northern-array": [
    {
      relation: "contains-episode",
      targetKind: "media",
      sortOrder: 0,
      attributes: { sequence: "1", index: "1" },
      media: STORY_MEDIA_DETAILS["film-meridian"],
    },
    {
      relation: "contains-episode",
      targetKind: "media",
      sortOrder: 1,
      attributes: { sequence: "1", index: "2" },
      media: STORY_MEDIA_DETAILS["film-harbor"],
    },
  ],
  "col-arctic-cinema": [
    {
      relation: "includes-item",
      targetKind: "media",
      sortOrder: 0,
      attributes: {},
      media: STORY_MEDIA_DETAILS["film-meridian"],
    },
    {
      relation: "includes-item",
      targetKind: "media",
      sortOrder: 1,
      attributes: {},
      media: STORY_MEDIA_DETAILS["film-harbor"],
    },
    {
      relation: "related-person",
      targetKind: "entity",
      sortOrder: 2,
      attributes: {},
      entity: STORY_PEOPLE["person-elena"],
    },
  ],
};

export const STORY_MANAGE_MARKERS: Record<string, MarkerInfo[]> = {
  "film-meridian": [
    {
      id: "mk-1",
      mediaID: "film-meridian",
      title: "Cold Open: Svalbard Listening Post",
      startSeconds: 0,
      endSeconds: 185,
      segmentKind: "",
      tags: ["prologue", "svalbard"],
    },
    {
      id: "mk-2",
      mediaID: "film-meridian",
      title: "Opening Titles",
      startSeconds: 185,
      endSeconds: 262,
      segmentKind: "intro",
      tags: ["titles"],
    },
    {
      id: "mk-3",
      mediaID: "film-meridian",
      title: "Orbital Relay Docking",
      startSeconds: 2940,
      endSeconds: 3240,
      segmentKind: "",
      tags: ["setpiece", "hdr-demo"],
    },
    {
      id: "mk-4",
      mediaID: "film-meridian",
      title: "End Credits",
      startSeconds: 8040,
      endSeconds: 8340,
      segmentKind: "credits",
      tags: ["credits"],
    },
  ],
};

export const STORY_TRASHED_MARKERS: Record<string, MarkerInfo[]> = {
  "film-meridian": [
    {
      id: "mk-trash-1",
      mediaID: "film-meridian",
      title: "Previously on Meridian (Draft Recap)",
      startSeconds: 12,
      endSeconds: 58,
      segmentKind: "recap",
      tags: ["draft"],
      trashedAt: "2026-12-13T17:15:00Z",
    },
  ],
};

export const STORY_NAV_OVERRIDE: NavOverrideInfo = {
  hiddenNodeIDs: ["nav-music"],
  nodeOrder: ["home", "nav-films", "nav-series", "nav-music"],
  nodeLabelOverrides: {
    "nav-films": { en: "Feature Cinema" },
  },
  themeAccentColor: "#D4A338",
  layoutSectionOverrides: {
    "layout-home": {
      hiddenSectionIDs: [],
      sectionOrder: ["home-hero", "home-continue"],
    },
  },
};

export const STORY_NAV_OVERRIDE_HISTORY: NavOverrideHistoryInfo[] = [
  {
    id: 12,
    scope: "server",
    data: clone(STORY_NAV_OVERRIDE),
    createdAt: "2026-12-14T20:15:00Z",
  },
  {
    id: 11,
    scope: "server",
    data: {
      hiddenNodeIDs: [],
      nodeOrder: ["home", "nav-films", "nav-series", "nav-music"],
      nodeLabelOverrides: { "nav-films": { en: "Feature Cinema" } },
      themeAccentColor: "",
      layoutSectionOverrides: {},
    },
    createdAt: "2026-12-11T14:40:00Z",
  },
];

export const STORY_TRASH_ENTRIES: TrashEntry[] = [
  {
    id: "trash-film-cam-cut",
    title: "The Meridian Protocol (Cam Workprint)",
    trashedAt: "2026-12-12T10:15:00Z",
  },
  {
    id: "trash-ep-duplicate",
    title: "Northern Array S01E01 (720p Broadcast)",
    trashedAt: "2026-11-01T08:30:00Z",
  },
  {
    id: "trash-merged-uhd-rip",
    title: "Harbor of Glass (1080p WebDL)",
    trashedAt: "2026-12-14T06:45:00Z",
    mergedInto: {
      batchID: "merge-batch-412",
      survivorID: "film-harbor",
      survivorTitle: "Harbor of Glass",
      mergedAt: "2026-12-14T06:45:00Z",
    },
  },
];

export const STORY_DUPLICATE_COPIES: DuplicateCopySet[] = [
  {
    mediaID: "film-meridian",
    title: "The Meridian Protocol",
    libraryID: "lib-films",
    copies: [
      {
        path: "/media/cinema/The Meridian Protocol (2026)/The.Meridian.Protocol.2026.2160p.Remux.mkv",
        sizeBytes: 38_420_000_000,
        label: "2160p Remux",
      },
      {
        path: "/media/cinema/The Meridian Protocol (2026)/The.Meridian.Protocol.2026.2160p.Archive.mkv",
        sizeBytes: 38_420_000_000,
        label: "2160p Archive",
      },
    ],
  },
];

export const STORY_ACTIVITY_RECORDS: ActivityRecord[] = [
  {
    id: "act-101",
    occurredAt: "2026-12-14T19:20:00Z",
    action: "media.trash",
    reversible: true,
    profileID: "prof-russell",
    targetType: "media",
    targetID: "trash-film-cam-cut",
    libraryID: "lib-films",
  },
  {
    id: "act-102",
    occurredAt: "2026-12-14T06:45:00Z",
    action: "media.merge",
    reversible: false,
    systemActor: "scan",
    targetType: "media",
    targetID: "film-harbor",
    libraryID: "lib-films",
  },
  {
    id: "act-103",
    occurredAt: "2026-12-09T03:00:00Z",
    action: "trash.purge",
    reversible: false,
    profileID: "prof-russell",
    targetType: "trash",
  },
];

export const STORY_SCHEDULES: ScheduleInfo[] = [
  {
    id: "scan:lib-films",
    jobKind: "scan",
    enabled: true,
    orphaned: false,
    nextDue: "2026-12-15T18:00:00Z",
    lastEnqueued: "2026-12-15T12:00:00Z",
    trigger: { kind: "every", n: 6, unit: "hours", weekday: 0, hour: 0, minute: 0 },
  },
  {
    id: "playback-precompute:lib-music",
    jobKind: "playback-precompute",
    enabled: true,
    orphaned: false,
    nextDue: "2026-12-16T03:00:00Z",
    lastEnqueued: "2026-12-15T03:00:00Z",
    trigger: { kind: "daily", n: 1, unit: "days", weekday: 0, hour: 3, minute: 0 },
  },
  {
    id: "backup:nightly",
    jobKind: "backup",
    enabled: true,
    orphaned: false,
    nextDue: "2026-12-20T02:00:00Z",
    lastEnqueued: "2026-12-13T02:00:00Z",
    trigger: { kind: "weekly", n: 1, unit: "weeks", weekday: 0, hour: 2, minute: 0 },
  },
  {
    id: "scan:lib-retired-nas",
    jobKind: "scan",
    enabled: false,
    orphaned: true,
    nextDue: "",
    lastEnqueued: "2026-11-28T04:00:00Z",
    trigger: { kind: "daily", n: 1, unit: "days", weekday: 0, hour: 4, minute: 0 },
  },
];

export const STORY_WATCHER_STATUS: WatcherStatusInfo[] = [
  { libraryID: "lib-films", title: "Cinema", state: "watching" },
  { libraryID: "lib-series", title: "Series", state: "watching" },
  { libraryID: "lib-music", title: "Lossless Audio", state: "available" },
  {
    libraryID: "lib-docs",
    title: "Field Archives",
    state: "unavailable",
    reason: "Network share does not emit inotify events",
  },
];

export const STORY_CONVERT_JOBS: JobInfo[] = [
  {
    id: "job-convert-101",
    kind: CONVERT_JOB_KIND,
    status: "running",
    error: "",
    progress: {
      current: 68,
      total: 100,
      unit: "%",
      message: "Transcoding Meridian.Protocol.2026.avi → H.264 MP4",
    },
    target: {
      libraryID: "lib-films",
      libraryTitle: "Cinema",
      root: "/media/cinema",
      backfill: false,
    },
  },
  {
    id: "job-convert-102",
    kind: CONVERT_JOB_KIND,
    status: "queued",
    error: "",
    progress: {
      current: 0,
      total: 100,
      unit: "%",
      message: "Queued: Studio.Tape.Session.flac → AAC M4A",
    },
    target: {
      libraryID: "lib-music",
      libraryTitle: "Lossless Audio",
      root: "/media/flac",
      backfill: false,
    },
  },
  {
    id: "job-convert-103",
    kind: CONVERT_JOB_KIND,
    status: "succeeded",
    error: "",
    progress: {
      current: 100,
      total: 100,
      unit: "%",
      message: "Harbor.of.Glass.2024.mov → HEVC MP4",
    },
    target: {
      libraryID: "lib-films",
      libraryTitle: "Cinema",
      root: "/media/cinema",
      backfill: false,
    },
  },
];

export const STORY_FEED_SETTINGS: FeedSettingsInfo = {
  viewerFollowAllowed: true,
  defaultDownloadPolicy: "latest",
  defaultLatestN: 3,
  directoryCredentialSupported: true,
  directoryCredentialConfigured: true,
  directoryProvider: "Podcast Index",
};

export const STORY_MANAGE_SUBSCRIPTIONS: SubscriptionInfo[] = [
  ...STORY_SUBSCRIPTIONS.map((sub) => ({
    ...sub,
    libraryID: "lib-music",
  })),
  {
    id: "sub-orbital-telemetry",
    libraryID: "lib-music",
    feedURL: "https://feeds.beamfall.example/orbital-telemetry.xml",
    title: "Orbital Telemetry Dispatch",
    root: "/media/podcasts/orbital-telemetry",
    retentionKind: "keep-last-n",
    retentionN: 10,
    downloadPolicy: "latest",
    downloadLatestN: 3,
    entryCount: 148,
    downloadedCount: 10,
    catalogBytes: 4_850_000_000,
    lastPolledAt: "2026-12-05T09:00:00Z",
    failingSince: "2026-12-05T10:00:00Z",
    nextPollAt: "2026-12-15T15:00:00Z",
    healthStatus: "warning",
    lastErrorClass: "timeout",
    followers: 2,
  },
];

export const STORY_MANAGE_BACKUP_STATUS: BackupStatusInfo = {
  ...STORY_BACKUP_STATUS,
  backupFailedBanner: true,
  lastFailure: {
    at: "2026-12-14T03:15:00Z",
    failureClass: "destination-full",
    set: "bak-20261214",
  },
  lastDrill: {
    at: "2026-12-01T14:20:00Z",
    verified: true,
    set: "bak-20261214",
    reason: "",
  },
};

export const STORY_MANAGE_BACKUP_KEY_STATUS: BackupKeyStatusInfo = {
  ...STORY_BACKUP_KEY_STATUS,
  pending: true,
  daysLeft: 15,
};

export const STORY_MANAGE_BACKUP_HISTORY: BackupHistoryEntry[] = [
  ...STORY_BACKUP_HISTORY.map((entry) => ({
    ...entry,
    directory: `/media/backups/${entry.directory}`,
    keyFingerprint: "sha256:8c4a..e901",
  })),
  {
    directory: "/media/backups/bak-20261212",
    createdAt: "2026-12-12T04:00:00Z",
    sizeBytes: 46_120_000,
    valid: false,
    error: "checksum mismatch on engagement.db",
    keyFingerprint: "sha256:2d19..f440",
    keyState: "archived",
  },
];

export const STORY_SEED_FOLDERS: SeedFolderInfo[] = [
  {
    libraryID: "lib-music",
    folder: "/media/podcasts/orbital-telemetry",
    state: "pending",
    proposedFeedURL: "https://feeds.example.org/orbital-telemetry.xml",
    proposedTitle: "Orbital Telemetry Dispatch",
    subscriptionID: "",
    fileCount: 24,
    matchedCount: 22,
    unmatchedCount: 2,
    duplicateCount: 0,
  },
  {
    libraryID: "lib-music",
    folder: "/media/podcasts/field-notes",
    state: "accepted",
    proposedFeedURL: "https://feeds.example.org/field-notes.xml",
    proposedTitle: "Field Notes Radio",
    subscriptionID: "sub-field",
    fileCount: 15,
    matchedCount: 15,
    unmatchedCount: 0,
    duplicateCount: 0,
  },
];

export const STORY_LIBRARY_TYPES: LibraryTypeInfo[] = [
  {
    pluginID: "beamfall.rss",
    id: "feeds",
    displayName: { en: "Podcasts & Feeds" },
    setup: {
      kind: "feed",
      folders: { min: 0, max: 1 },
      fields: [
        {
          name: "directoryKey",
          type: "secret",
          label: { en: "Directory Credential" },
          required: false,
          secret: true,
          advanced: false,
          credential: {
            ref: "podcast-index",
            scope: "server",
            configured: true,
            status: "configured",
          },
        },
      ],
    },
  },
];

export const STORY_SERVER_FOLDER_TREE: FolderEntryInfo = {
  name: "media",
  path: "/media",
  kind: "folder",
  size: 0,
  modifiedAt: "2026-12-15T04:00:00Z",
  children: [
    {
      name: "podcasts",
      path: "/media/podcasts",
      kind: "folder",
      size: 0,
      modifiedAt: "2026-12-14T18:00:00Z",
      children: [
        {
          name: "orbital-telemetry",
          path: "/media/podcasts/orbital-telemetry",
          kind: "folder",
          size: 0,
          modifiedAt: "2026-12-14T18:00:00Z",
        },
        {
          name: "nordic-cinema-digest",
          path: "/media/podcasts/nordic-cinema-digest",
          kind: "folder",
          size: 0,
          modifiedAt: "2026-12-13T10:00:00Z",
        },
      ],
    },
    {
      name: "backups",
      path: "/media/backups",
      kind: "folder",
      size: 0,
      modifiedAt: "2026-12-15T03:00:00Z",
    },
  ],
};

export const STORY_BACKUP_CONTENTS: BackupContentsInfo = {
  createdAt: "2026-12-15T03:00:00Z",
  createdBy: "beamfall-core 0.9.4",
  reason: "scheduled-nightly",
  restoreInstructionsVersion: 2,
  supportedRestoreInstructionsVersion: 2,
  databases: [
    {
      name: "library.db",
      database: "library",
      schemaVersion: 42,
      supportedSchemaVersion: 42,
      sizeBytes: 184_200_000,
    },
    {
      name: "engagement.db",
      database: "engagement",
      schemaVersion: 19,
      supportedSchemaVersion: 19,
      sizeBytes: 34_800_000,
    },
  ],
  operationalFiles: ["nav-override.json", "theme-default.json"],
  libraryRootCount: 5,
  compatible: true,
  refusal: "",
};

export const STORY_STAGED_RESTORE: StagedRestoreInfo = {
  staged: false,
  stagedAt: "",
  envelope: "",
  replaceIdentity: false,
  contents: null,
  lastResult: {
    appliedAt: "2026-11-28T04:12:00Z",
    ok: true,
    error: "",
    rollbackCopy: "/var/lib/beamfall/rollback-2026-11-28",
    backupCreatedAt: "2026-11-28T03:00:00Z",
  },
};

export const STORY_METADATA_EXPORT: MetadataExportInfo = {
  schema: "beamfall.export/v2",
  exportedAt: "2026-12-15T11:45:00Z",
  libraries: STORY_MANAGE_LIBRARIES,
  media: STORY_FILMS,
  entities: Object.values(STORY_PEOPLE),
  relations: STORY_ENTITY_RELATIONS["show-northern-array"],
  mediaLinks: STORY_MEDIA_RELATIONS["film-meridian"].editionOf,
  collections: STORY_MANAGE_COLLECTIONS,
};

const KARAOKE_SONGBOOK_META: Record<
  string,
  {
    brand: string;
    disc: string;
    track: string;
    artist: string;
    cls: string;
    lang: string;
    ext: string;
  }
> = {
  "kar-amber-wave": {
    brand: "SF",
    disc: "SF412",
    track: "01",
    artist: "The Harbor Lights",
    cls: "cdg",
    lang: "en",
    ext: "cdg",
  },
  "kar-bergen-ferry": {
    brand: "DK",
    disc: "DK092",
    track: "04",
    artist: "Klara Vester",
    cls: "lrc",
    lang: "en",
    ext: "mp3",
  },
  "kar-channel-fourteen": {
    brand: "SC",
    disc: "SC8812",
    track: "11",
    artist: "Maren & Jon",
    cls: "ultrastar",
    lang: "en",
    ext: "mp4",
  },
  "kar-dockside-choir": {
    brand: "CB",
    disc: "CB6041",
    track: "07",
    artist: "Oslo Brass Ensemble",
    cls: "video",
    lang: "en",
    ext: "mp4",
  },
  "kar-fjord-echo": {
    brand: "PHM",
    disc: "PHM108",
    track: "02",
    artist: "Siren Quartet",
    cls: "cdg",
    lang: "no",
    ext: "cdg",
  },
  "kar-midnight-relay": {
    brand: "ZOOM",
    disc: "ZM204",
    track: "09",
    artist: "Astrid Lind",
    cls: "lrc",
    lang: "sv",
    ext: "flac",
  },
  "kar-sodium-lamps": {
    brand: "SC",
    disc: "SC9104",
    track: "05",
    artist: "The Harbor Lights",
    cls: "ultrastar",
    lang: "en",
    ext: "mp4",
  },
  "kar-winter-frequency": {
    brand: "DK",
    disc: "DK115",
    track: "14",
    artist: "Nordic Choir",
    cls: "video",
    lang: "en",
    ext: "mkv",
  },
};

function buildKaraokeFields(id: string): EntityFieldInfo[] {
  const m = KARAOKE_SONGBOOK_META[id];
  if (!m) return [];
  return [
    { name: "brand", type: "string", value: m.brand, label: "Brand" },
    { name: "disc-id", type: "string", value: m.disc, label: "Disc" },
    { name: "track", type: "string", value: m.track, label: "Track" },
    { name: "artist", type: "string", value: m.artist, label: "Artist" },
    { name: "language", type: "string", value: m.lang, label: "Language" },
    { name: "class", type: "string", value: m.cls, label: "Format" },
  ];
}

function buildKaraokeFiles(id: string): MediaFileDetail[] {
  const song = STORY_KARAOKE_SONGS.find((s) => s.id === id);
  const m = KARAOKE_SONGBOOK_META[id];
  if (!song || !m) return [];
  return [
    {
      mediaID: id,
      path: `/media/karaoke/${m.disc}-${m.track} - ${m.artist} - ${song.title}.${m.ext}`,
      contentFingerprint: `sha256:${id}`,
      versionLabel: m.cls.toUpperCase(),
      partOrdinal: 1,
    },
  ];
}

// ---------------------------------------------------------------------------
// Per-Story Mutable State & Handler Factory
// ---------------------------------------------------------------------------

interface ManageMockState {
  tags: TagInfo[];
  tagAssignments: Record<string, string[]>;
  collections: CollectionInfo[];
  smartCollections: SmartCollectionInfo[];
  mediaRelations: Record<
    string,
    { extraOf: MediaRelationDetail[]; editionOf: MediaRelationDetail[] }
  >;
  entityRelations: Record<string, EntityRelationDetail[]>;
  markers: Record<string, MarkerInfo[]>;
  trashedMarkers: Record<string, MarkerInfo[]>;
  navOverride: NavOverrideInfo;
  navHistory: NavOverrideHistoryInfo[];
  trash: TrashEntry[];
  duplicates: DuplicateCopySet[];
  activity: ActivityRecord[];
  schedules: ScheduleInfo[];
  watchers: WatcherStatusInfo[];
  jobs: JobInfo[];
  subscriptions: SubscriptionInfo[];
  feedSettings: FeedSettingsInfo;
  seeds: SeedFolderInfo[];
  backupStatus: BackupStatusInfo;
  backupKeyStatus: BackupKeyStatusInfo;
  backupHistory: BackupHistoryEntry[];
  stagedRestore: StagedRestoreInfo;
  fieldLocks: Record<string, FieldLockInfo[]>;
  artworkCandidates: Record<string, ArtworkCandidate[]>;
  operatorOrdinals: Record<string, { sequence: string; index: number } | null>;
  karaokeFields: Record<string, EntityFieldInfo[]>;
  profiles: typeof STORY_ADMIN_PROFILES;
  subtitleLanguages: string[];
  uploads: Map<string, MediaUploadStatus>;
  nextSeq: number;
}

function createInitialManageState(ctx: StoryMockHandlerContext): ManageMockState {
  const empty = ctx.state === "empty";

  const karaokeFields: Record<string, EntityFieldInfo[]> = {};
  for (const song of STORY_KARAOKE_SONGS) {
    karaokeFields[song.id] = buildKaraokeFields(song.id);
  }

  return {
    tags: empty ? [] : clone(STORY_MANAGE_TAGS),
    tagAssignments: {
      "media:film-meridian": ["tag-4k-hdr", "tag-festival"],
      "media:film-harbor": ["tag-directors-cut", "tag-commentary"],
      "entity:show-northern-array": ["tag-4k-hdr"],
    },
    collections: empty ? [] : clone(STORY_MANAGE_COLLECTIONS),
    smartCollections: empty ? [] : clone(STORY_SMART_COLLECTIONS),
    mediaRelations: empty ? {} : clone(STORY_MEDIA_RELATIONS),
    entityRelations: empty ? {} : clone(STORY_ENTITY_RELATIONS),
    markers: empty ? {} : clone(STORY_MANAGE_MARKERS),
    trashedMarkers: empty ? {} : clone(STORY_TRASHED_MARKERS),
    navOverride: empty
      ? {
          hiddenNodeIDs: [],
          nodeOrder: [],
          nodeLabelOverrides: {},
          themeAccentColor: "",
          layoutSectionOverrides: {},
        }
      : clone(STORY_NAV_OVERRIDE),
    navHistory: empty ? [] : clone(STORY_NAV_OVERRIDE_HISTORY),
    trash: empty ? [] : clone(STORY_TRASH_ENTRIES),
    duplicates: empty ? [] : clone(STORY_DUPLICATE_COPIES),
    activity: empty ? [] : clone(STORY_ACTIVITY_RECORDS),
    schedules: empty ? [] : clone(STORY_SCHEDULES),
    watchers: empty ? [] : clone(STORY_WATCHER_STATUS),
    jobs: empty ? [] : clone(STORY_CONVERT_JOBS),
    subscriptions: empty ? [] : clone(STORY_MANAGE_SUBSCRIPTIONS),
    feedSettings: clone(STORY_FEED_SETTINGS),
    seeds: empty ? [] : clone(STORY_SEED_FOLDERS),
    backupStatus: clone(STORY_MANAGE_BACKUP_STATUS),
    backupKeyStatus: clone(STORY_MANAGE_BACKUP_KEY_STATUS),
    backupHistory: empty ? [] : clone(STORY_MANAGE_BACKUP_HISTORY),
    stagedRestore: clone(STORY_STAGED_RESTORE),
    fieldLocks: {
      "film-meridian": [
        { field: "title", locked: true },
        { field: "sortTitle", locked: false },
        { field: "year", locked: true },
        { field: "summary", locked: false },
      ],
      "film-harbor": [
        { field: "title", locked: false },
        { field: "sortTitle", locked: false },
        { field: "year", locked: false },
        { field: "summary", locked: false },
      ],
    },
    artworkCandidates: {
      "film-meridian:poster": [
        {
          id: "cand-poster-1",
          slot: "poster",
          applied: true,
          pluginID: "tmdb-metadata",
          scraperID: "tmdb-film",
          previewURL: "",
        },
        {
          id: "cand-poster-2",
          slot: "poster",
          applied: false,
          pluginID: "fanart-tv",
          scraperID: "fanart-poster",
          previewURL: "",
        },
        {
          id: "cand-poster-3",
          slot: "poster",
          applied: false,
          pluginID: "local-sidecar",
          scraperID: "poster.jpg",
          previewURL: "",
        },
      ],
      "film-meridian:backdrop": [
        {
          id: "cand-backdrop-1",
          slot: "backdrop",
          applied: true,
          pluginID: "tmdb-metadata",
          scraperID: "tmdb-backdrop",
          previewURL: "",
        },
        {
          id: "cand-backdrop-2",
          slot: "backdrop",
          applied: false,
          pluginID: "fanart-tv",
          scraperID: "fanart-bg",
          previewURL: "",
        },
      ],
      "film-meridian:thumb": [
        {
          id: "cand-thumb-1",
          slot: "thumb",
          applied: false,
          pluginID: "ffmpeg-thumb",
          scraperID: "frame-0042",
          previewURL: "",
        },
      ],
    },
    operatorOrdinals: {
      "film-meridian": { sequence: "Meridian Saga", index: 1 },
    },
    karaokeFields,
    profiles: clone(STORY_ADMIN_PROFILES),
    subtitleLanguages: [...(STORY_SESSION.subtitleLanguages ?? ["en", "fr"])],
    uploads: new Map(),
    nextSeq: 100,
  };
}

function getManageState(
  storeMap: WeakMap<StoryMockStore, ManageMockState>,
  ctx: StoryMockHandlerContext,
): ManageMockState {
  let s = storeMap.get(ctx.store);
  if (!s) {
    s = createInitialManageState(ctx);
    storeMap.set(ctx.store, s);
  }
  return s;
}

function handleManageGraphQL(
  ctx: StoryMockHandlerContext,
  ms: ManageMockState,
): Record<string, unknown> | undefined {
  const op = ctx.operationName;
  const q = ctx.query ?? "";
  const v = ctx.variables;

  // --- Libraries & Songbook ------------------------------------------------
  if (matchesOp(op, q, "Libraries")) {
    return { libraries: ctx.state === "empty" ? [] : STORY_MANAGE_LIBRARIES };
  }
  if (matchesOp(op, q, "MediaFields")) {
    const id = String(v.mediaID ?? "");
    if (id in ms.karaokeFields) {
      return { mediaFields: ms.karaokeFields[id] };
    }
    return undefined;
  }
  if (matchesOp(op, q, "MediaFiles")) {
    const id = String(v.mediaID ?? "");
    if (id in KARAOKE_SONGBOOK_META) {
      return { mediaFiles: buildKaraokeFiles(id) };
    }
    const files = STORY_MEDIA_FILES[id];
    if (files) return { mediaFiles: files };
    return {
      mediaFiles: [
        {
          mediaID: id || "film-meridian",
          path: "/media/cinema/The Meridian Protocol (2026)/The.Meridian.Protocol.2026.2160p.mkv",
          contentFingerprint: "sha256:9f82c1e7",
          versionLabel: "2160p UHD HDR",
          partOrdinal: 1,
        },
      ],
    };
  }
  if (matchesOp(op, q, "BatchEditPreview")) {
    const items = Array.isArray(v.items) ? (v.items as BatchEditItemInput[]) : [];
    const diffs: BatchEditDiffInfo[] = items.map((item) => {
      const song = STORY_KARAOKE_SONGS.find((s) => s.id === item.mediaID);
      const currentFields = ms.karaokeFields[item.mediaID] ?? [];
      return {
        mediaID: item.mediaID,
        libraryID: "lib-karaoke",
        title: song?.title ?? item.mediaID,
        field: item.field,
        old: currentFields.find((cf) => cf.name === item.field)?.value ?? "",
        new: item.value,
        error: "",
      };
    });
    return { batchEditPreview: diffs };
  }
  if (matchesOp(op, q, "BatchEditApply")) {
    const items = Array.isArray(v.items) ? (v.items as BatchEditItemInput[]) : [];
    const results: BatchEditResultInfo[] = items.map((item) => {
      const fields = ms.karaokeFields[item.mediaID];
      if (fields) {
        const existing = fields.find((f) => f.name === item.field);
        if (existing) existing.value = item.value;
        else fields.push({ name: item.field, type: "string", value: item.value });
      }
      return { mediaID: item.mediaID, field: item.field, ok: true, error: "" };
    });
    return { batchEditApply: results };
  }

  // --- Metadata, Field Locks, Ordinal, Artwork -----------------------------
  if (matchesOp(op, q, "MediaMetadata")) {
    const mediaID = String(v.mediaID ?? "film-meridian");
    const detail = ctx.store.mediaDetails[mediaID] ?? STORY_MEDIA_DETAILS[mediaID];
    const locks = ms.fieldLocks[mediaID] ?? [
      { field: "title", locked: true },
      { field: "sortTitle", locked: false },
      { field: "year", locked: false },
      { field: "summary", locked: false },
    ];
    return {
      mediaMetadata: {
        mediaID,
        title: detail?.title ?? "The Meridian Protocol",
        sortTitle: detail?.title ? `${detail.title}` : "Meridian Protocol, The",
        summary: detail?.summary ?? "Archived film metadata.",
        year: detail?.year ?? 2026,
        refreshable: true,
        locks,
        operatorOrdinal: mediaID in ms.operatorOrdinals ? ms.operatorOrdinals[mediaID] : null,
      },
    };
  }
  if (matchesOp(op, q, "ClearMediaOrdinal")) {
    const mediaID = String(v.mediaID ?? "");
    ms.operatorOrdinals[mediaID] = null;
    return { clearMediaOrdinal: true };
  }
  if (matchesOp(op, q, "MediaFieldLocks")) {
    const mediaID = String(v.mediaID ?? "");
    return {
      mediaFieldLocks:
        ms.fieldLocks[mediaID] ??
        (ctx.state === "empty"
          ? []
          : [
              { field: "title", locked: true },
              { field: "sortTitle", locked: false },
              { field: "year", locked: true },
              { field: "summary", locked: false },
            ]),
    };
  }
  if (matchesOp(op, q, "SetMediaFieldLock")) {
    const mediaID = String(v.mediaID ?? "film-meridian");
    const field = String(v.field ?? "title");
    const locked = Boolean(v.locked);
    const current = ms.fieldLocks[mediaID] ?? [
      { field: "title", locked: true },
      { field: "sortTitle", locked: false },
      { field: "year", locked: false },
      { field: "summary", locked: false },
    ];
    const next = current.some((l) => l.field === field)
      ? current.map((l) => (l.field === field ? { ...l, locked } : l))
      : [...current, { field, locked }];
    ms.fieldLocks[mediaID] = next;
    return { setMediaFieldLock: next };
  }
  if (matchesOp(op, q, "ArtworkCandidates")) {
    const mediaID = String(v.mediaID ?? "film-meridian");
    const slot = String(v.slot ?? "poster");
    if (ctx.state === "empty") return { artworkCandidates: [] };
    const key = `${mediaID}:${slot}`;
    const list = ms.artworkCandidates[key] ?? [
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
        pluginID: "fanart-tv",
        scraperID: `fanart-${slot}`,
        previewURL: "",
      },
    ];
    ms.artworkCandidates[key] = list;
    return { artworkCandidates: list };
  }
  if (matchesOp(op, q, "PinArtworkCandidate")) {
    const mediaID = String(v.mediaID ?? "film-meridian");
    const slot = String(v.slot ?? "poster");
    const candidateID = String(v.candidateID ?? "");
    const key = `${mediaID}:${slot}`;
    const list = ms.artworkCandidates[key] ?? [];
    let pinned: ArtworkCandidate = {
      id: candidateID,
      slot,
      applied: true,
      pluginID: "tmdb-metadata",
      scraperID: "tmdb-film",
      previewURL: "",
    };
    ms.artworkCandidates[key] = list.map((c) => {
      const updated = { ...c, applied: c.id === candidateID };
      if (updated.applied) pinned = updated;
      return updated;
    });
    return { pinArtworkCandidate: pinned };
  }

  // --- Curation (MediaRelations / EntityRelations) -------------------------
  if (matchesOp(op, q, "MediaRelations")) {
    const mediaID = String(v.mediaID ?? "");
    const rel = String(v.relation ?? "extra-of");
    const entry = ms.mediaRelations[mediaID];
    if (!entry) return { mediaRelations: [] };
    return { mediaRelations: rel === "edition-of" ? entry.editionOf : entry.extraOf };
  }
  if (matchesOp(op, q, "LinkMediaRelation")) {
    const fromID = String(v.fromMediaID ?? "");
    const rel = String(v.relation ?? "extra-of") as "extra-of" | "edition-of";
    const toID = String(v.toMediaID ?? "");
    const fromMedia = ctx.store.mediaDetails[fromID] ?? {
      id: fromID,
      title: fromID,
      year: 2026,
      favorited: false,
    };
    const bucket = (ms.mediaRelations[toID] ??= { extraOf: [], editionOf: [] });
    const list = rel === "edition-of" ? bucket.editionOf : bucket.extraOf;
    if (!list.some((r) => r.media.id === fromID)) {
      list.push({ relation: rel, media: fromMedia });
    }
    return { linkMediaRelation: { relation: rel, sourceID: fromID, targetID: toID } };
  }
  if (matchesOp(op, q, "EntityRelations")) {
    const entityID = String(v.entityID ?? "");
    const offset = Number(v.offset ?? 0);
    if (offset > 0) return { entityRelations: [] };
    return { entityRelations: ms.entityRelations[entityID] ?? [] };
  }
  if (matchesOp(op, q, "UpsertEntityRelation")) {
    const fromID = String(v.fromEntityID ?? "");
    const relation = String(v.relation ?? "");
    const toEntityID = v.toEntityID ? String(v.toEntityID) : null;
    const toMediaID = v.toMediaID ? String(v.toMediaID) : null;
    const position = typeof v.position === "number" ? v.position : 0;
    const rows = [...(ms.entityRelations[fromID] ?? [])];
    const targetID = toEntityID ?? toMediaID ?? "";
    const existingIdx = rows.findIndex(
      (r) =>
        r.relation === relation &&
        (r.targetKind === "entity" ? r.entity?.id : r.media?.id) === targetID,
    );
    const sameRel = rows.filter((r) => r.relation === relation);
    const otherRel = rows.filter((r) => r.relation !== relation);
    if (existingIdx >= 0) {
      const row = rows[existingIdx];
      const inRel = sameRel.filter((r) => r !== row);
      const clamped = Math.max(0, Math.min(inRel.length, position));
      inRel.splice(clamped, 0, row);
      ms.entityRelations[fromID] = [...otherRel, ...inRel.map((r, i) => ({ ...r, sortOrder: i }))];
    } else if (targetID) {
      const added: EntityRelationDetail = toEntityID
        ? {
            relation,
            targetKind: "entity",
            sortOrder: sameRel.length,
            attributes: {},
            entity: ctx.store.entities[toEntityID] ?? {
              id: toEntityID,
              kind: "person",
              title: toEntityID,
              artworkSlots: {
                poster: createPosterSvgDataUri(toEntityID, "Entity", toEntityID),
                backdrop: createBackdropSvgDataUri(toEntityID, "", toEntityID),
              },
              fields: [],
            },
          }
        : {
            relation,
            targetKind: "media",
            sortOrder: sameRel.length,
            attributes: {},
            media: ctx.store.mediaDetails[toMediaID ?? ""] ?? {
              id: targetID,
              title: targetID,
              favorited: false,
            },
          };
      ms.entityRelations[fromID] = [...rows, added];
    }
    return {
      upsertEntityRelation: { relation, sourceID: fromID, targetID },
    };
  }

  // --- Collections & Smart Collections -------------------------------------
  if (matchesOp(op, q, "SmartCollections")) {
    const libraryID = String(v.libraryID ?? "lib-films");
    return {
      smartCollections: ms.smartCollections.filter((s) => s.libraryID === libraryID),
    };
  }
  if (matchesOp(op, q, "CreateSmartCollection")) {
    const created: SmartCollectionInfo = {
      id: `scol-${++ms.nextSeq}`,
      libraryID: String(v.libraryID ?? "lib-films"),
      name: String(v.name ?? "New Smart Collection"),
      sourceExpr: String(v.sourceExpr ?? ""),
      sortExpr: String(v.sortExpr ?? ""),
      createdAt: new Date().toISOString(),
    };
    ms.smartCollections.push(created);
    return { createSmartCollection: created };
  }
  if (matchesOp(op, q, "UpdateSmartCollection")) {
    const id = String(v.id ?? "");
    let updated: SmartCollectionInfo | undefined;
    ms.smartCollections = ms.smartCollections.map((s): SmartCollectionInfo => {
      if (s.id !== id) return s;
      updated = {
        ...s,
        name: typeof v.name === "string" ? v.name : s.name,
        sourceExpr: typeof v.sourceExpr === "string" ? v.sourceExpr : s.sourceExpr,
        sortExpr: typeof v.sortExpr === "string" ? v.sortExpr : s.sortExpr,
      };
      return updated;
    });
    return { updateSmartCollection: updated ?? ms.smartCollections[0] };
  }
  if (matchesOp(op, q, "DeleteSmartCollection")) {
    const id = String(v.id ?? "");
    const target = ms.smartCollections.find((s) => s.id === id);
    ms.smartCollections = ms.smartCollections.filter((s) => s.id !== id);
    return {
      deleteSmartCollection: target ?? {
        id,
        libraryID: "lib-films",
        name: "",
        sourceExpr: "",
        sortExpr: "",
      },
    };
  }
  if (matchesOp(op, q, "Collections")) {
    const libraryID = String(v.libraryID ?? "lib-films");
    const includeTrashed = Boolean(v.includeTrashed);
    return {
      collections: ms.collections.filter(
        (c) => c.libraryID === libraryID && (includeTrashed || !c.trashedAt),
      ),
    };
  }
  if (matchesOp(op, q, "CreateCollection")) {
    const created: CollectionInfo = {
      id: `mcol-${++ms.nextSeq}`,
      libraryID: String(v.libraryID ?? "lib-films"),
      parentID: typeof v.parentID === "string" ? v.parentID : undefined,
      name: String(v.name ?? "New Collection"),
      sortOrder: typeof v.sortOrder === "number" ? v.sortOrder : ms.collections.length,
      memberCount: 0,
      members: [],
      createdAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
    };
    ms.collections.push(created);
    return { createCollection: created };
  }
  if (matchesOp(op, q, "UpdateCollection")) {
    const id = String(v.id ?? "");
    let updated: CollectionInfo | undefined;
    ms.collections = ms.collections.map((c) => {
      if (c.id !== id) return c;
      updated = {
        ...c,
        name: typeof v.name === "string" ? v.name : c.name,
        sortOrder: typeof v.sortOrder === "number" ? v.sortOrder : c.sortOrder,
        parentID:
          v.parentID === null
            ? undefined
            : typeof v.parentID === "string"
              ? v.parentID
              : c.parentID,
        updatedAt: new Date().toISOString(),
      };
      return updated;
    });
    return { updateCollection: updated ?? ms.collections[0] };
  }
  if (matchesOp(op, q, "DeleteCollection")) {
    const id = String(v.id ?? "");
    let updated: CollectionInfo | undefined;
    ms.collections = ms.collections.map((c) => {
      if (c.id !== id) return c;
      updated = { ...c, trashedAt: new Date().toISOString() };
      return updated;
    });
    return { deleteCollection: updated ?? ms.collections[0] };
  }
  if (matchesOp(op, q, "RestoreCollection")) {
    const id = String(v.id ?? "");
    let updated: CollectionInfo | undefined;
    ms.collections = ms.collections.map((c) => {
      if (c.id !== id) return c;
      const { trashedAt: _removed, ...rest } = c;
      updated = rest;
      return updated;
    });
    return { restoreCollection: updated ?? ms.collections[0] };
  }
  if (matchesOp(op, q, "AddCollectionMedia")) {
    const id = String(v.collectionID ?? "");
    const mediaIDs = Array.isArray(v.mediaIDs) ? (v.mediaIDs as string[]) : [];
    let updated: CollectionInfo | undefined;
    ms.collections = ms.collections.map((c) => {
      if (c.id !== id) return c;
      const existing = new Set(c.members.map((m) => m.mediaID));
      const added = mediaIDs
        .filter((mid) => !existing.has(mid))
        .map((mid, idx) => ({
          mediaID: mid,
          sortOrder: c.members.length + idx,
          addedAt: new Date().toISOString(),
        }));
      const members = [...c.members, ...added];
      updated = { ...c, members, memberCount: members.length };
      return updated;
    });
    return { addCollectionMedia: updated ?? ms.collections[0] };
  }
  if (matchesOp(op, q, "RemoveCollectionMedia")) {
    const id = String(v.collectionID ?? "");
    const removeSet = new Set(Array.isArray(v.mediaIDs) ? (v.mediaIDs as string[]) : []);
    let updated: CollectionInfo | undefined;
    ms.collections = ms.collections.map((c) => {
      if (c.id !== id) return c;
      const members = c.members
        .filter((m) => !removeSet.has(m.mediaID))
        .map((m, i) => ({ ...m, sortOrder: i }));
      updated = { ...c, members, memberCount: members.length };
      return updated;
    });
    return { removeCollectionMedia: updated ?? ms.collections[0] };
  }
  if (matchesOp(op, q, "ReorderCollectionMedia")) {
    const id = String(v.collectionID ?? "");
    const order = Array.isArray(v.mediaIDs) ? (v.mediaIDs as string[]) : [];
    let updated: CollectionInfo | undefined;
    ms.collections = ms.collections.map((c) => {
      if (c.id !== id) return c;
      const byID = new Map(c.members.map((m) => [m.mediaID, m]));
      const members = order
        .map((mid, idx) => {
          const m = byID.get(mid);
          return m ? { ...m, sortOrder: idx } : null;
        })
        .filter((m): m is NonNullable<typeof m> => m !== null);
      updated = { ...c, members, memberCount: members.length };
      return updated;
    });
    return { reorderCollectionMedia: updated ?? ms.collections[0] };
  }

  // --- Markers -------------------------------------------------------------
  if (matchesOp(op, q, "TrashedMarkers")) {
    const mediaID = String(v.mediaID ?? "");
    return { trashedMarkers: ms.trashedMarkers[mediaID] ?? [] };
  }
  if (matchesOp(op, q, "Markers")) {
    const mediaID = String(v.mediaID ?? "");
    if (mediaID in ms.markers) {
      return { markers: ms.markers[mediaID] };
    }
    return undefined;
  }
  if (matchesOp(op, q, "CreateMarker")) {
    const mediaID = String(v.mediaID ?? "film-meridian");
    const created: MarkerInfo = {
      id: `mk-${++ms.nextSeq}`,
      mediaID,
      title: typeof v.title === "string" ? v.title : "New Marker",
      startSeconds: Number(v.startSeconds ?? 0),
      endSeconds: typeof v.endSeconds === "number" ? v.endSeconds : undefined,
      segmentKind: typeof v.segmentKind === "string" ? v.segmentKind : "",
      tags: Array.isArray(v.tags) ? (v.tags as string[]) : [],
    };
    ms.markers[mediaID] = [...(ms.markers[mediaID] ?? []), created];
    return { createMarker: created };
  }
  if (matchesOp(op, q, "UpdateMarker")) {
    const markerID = String(v.markerID ?? "");
    let updated: MarkerInfo | undefined;
    for (const [mid, list] of Object.entries(ms.markers)) {
      ms.markers[mid] = list.map((m) => {
        if (m.id !== markerID) return m;
        updated = {
          ...m,
          title: typeof v.title === "string" ? v.title : m.title,
          startSeconds: typeof v.startSeconds === "number" ? v.startSeconds : m.startSeconds,
          endSeconds:
            v.endSeconds === null
              ? undefined
              : typeof v.endSeconds === "number"
                ? v.endSeconds
                : m.endSeconds,
          segmentKind: typeof v.segmentKind === "string" ? v.segmentKind : m.segmentKind,
          tags: Array.isArray(v.tags) ? (v.tags as string[]) : m.tags,
        };
        return updated;
      });
    }
    return { updateMarker: updated ?? { id: markerID, mediaID: "", startSeconds: 0, tags: [] } };
  }
  if (matchesOp(op, q, "DeleteMarker")) {
    const markerID = String(v.markerID ?? "");
    let removed: MarkerInfo | undefined;
    for (const [mid, list] of Object.entries(ms.markers)) {
      const hit = list.find((m) => m.id === markerID);
      if (hit) {
        ms.markers[mid] = list.filter((m) => m.id !== markerID);
        removed = { ...hit, trashedAt: new Date().toISOString() };
        ms.trashedMarkers[mid] = [removed, ...(ms.trashedMarkers[mid] ?? [])];
      }
    }
    return { deleteMarker: removed ?? { id: markerID, mediaID: "", startSeconds: 0, tags: [] } };
  }
  if (matchesOp(op, q, "RestoreMarker")) {
    const markerID = String(v.markerID ?? "");
    let restored: MarkerInfo | undefined;
    for (const [mid, list] of Object.entries(ms.trashedMarkers)) {
      const hit = list.find((m) => m.id === markerID);
      if (hit) {
        ms.trashedMarkers[mid] = list.filter((m) => m.id !== markerID);
        const { trashedAt: _t, ...live } = hit;
        restored = live;
        ms.markers[mid] = [...(ms.markers[mid] ?? []), restored];
      }
    }
    return { restoreMarker: restored ?? { id: markerID, mediaID: "", startSeconds: 0, tags: [] } };
  }

  // --- NavOverride ---------------------------------------------------------
  if (matchesOp(op, q, "NavOverrideHistory")) {
    const limit = Number(v.limit ?? 20);
    return { navOverrideHistory: ms.navHistory.slice(0, limit) };
  }
  if (matchesOp(op, q, "NavOverride")) {
    return { navOverride: ms.navOverride };
  }
  if (matchesOp(op, q, "SetNavOverride")) {
    ms.navOverride = {
      hiddenNodeIDs: Array.isArray(v.hiddenNodeIDs)
        ? (v.hiddenNodeIDs as string[])
        : ms.navOverride.hiddenNodeIDs,
      nodeOrder: Array.isArray(v.nodeOrder) ? (v.nodeOrder as string[]) : ms.navOverride.nodeOrder,
      nodeLabelOverrides:
        v.nodeLabelOverrides && typeof v.nodeLabelOverrides === "object"
          ? (v.nodeLabelOverrides as Record<string, Record<string, string>>)
          : ms.navOverride.nodeLabelOverrides,
      themeAccentColor:
        typeof v.themeAccentColor === "string"
          ? v.themeAccentColor
          : ms.navOverride.themeAccentColor,
      layoutSectionOverrides:
        v.layoutSectionOverrides && typeof v.layoutSectionOverrides === "object"
          ? (v.layoutSectionOverrides as NavOverrideInfo["layoutSectionOverrides"])
          : ms.navOverride.layoutSectionOverrides,
    };
    ms.navHistory.unshift({
      id: ++ms.nextSeq,
      scope: "server",
      data: clone(ms.navOverride),
      createdAt: new Date().toISOString(),
    });
    return { setNavOverride: ms.navOverride };
  }
  if (matchesOp(op, q, "ResetNavOverride")) {
    ms.navOverride = {
      hiddenNodeIDs: [],
      nodeOrder: [],
      nodeLabelOverrides: {},
      themeAccentColor: "",
      layoutSectionOverrides: {},
    };
    ms.navHistory.unshift({
      id: ++ms.nextSeq,
      scope: "server",
      data: clone(ms.navOverride),
      createdAt: new Date().toISOString(),
    });
    return { resetNavOverride: ms.navOverride };
  }
  if (matchesOp(op, q, "RestoreNavOverride")) {
    const historyID = Number(v.historyID ?? 0);
    const snap = ms.navHistory.find((h) => h.id === historyID);
    if (snap) {
      ms.navOverride = clone(snap.data);
      ms.navHistory.unshift({
        id: ++ms.nextSeq,
        scope: "server",
        data: clone(ms.navOverride),
        createdAt: new Date().toISOString(),
      });
    }
    return { restoreNavOverride: ms.navOverride };
  }

  // --- Tags ----------------------------------------------------------------
  if (matchesOp(op, q, "Tags")) {
    const includeTrashed = Boolean(v.includeTrashed);
    return { tags: includeTrashed ? ms.tags : ms.tags.filter((t) => !t.trashedAt) };
  }
  if (matchesOp(op, q, "TagAssignments")) {
    const targetType = String(v.targetType ?? "media") as TagTargetType;
    const targetID = String(v.targetID ?? "");
    const ids = ms.tagAssignments[`${targetType}:${targetID}`] ?? [];
    return {
      tagAssignments: {
        targetType,
        targetID,
        libraryID: "lib-films",
        tags: ms.tags.filter((t) => !t.trashedAt && ids.includes(t.id)),
      },
    };
  }
  if (matchesOp(op, q, "CreateTag")) {
    const now = new Date().toISOString();
    const created: TagInfo = {
      id: `tag-${++ms.nextSeq}`,
      name: String(v.name ?? "New Tag"),
      parentTagID: typeof v.parentTagID === "string" ? v.parentTagID : undefined,
      createdAt: now,
      updatedAt: now,
      assignmentCount: 0,
    };
    ms.tags.push(created);
    return { createTag: created };
  }
  if (matchesOp(op, q, "UpdateTag")) {
    const tagID = String(v.tagID ?? "");
    let updated: TagInfo | undefined;
    ms.tags = ms.tags.map((t) => {
      if (t.id !== tagID) return t;
      updated = {
        ...t,
        name: String(v.name ?? t.name),
        parentTagID: typeof v.parentTagID === "string" ? v.parentTagID : undefined,
        updatedAt: new Date().toISOString(),
      };
      return updated;
    });
    return { updateTag: updated ?? ms.tags[0] };
  }
  if (matchesOp(op, q, "DeleteTag")) {
    const tagID = String(v.tagID ?? "");
    let updated: TagInfo | undefined;
    ms.tags = ms.tags.map((t) => {
      if (t.id !== tagID) return t;
      updated = { ...t, trashedAt: new Date().toISOString() };
      return updated;
    });
    return { deleteTag: updated ?? ms.tags[0] };
  }
  if (matchesOp(op, q, "RestoreTag")) {
    const tagID = String(v.tagID ?? "");
    let updated: TagInfo | undefined;
    ms.tags = ms.tags.map((t) => {
      if (t.id !== tagID) return t;
      const { trashedAt: _tr, ...rest } = t;
      updated = rest;
      return updated;
    });
    return { restoreTag: updated ?? ms.tags[0] };
  }
  if (matchesOp(op, q, "AssignTag")) {
    const tagID = String(v.tagID ?? "");
    const targetType = String(v.targetType ?? "media") as TagTargetType;
    const targetID = String(v.targetID ?? "");
    const key = `${targetType}:${targetID}`;
    const list = ms.tagAssignments[key] ?? [];
    if (!list.includes(tagID)) ms.tagAssignments[key] = [...list, tagID];
    return {
      assignTag: {
        targetType,
        targetID,
        libraryID: "lib-films",
        tags: ms.tags.filter((t) => !t.trashedAt && ms.tagAssignments[key].includes(t.id)),
      },
    };
  }
  if (matchesOp(op, q, "UnassignTag")) {
    const tagID = String(v.tagID ?? "");
    const targetType = String(v.targetType ?? "media") as TagTargetType;
    const targetID = String(v.targetID ?? "");
    const key = `${targetType}:${targetID}`;
    ms.tagAssignments[key] = (ms.tagAssignments[key] ?? []).filter((id) => id !== tagID);
    return {
      unassignTag: {
        targetType,
        targetID,
        libraryID: "lib-films",
        tags: ms.tags.filter((t) => !t.trashedAt && ms.tagAssignments[key].includes(t.id)),
      },
    };
  }
  if (matchesOp(op, q, "BulkAssignTags")) {
    const tagIDs = Array.isArray(v.tagIDs) ? (v.tagIDs as string[]) : [];
    const targetType = String(v.targetType ?? "media") as TagTargetType;
    const targetIDs = Array.isArray(v.targetIDs) ? (v.targetIDs as string[]) : [];
    const mode = String(v.mode ?? "add");
    for (const tid of targetIDs) {
      const key = `${targetType}:${tid}`;
      const existing = ms.tagAssignments[key] ?? [];
      if (mode === "replace") {
        ms.tagAssignments[key] = [...tagIDs];
      } else if (mode === "remove") {
        ms.tagAssignments[key] = existing.filter((id) => !tagIDs.includes(id));
      } else {
        ms.tagAssignments[key] = [...new Set([...existing, ...tagIDs])];
      }
    }
    return {
      bulkAssignTags: {
        affected: targetIDs.length,
        tags: ms.tags.filter((t) => tagIDs.includes(t.id)),
      },
    };
  }

  // --- Trash & Activity ----------------------------------------------------
  if (matchesOp(op, q, "TrashList")) {
    return { trashList: ms.trash };
  }
  if (matchesOp(op, q, "RestoreMedia")) {
    const mediaID = String(v.mediaID ?? "");
    ms.trash = ms.trash.filter((t) => t.id !== mediaID);
    return { restoreMedia: ms.trash };
  }
  if (matchesOp(op, q, "UndoVersionMerge") || matchesOp(op, q, "UndoBatch")) {
    const batchID = String(v.batchID ?? "");
    ms.trash = ms.trash.filter((t) => t.mergedInto?.batchID !== batchID);
    return { undoBatch: { batchID, kind: "version-merge", affected: 1 } };
  }
  if (matchesOp(op, q, "DuplicateCopies")) {
    return { duplicateCopies: ms.duplicates };
  }
  if (matchesOp(op, q, "PurgeTrash")) {
    const beforeMs = Date.parse(String(v.before ?? "")) || Date.now();
    const beforeCount = ms.trash.length;
    ms.trash = ms.trash.filter((t) => {
      const ts = Date.parse(t.trashedAt);
      return Number.isNaN(ts) || ts >= beforeMs;
    });
    return { purgeTrash: { affected: beforeCount - ms.trash.length } };
  }
  if (matchesOp(op, q, "ActivityRecords")) {
    const limit = Number(v.limit ?? 50);
    const offset = Number(v.offset ?? 0);
    return { activityLog: ms.activity.slice(offset, offset + limit) };
  }

  // --- Operations & Convert Jobs -------------------------------------------
  if (matchesOp(op, q, "Jobs")) {
    return { jobs: ms.jobs };
  }
  if (matchesOp(op, q, "Schedules")) {
    return { schedules: ms.schedules };
  }
  if (matchesOp(op, q, "UpdateSchedule")) {
    const id = String(v.id ?? "");
    let updated: ScheduleInfo | undefined;
    ms.schedules = ms.schedules.map((s) => {
      if (s.id !== id) return s;
      updated = {
        ...s,
        enabled: typeof v.enabled === "boolean" ? v.enabled : s.enabled,
        trigger:
          v.trigger && typeof v.trigger === "object"
            ? { ...s.trigger, ...(v.trigger as Partial<ScheduleInfo["trigger"]>) }
            : s.trigger,
      };
      return updated;
    });
    return { updateSchedule: updated ?? ms.schedules[0] };
  }
  if (matchesOp(op, q, "WatcherStatus")) {
    return { watcherStatus: ms.watchers };
  }

  // --- Subscriptions & Feeds -----------------------------------------------
  if (matchesOp(op, q, "Subscriptions")) {
    const libraryID = String(v.libraryID ?? "");
    return {
      subscriptions: ms.subscriptions.filter((sub) => !libraryID || sub.libraryID === libraryID),
    };
  }
  if (matchesOp(op, q, "FeedSettings")) {
    return { feedSettings: ms.feedSettings };
  }
  if (matchesOp(op, q, "SetFeedSettings")) {
    ms.feedSettings = {
      ...ms.feedSettings,
      viewerFollowAllowed:
        typeof v.viewerFollowAllowed === "boolean"
          ? v.viewerFollowAllowed
          : ms.feedSettings.viewerFollowAllowed,
      defaultDownloadPolicy:
        typeof v.defaultDownloadPolicy === "string"
          ? v.defaultDownloadPolicy
          : ms.feedSettings.defaultDownloadPolicy,
      defaultLatestN:
        typeof v.defaultLatestN === "number" ? v.defaultLatestN : ms.feedSettings.defaultLatestN,
    };
    return { setFeedSettings: ms.feedSettings };
  }
  if (matchesOp(op, q, "SetFeedDirectoryCredential")) {
    const key = String(v.key ?? "");
    const secret = String(v.secret ?? "");
    ms.feedSettings = {
      ...ms.feedSettings,
      directoryCredentialConfigured: Boolean(key && secret),
    };
    return { setFeedDirectoryCredential: ms.feedSettings };
  }
  if (matchesOp(op, q, "LibraryTypes")) {
    return { libraryTypes: STORY_LIBRARY_TYPES };
  }
  if (matchesOp(op, q, "SubscriptionSeedFolders")) {
    const libraryID = String(v.libraryID ?? "");
    return {
      subscriptionSeedFolders: ms.seeds.filter((s) => !libraryID || s.libraryID === libraryID),
    };
  }
  if (matchesOp(op, q, "AcceptSubscriptionSeedFolder")) {
    const folder = String(v.folder ?? "");
    let updated: SeedFolderInfo | undefined;
    ms.seeds = ms.seeds.map((s) => {
      if (s.folder !== folder) return s;
      updated = { ...s, state: "accepted", subscriptionID: `sub-${++ms.nextSeq}` };
      return updated;
    });
    return { acceptSubscriptionSeedFolder: updated ?? ms.seeds[0] };
  }
  if (matchesOp(op, q, "SkipSubscriptionSeedFolder")) {
    const folder = String(v.folder ?? "");
    let updated: SeedFolderInfo | undefined;
    ms.seeds = ms.seeds.map((s) => {
      if (s.folder !== folder) return s;
      updated = { ...s, state: "skipped" };
      return updated;
    });
    return { skipSubscriptionSeedFolder: updated ?? ms.seeds[0] };
  }
  if (matchesOp(op, q, "SeedSubscriptionFolder")) {
    return { seedSubscriptionFolder: { id: `job-seed-${++ms.nextSeq}`, status: "queued" } };
  }
  if (matchesOp(op, q, "BrowseServerFolders")) {
    return { browseServerFolders: STORY_SERVER_FOLDER_TREE };
  }
  if (matchesOp(op, q, "RefreshSubscription")) {
    const id = String(v.id ?? "");
    const sub = ms.subscriptions.find((s) => s.id === id);
    return {
      refreshSubscription: {
        id,
        title: sub?.title ?? "Feed",
        healthStatus: sub?.healthStatus ?? "ok",
        lastErrorClass: sub?.lastErrorClass ?? null,
        failingSince: sub?.failingSince ?? null,
        nextPollAt: new Date(Date.now() + 3600_000).toISOString(),
      },
    };
  }
  if (matchesOp(op, q, "RefreshAllSubscriptions")) {
    return { refreshAllSubscriptions: { refreshed: ms.subscriptions.length } };
  }
  if (matchesOp(op, q, "SetSubscriptionDownloadPolicy")) {
    const id = String(v.id ?? "");
    const downloadPolicy = String(v.downloadPolicy ?? "latest");
    const downloadLatestN = typeof v.latestN === "number" ? v.latestN : 3;
    ms.subscriptions = ms.subscriptions.map((s) =>
      s.id === id ? { ...s, downloadPolicy, downloadLatestN } : s,
    );
    return { setSubscriptionDownloadPolicy: { id, downloadPolicy, downloadLatestN } };
  }
  if (matchesOp(op, q, "SetSubscriptionRetention")) {
    const id = String(v.id ?? "");
    const retentionKind = String(v.kind ?? "keep-all");
    const retentionN = typeof v.n === "number" ? v.n : null;
    ms.subscriptions = ms.subscriptions.map((s) =>
      s.id === id ? { ...s, retentionKind, retentionN } : s,
    );
    return { setSubscriptionRetention: { id, retentionKind, retentionN } };
  }
  if (matchesOp(op, q, "RemoveSubscription")) {
    const id = String(v.id ?? "");
    ms.subscriptions = ms.subscriptions.filter((s) => s.id !== id);
    return { removeSubscription: { id } };
  }
  if (matchesOp(op, q, "AddSubscription")) {
    const id = `sub-${++ms.nextSeq}`;
    const created: SubscriptionInfo = {
      id,
      libraryID: String(v.libraryID ?? "lib-music"),
      feedURL: String(v.feedURL ?? "https://feeds.example.org/new.xml"),
      title: "New Subscribed Feed",
      root: typeof v.root === "string" && v.root ? v.root : "/media/podcasts/new-feed",
      retentionKind: "keep-all",
      retentionN: null,
      downloadPolicy: typeof v.downloadPolicy === "string" ? v.downloadPolicy : "latest",
      downloadLatestN: typeof v.latestN === "number" ? v.latestN : 3,
      entryCount: 12,
      downloadedCount: 3,
      catalogBytes: 420_000_000,
      healthStatus: "ok",
      lastPolledAt: new Date().toISOString(),
      nextPollAt: new Date(Date.now() + 7200_000).toISOString(),
      followers: 1,
    };
    ms.subscriptions.push(created);
    return { addSubscription: { id } };
  }

  // --- Backup & Export -----------------------------------------------------
  if (matchesOp(op, q, "BackupKeyStatus")) {
    return { backupKeyStatus: ms.backupKeyStatus };
  }
  if (matchesOp(op, q, "RevealBackupKey")) {
    return {
      revealBackupKey: {
        escrowID: "escrow-demo-1",
        backupKey: "beamfall-demo-key-not-a-real-secret-7a9f",
        expiresAt: ms.backupKeyStatus.expiresAt || "2026-12-30T00:00:00Z",
        daysLeft: ms.backupKeyStatus.daysLeft || 15,
      },
    };
  }
  if (matchesOp(op, q, "AcknowledgeBackupKey")) {
    ms.backupKeyStatus = { pending: false, expiresAt: "", daysLeft: 0 };
    return { acknowledgeBackupKey: ms.backupKeyStatus };
  }
  if (matchesOp(op, q, "BackupStatus")) {
    return { backupStatus: ms.backupStatus };
  }
  if (matchesOp(op, q, "AcknowledgeBackupBanner")) {
    const banner = String(v.banner ?? "");
    ms.backupStatus = {
      ...ms.backupStatus,
      backupFailedBanner: banner === "backup-failed" ? false : ms.backupStatus.backupFailedBanner,
      integrityFailedBanner:
        banner === "integrity-failed" ? false : ms.backupStatus.integrityFailedBanner,
    };
    return { acknowledgeBackupBanner: ms.backupStatus };
  }
  if (matchesOp(op, q, "SetBackupUpgradeGate")) {
    ms.backupStatus = {
      ...ms.backupStatus,
      upgradeGate: String(v.gate ?? "soft") === "hard" ? "hard" : "soft",
    };
    return { setBackupUpgradeGate: ms.backupStatus };
  }
  if (matchesOp(op, q, "VerifyBackupNow")) {
    const drill = {
      at: new Date().toISOString(),
      verified: true,
      set: "set-2026-12-15",
      reason: "",
      backupCreatedAt: "2026-12-15T03:00:00Z",
      databases: 2,
      libraries: 5,
      durationMs: 410,
    };
    ms.backupStatus = {
      ...ms.backupStatus,
      lastDrill: { at: drill.at, verified: true, set: drill.set, reason: "" },
    };
    return { verifyBackupNow: drill };
  }
  if (matchesOp(op, q, "BackupHistory")) {
    return { backupHistory: ms.backupHistory };
  }
  if (matchesOp(op, q, "Backup") && q.includes("mutation")) {
    const dest = String(v.dest ?? "/media/backups");
    const dir = `${dest.replace(/\/$/, "")}/set-2026-12-15T1200`;
    ms.backupHistory.unshift({
      directory: dir,
      createdAt: new Date().toISOString(),
      sizeBytes: 224_600_000,
      valid: true,
      keyFingerprint: "sha256:8c4a..e901",
      keyState: "current",
    });
    return { backup: { manifest: `${dir}/manifest.json` } };
  }
  if (matchesOp(op, q, "VerifyBackup")) {
    const manifest = String(v.manifest ?? "");
    const match = ms.backupHistory.find((e) => manifest.startsWith(e.directory));
    return {
      verifyBackup: match ? { ok: match.valid, error: match.error ?? "" } : { ok: true, error: "" },
    };
  }
  if (matchesOp(op, q, "StagedRestore")) {
    return { stagedRestore: ms.stagedRestore };
  }
  if (matchesOp(op, q, "InspectBackup")) {
    return { inspectBackup: STORY_BACKUP_CONTENTS };
  }
  if (matchesOp(op, q, "StageRestore")) {
    ms.stagedRestore = {
      ...ms.stagedRestore,
      staged: true,
      stagedAt: new Date().toISOString(),
      envelope: String(v.envelope ?? "/media/backups/set-2026-12-15/set.bbk"),
      replaceIdentity: Boolean(v.replaceIdentity),
      contents: STORY_BACKUP_CONTENTS,
    };
    return { stagedRestore: ms.stagedRestore };
  }
  if (matchesOp(op, q, "CancelStagedRestore")) {
    ms.stagedRestore = {
      ...ms.stagedRestore,
      staged: false,
      contents: null,
    };
    return { cancelStagedRestore: true };
  }
  if (matchesOp(op, q, "MetadataExport")) {
    return { metadataExport: STORY_METADATA_EXPORT };
  }

  // --- Profiles & ProfileSettings ------------------------------------------
  if (matchesOp(op, q, "CurrentSession")) {
    return {
      currentSession: {
        ...STORY_SESSION,
        subtitleLanguages: ms.subtitleLanguages,
      },
    };
  }
  if (matchesOp(op, q, "Profiles") && q.includes("entryPinSet")) {
    return { profiles: ctx.state === "empty" ? [] : ms.profiles };
  }
  if (matchesOp(op, q, "UpdateProfile")) {
    const profileID = String(v.profileID ?? "");
    if (Array.isArray(v.subtitleLanguages)) {
      ms.subtitleLanguages = v.subtitleLanguages.map(String);
      return { updateProfile: { subtitleLanguages: ms.subtitleLanguages } };
    }
    if (typeof v.entryPIN === "string") {
      ms.profiles = ms.profiles.map((p) => (p.id === profileID ? { ...p, entryPinSet: true } : p));
      return { updateProfile: { id: profileID } };
    }
  }

  return undefined;
}

function handleManageRest(
  ctx: StoryMockHandlerContext,
  ms: ManageMockState,
  parsedPath: string,
): Response | unknown | undefined {
  if (parsedPath === "/api/manifest" && ctx.method === "GET") {
    return ctx.state === "empty"
      ? { ...STORY_MANIFEST, libraries: [], navigation: [], layouts: [] }
      : STORY_MANIFEST;
  }

  if (parsedPath === "/api/subscriptions/export.opml" && ctx.method === "GET") {
    const lines = ms.subscriptions.map(
      (s) => `    <outline type="rss" text="${s.title}" xmlUrl="${s.feedURL}" />`,
    );
    const xml = `<?xml version="1.0" encoding="UTF-8"?>\n<opml version="2.0">\n  <head><title>Beamfall Subscriptions</title></head>\n  <body>\n${lines.join("\n")}\n  </body>\n</opml>\n`;
    return new Response(xml, {
      status: 200,
      headers: { "Content-Type": "text/x-opml; charset=utf-8" },
    });
  }

  // --- UploadPage REST endpoints (/api/media/uploads*) ---------------------
  if (parsedPath === "/api/media/uploads" && ctx.method === "POST") {
    const body = (ctx.body ?? {}) as { fileName?: string; relativeDir?: string; size?: number };
    const uploadID = `upl-${++ms.nextSeq}`;
    const status: MediaUploadStatus = {
      uploadID,
      fileName: String(body.fileName ?? "sample.mkv"),
      relativeDir: String(body.relativeDir ?? ""),
      size: Number(body.size ?? 0),
      offset: 0,
      chunkSize: 1024 * 1024,
    };
    ms.uploads.set(uploadID, status);
    return status;
  }

  if (parsedPath === "/api/media/uploads/proposals" && ctx.method === "POST") {
    const body = (ctx.body ?? {}) as { uploadIDs?: string[] };
    const ids = Array.isArray(body.uploadIDs) ? body.uploadIDs : [];
    const proposals: MediaUploadProposal[] = ids.map((id, idx) => {
      const st = ms.uploads.get(id);
      const fileName = st?.fileName ?? "The.Meridian.Protocol.2026.2160p.mkv";
      const conflict = idx % 2 === 1 || fileName.toLowerCase().includes("meridian");
      return {
        uploadID: id,
        fileName,
        parsed: {
          title: fileName.replace(/\.[^.]+$/, "").replaceAll(".", " "),
          year: 2026,
        },
        target: {
          entityID: "film-meridian",
          title: "The Meridian Protocol",
          year: 2026,
          kindLabel: "Film",
          destination: `/media/cinema/The Meridian Protocol (2026)/${fileName}`,
        },
        destination: `/media/cinema/The Meridian Protocol (2026)/${fileName}`,
        conflict,
      };
    });
    return { proposals };
  }

  if (parsedPath === "/api/media/uploads/targets" && ctx.method === "POST") {
    const body = (ctx.body ?? {}) as { query?: string };
    const q = String(body.query ?? "").toLowerCase();
    const all: MediaUploadTarget[] = STORY_FILMS.map((film) => ({
      entityID: film.id,
      title: film.title,
      year: film.year,
      kindLabel: "Film",
      destination: `/media/cinema/${film.title} (${film.year ?? 2026})`,
    }));
    const targets = q ? all.filter((t) => t.title.toLowerCase().includes(q)) : all;
    return { targets };
  }

  if (parsedPath === "/api/media/uploads/commit" && ctx.method === "POST") {
    const body = (ctx.body ?? {}) as { items?: { uploadID: string; destination: string }[] };
    const items = Array.isArray(body.items) ? body.items : [];
    const results: MediaUploadCommitResult[] = items.map((item) => ({
      uploadID: item.uploadID,
      path: item.destination,
    }));
    return { results };
  }

  if (parsedPath.startsWith("/api/media/uploads/")) {
    const uploadID = decodeURIComponent(parsedPath.slice("/api/media/uploads/".length));
    const existing = ms.uploads.get(uploadID);
    if (ctx.method === "DELETE") {
      ms.uploads.delete(uploadID);
      return { ok: true };
    }
    if (ctx.method === "PUT") {
      if (!existing) return new Response(JSON.stringify({ error: "Not found" }), { status: 404 });
      const next: MediaUploadStatus = { ...existing, offset: existing.size };
      ms.uploads.set(uploadID, next);
      return next;
    }
    if (ctx.method === "GET") {
      return (
        existing ?? {
          uploadID,
          fileName: "sample.mkv",
          relativeDir: "",
          size: 0,
          offset: 0,
          chunkSize: 1024 * 1024,
        }
      );
    }
  }

  return undefined;
}

/**
 * Create isolated, stateful Storybook `mockHandlers` for all Manage pages &
 * dialogs (Content & Metadata, Operations & Tools). Designed to be passed via
 * `parameters.mockHandlers` so `src/storybook/mockApi.ts` stays untouched.
 */
export function createManageMockHandlers(): Record<string, StoryMockHandler> {
  const storeMap = new WeakMap<StoryMockStore, ManageMockState>();

  const wildcardHandler: StoryMockHandler = (ctx) => {
    if (ctx.state === "error") {
      return undefined;
    }
    const parsedPath = ctx.url.startsWith("http")
      ? new URL(ctx.url).pathname
      : (ctx.url.split("?")[0] ?? ctx.url);
    const ms = getManageState(storeMap, ctx);

    if (parsedPath === "/api/graphql") {
      return handleManageGraphQL(ctx, ms);
    }
    return handleManageRest(ctx, ms, parsedPath);
  };

  return { "*": wildcardHandler };
}
