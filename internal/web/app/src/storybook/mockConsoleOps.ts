import type { DeviceUploadGrant } from "@/lib/api";
import type { ActivityRecord } from "@/lib/graphql/activity";
import type { EncryptedLibraryStatus } from "@/lib/graphql/libraryLock";
import type {
  LibraryHealthIssue,
  LibraryHealthIssuePage,
  LibraryIssueKind,
} from "@/lib/graphql/manage";
import type {
  AccessGrantInfo,
  AccessRequestInfo,
  AccessScheduleInfo,
  APITokenInfo,
  CapabilityStateInfo,
  DeviceInfo,
  EnforcedFilterPlugin,
  EnforcedFilterProfile,
  FeedSearchResult,
  GovernorStateInfo,
  ItemReportInfo,
  JellyfinCompatInfo,
  JellyfinCompatKeyInfo,
  JobEventInfo,
  JobInfo,
  LibrarySetupInfo,
  LibraryTypeInfo,
  OperationsGovernorInfo,
  PlaybackCacheInfo,
  PlaybackStallAnalysisInfo,
  PlaybackStallsInfo,
  PlayerControllersInfo,
  PlayInfo,
  PlayStatsInfo,
  ProfileAdminInfo,
  RetentionRuleInfo,
  ScopedAPIKeyInfo,
  ServerLogsInfo,
  TrashedLibraryInfo,
  UpdateStatusInfo,
  WebhookDeliveryInfo,
  WebhookEndpointInfo,
  WebhookSettingsInfo,
} from "@/lib/graphql/types";
import {
  createSquareArtSvgDataUri,
  STORY_ADMIN_PROFILES,
  STORY_DEVICES,
  STORY_LIBRARIES,
  STORY_MEDIA_DETAILS,
} from "./fixtures";
import type { StoryMockHandler, StoryMockHandlerContext, StoryMockStore } from "./mockApi";

export type PlayerProfileAdminFixture = ProfileAdminInfo & {
  playerControllers?: PlayerControllersInfo | null;
};

export const STORY_TRASHED_LIBRARIES: TrashedLibraryInfo[] = [
  {
    id: "lib-trash-remux",
    title: "4K Remux Staging",
    trashedAt: "2026-12-10T14:20:00Z",
    mediaCount: 42,
    purgeable: true,
    purgeAfter: "2027-01-09T14:20:00Z",
  },
  {
    id: "lib-trash-custodial",
    title: "Archived Home Reels",
    trashedAt: "2026-12-03T09:00:00Z",
    mediaCount: 118,
    purgeable: false,
    purgeAfter: null,
  },
];

export const STORY_LIBRARY_SETUP: LibrarySetupInfo = {
  kind: "feed",
  folders: { min: 0, max: 1 },
  folderLabel: { en: "Download folder" },
  folderHelp: { en: "Optional folder where downloaded episodes are stored." },
  fields: [
    {
      name: "feeds",
      type: "url-list",
      label: { en: "Feeds to follow" },
      description: { en: "Search a podcast directory by name or paste an RSS URL." },
      required: true,
      maxItems: 10,
      search: "podcast",
      secret: false,
      advanced: false,
    },
    {
      name: "downloadPolicy",
      type: "select",
      label: { en: "Episode download policy" },
      description: { en: "Controls whether new episodes are fetched automatically." },
      required: true,
      default: "latest",
      options: [
        { value: "latest", label: { en: "Keep latest episodes" } },
        { value: "all", label: { en: "Download all new episodes" } },
        { value: "none", label: { en: "Stream on demand" } },
      ],
      secret: false,
      advanced: false,
    },
    {
      name: "autoRefresh",
      type: "toggle",
      label: { en: "Refresh feeds on startup" },
      default: "true",
      required: false,
      secret: false,
      advanced: false,
    },
    {
      name: "directoryKey",
      type: "secret",
      label: { en: "Podcast Index API key" },
      description: { en: "Optional server-wide credential for higher directory search limits." },
      required: false,
      secret: true,
      advanced: true,
      credential: {
        ref: "podcast-index",
        scope: "server",
        signupURL: "https://api.podcastindex.org",
        signupLabel: { en: "Create a free Podcast Index key" },
        degraded: { en: "Continuing with the public directory mirror." },
        configured: true,
        status: "configured",
      },
    },
  ],
};

export const STORY_LIBRARY_TYPES: LibraryTypeInfo[] = [
  {
    pluginID: "tmdb-metadata",
    id: "cinema",
    displayName: { en: "Cinema" },
    description: { en: "Feature films with TMDB artwork, cast credits, and trailers." },
    icon: "film",
    group: "local",
    familyScope: "video",
    setup: {
      kind: "folder",
      folders: { min: 1, max: 0 },
      folderLabel: { en: "Media folders" },
      folderHelp: { en: "Folders on this server scanned for film files." },
      fields: [
        {
          name: "language",
          type: "select",
          label: { en: "Metadata language" },
          required: true,
          default: "en-US",
          options: [
            { value: "en-US", label: { en: "English (US)" } },
            { value: "fr-FR", label: { en: "French" } },
            { value: "de-DE", label: { en: "German" } },
          ],
          secret: false,
          advanced: false,
        },
        {
          name: "fetchTrailers",
          type: "toggle",
          label: { en: "Fetch preview trailers" },
          default: "true",
          required: false,
          secret: false,
          advanced: false,
        },
      ],
    },
  },
  {
    pluginID: "musicbrainz-flac",
    id: "music",
    displayName: { en: "Lossless Music" },
    description: { en: "Albums and tracks indexed via MusicBrainz with synced lyrics." },
    icon: "music",
    group: "local",
    familyScope: "audio",
    setup: {
      kind: "folder",
      folders: { min: 1, max: 0 },
      fields: [
        {
          name: "preferAlbumArtist",
          type: "toggle",
          label: { en: "Group compilations by album artist" },
          default: "true",
          required: false,
          secret: false,
          advanced: false,
        },
      ],
    },
  },
  {
    pluginID: "beamfall.rss",
    id: "podcasts",
    displayName: { en: "Podcasts & Feeds" },
    description: { en: "Follow audio and video RSS feeds with automatic episode retention." },
    icon: "rss",
    group: "remote",
    familyScope: "audio",
    setup: STORY_LIBRARY_SETUP,
  },
  {
    pluginID: "beamfall.iptv",
    id: "live-tv",
    displayName: { en: "Live TV Lineup" },
    description: { en: "Connect an M3U playlist and XMLTV programme guide." },
    icon: "tv",
    group: "remote",
    familyScope: "live",
    setup: {
      kind: "provider",
      folders: { min: 0, max: 0 },
      fields: [
        {
          name: "playlistURL",
          type: "url",
          label: { en: "Playlist URL" },
          required: true,
          secret: false,
          advanced: false,
        },
        {
          name: "guideURL",
          type: "url",
          label: { en: "XMLTV guide URL" },
          required: false,
          secret: false,
          advanced: false,
        },
        {
          name: "headers",
          type: "header-list",
          label: { en: "Request headers" },
          required: false,
          maxItems: 5,
          secret: true,
          advanced: true,
        },
      ],
    },
  },
];

export const STORY_PLAYER_PROFILE_CHOICES = [
  { id: "prof-player-lounge", name: "Living Room TV" },
  { id: "prof-player-studio", name: "Studio Reference Display" },
];

export const STORY_UNBOUND_DEVICE: DeviceInfo = {
  deviceID: "dev-shield",
  name: "Den NVIDIA Shield",
  role: "viewer",
  revoked: false,
  current: false,
  signedIn: true,
};

export const STORY_BOUND_DEVICE: DeviceInfo = {
  deviceID: "dev-appletv",
  name: "Living Room Apple TV 4K",
  role: "viewer",
  revoked: false,
  current: false,
  signedIn: true,
  playerProfileID: "prof-player-lounge",
  playerDisplayName: "Living Room TV",
};

interface ConsoleOpsMutableState {
  activity: ActivityRecord[];
  capabilities: CapabilityStateInfo[];
  itemReports: ItemReportInfo[];
  locks: Record<string, EncryptedLibraryStatus>;
  liveSources: Record<string, boolean>;
  updateStatus: UpdateStatusInfo;
  jobs: JobInfo[];
  jobEvents: Record<string, JobEventInfo[]>;
  governor: OperationsGovernorInfo;
  governorState: GovernorStateInfo;
  playbackCache: PlaybackCacheInfo;
  stalls: PlaybackStallsInfo;
  stallAnalysis: Record<string, PlaybackStallAnalysisInfo>;
  playHistory: PlayInfo[];
  playStats: PlayStatsInfo;
  retentionRules: RetentionRuleInfo[];
  serverLogs: ServerLogsInfo;
  apiTokens: APITokenInfo[];
  apiKeys: ScopedAPIKeyInfo[];
  uploadGrants: DeviceUploadGrant[];
  jellyfinCompat: JellyfinCompatInfo;
  jellyfinKeys: JellyfinCompatKeyInfo[];
  enforcedProfiles: EnforcedFilterProfile[];
  enforcedPlugins: EnforcedFilterPlugin[];
  accessSchedules: Record<string, AccessScheduleInfo>;
  accessRequests: AccessRequestInfo[];
  accessGrants: AccessGrantInfo[];
  playerProfiles: PlayerProfileAdminFixture[];
  webhooks: WebhookEndpointInfo[];
  webhookSettings: WebhookSettingsInfo;
  webhookDeliveries: WebhookDeliveryInfo[];
  securityMode: "home" | "strict";
  audiobookIssues: Record<LibraryIssueKind, LibraryHealthIssue[]>;
  feedSearch: FeedSearchResult[];
}

function createInitialConsoleOpsState(): ConsoleOpsMutableState {
  return {
    activity: [
      {
        id: "act-1",
        occurredAt: "2026-12-15T11:48:00Z",
        action: "device.enroll",
        profileID: "prof-russell",
        deviceID: "dev-appletv",
        targetType: "device",
        targetID: "dev-appletv",
      },
      {
        id: "act-2",
        occurredAt: "2026-12-15T11:22:00Z",
        action: "item_report.create",
        profileID: "prof-elena",
        deviceID: "dev-phone",
        targetType: "media",
        targetID: "film-meridian",
        libraryID: "lib-films",
      },
      {
        id: "act-3",
        occurredAt: "2026-12-15T10:35:00Z",
        action: "profile.access_schedule",
        profileID: "prof-russell",
        deviceID: "dev-current",
        targetType: "profile",
        targetID: "prof-kids",
      },
      {
        id: "act-4",
        occurredAt: "2026-12-15T09:10:00Z",
        action: "key.create",
        profileID: "prof-russell",
        deviceID: "dev-current",
        apiKeyID: "key-seerr",
      },
      {
        id: "act-5",
        occurredAt: "2026-12-14T22:15:00Z",
        action: "library.restore",
        profileID: "prof-russell",
        deviceID: "dev-current",
        targetType: "library",
        targetID: "lib-series",
        libraryID: "lib-series",
      },
      {
        id: "act-6",
        occurredAt: "2026-12-14T18:40:00Z",
        action: "admin.login",
        profileID: "prof-russell",
        deviceID: "dev-current",
      },
    ],
    capabilities: [
      { id: "conversion", kind: "workflow", enabled: true, flippable: true },
      { id: "rename", kind: "workflow", enabled: false, flippable: true },
      { id: "share-mount", kind: "probe", enabled: true, flippable: false },
      { id: "hw-tonemap", kind: "probe", enabled: false, flippable: false, reason: "probe-absent" },
    ],
    itemReports: [
      {
        id: "rep-1",
        mediaID: "film-meridian",
        mediaTitle: "The Meridian Protocol",
        libraryID: "lib-films",
        category: "subtitles",
        comment: "English SDH subtitles drift ~1.5 seconds late after the second reel.",
        status: "open",
        reporterProfileID: "prof-elena",
        reporterName: "Elena",
        createdAt: "2026-12-15T11:22:00Z",
        updatedAt: "2026-12-15T11:30:00Z",
        resolvedAt: "",
        comments: [
          {
            id: "rep-c1",
            authorName: "Russell",
            body: "Checking the synced SRT sidecar against the 23.976 fps master.",
            createdAt: "2026-12-15T11:30:00Z",
          },
        ],
      },
      {
        id: "rep-2",
        mediaID: "ep-northern-104",
        mediaTitle: "Northern Array · S01E04",
        libraryID: "lib-series",
        category: "audio",
        comment: "5.1 surround downmix is quieter than surrounding episodes.",
        status: "open",
        reporterProfileID: "prof-kids",
        reporterName: "Living Room Kids",
        createdAt: "2026-12-14T20:10:00Z",
        updatedAt: "2026-12-14T20:10:00Z",
        resolvedAt: "",
        comments: [],
      },
      {
        id: "rep-3",
        mediaID: "film-solstice",
        mediaTitle: "Solstice Drift",
        libraryID: "lib-films",
        category: "metadata",
        comment: "Year was listed as 2024 instead of 2025.",
        status: "resolved",
        reporterProfileID: "prof-elena",
        reporterName: "Elena",
        createdAt: "2026-12-12T15:00:00Z",
        updatedAt: "2026-12-12T16:15:00Z",
        resolvedAt: "2026-12-12T16:15:00Z",
        comments: [
          {
            id: "rep-c2",
            authorName: "Russell",
            body: "Corrected release year and locked the field.",
            createdAt: "2026-12-12T16:15:00Z",
          },
        ],
      },
    ],
    locks: {
      "lib-locked": {
        libraryID: "lib-locked",
        provisioned: true,
        sealed: true,
        unsealMode: "passphrase",
        pinEnrolled: true,
        pinArmed: true,
        pinAttemptsRemaining: 5,
      },
      "lib-unlocked": {
        libraryID: "lib-unlocked",
        provisioned: true,
        sealed: false,
        unsealMode: "passphrase",
        pinEnrolled: true,
        pinArmed: true,
        pinAttemptsRemaining: 5,
      },
    },
    liveSources: {
      "lib-live": true,
    },
    updateStatus: {
      state: "updateAvailable",
      enabled: true,
      channel: "stable",
      currentVersion: "0.9.4",
      latestVersion: "0.10.0",
      updateAvailable: true,
    },
    jobs: [
      {
        id: "job-scan-cinema",
        kind: "scan",
        class: "scan",
        status: "running",
        attempts: 1,
        createdAt: "2026-12-15T11:55:00Z",
        startedAt: "2026-12-15T11:55:04Z",
        progress: { current: 84, total: 142, unit: "files", message: "Indexing /media/cinema" },
        target: {
          libraryID: "lib-films",
          libraryTitle: "Cinema",
          root: "/media/cinema",
          backfill: false,
        },
      },
      {
        id: "job-preview-series",
        kind: "preview-sprites",
        class: "background",
        status: "yielded",
        attempts: 2,
        createdAt: "2026-12-15T11:40:00Z",
        startedAt: "2026-12-15T11:41:00Z",
        progress: { current: 18, total: 64, unit: "episodes" },
        target: {
          libraryID: "lib-series",
          libraryTitle: "Series",
          root: "/media/series",
          backfill: true,
        },
      },
      {
        id: "job-meta-docs",
        kind: "metadata-refresh",
        class: "background",
        status: "failed",
        attempts: 3,
        createdAt: "2026-12-15T10:12:00Z",
        startedAt: "2026-12-15T10:12:05Z",
        finishedAt: "2026-12-15T10:13:42Z",
        error: "upstream metadata provider timed out after 30s",
        progress: { current: 9, total: 24, unit: "items" },
        target: {
          libraryID: "lib-docs",
          libraryTitle: "Field Archives",
          root: "/media/archives",
          backfill: false,
        },
      },
      {
        id: "job-scan-music-done",
        kind: "scan",
        class: "scan",
        status: "completed",
        attempts: 1,
        createdAt: "2026-12-15T08:00:00Z",
        startedAt: "2026-12-15T08:00:02Z",
        finishedAt: "2026-12-15T08:01:48Z",
        progress: { current: 312, total: 312, unit: "files" },
        target: {
          libraryID: "lib-music",
          libraryTitle: "Lossless Audio",
          root: "/media/flac",
          backfill: false,
        },
      },
    ],
    jobEvents: {
      "job-scan-cinema": [
        {
          id: "je-1",
          jobID: "job-scan-cinema",
          occurredAt: "2026-12-15T11:55:04Z",
          type: "started",
          payload: '{"root":"/media/cinema"}',
        },
        {
          id: "je-2",
          jobID: "job-scan-cinema",
          occurredAt: "2026-12-15T11:56:20Z",
          type: "progress",
          payload: '{"current":84,"total":142,"unit":"files"}',
        },
      ],
      "job-preview-series": [
        {
          id: "je-3",
          jobID: "job-preview-series",
          occurredAt: "2026-12-15T11:41:00Z",
          type: "started",
          payload: '{"root":"/media/series"}',
        },
        {
          id: "je-4",
          jobID: "job-preview-series",
          occurredAt: "2026-12-15T11:45:10Z",
          type: "yielded",
          payload: '{"reason":"transcode"}',
        },
      ],
      "job-meta-docs": [
        {
          id: "je-5",
          jobID: "job-meta-docs",
          occurredAt: "2026-12-15T10:12:05Z",
          type: "started",
          payload: '{"root":"/media/archives"}',
        },
        {
          id: "je-6",
          jobID: "job-meta-docs",
          occurredAt: "2026-12-15T10:13:42Z",
          type: "failed",
          payload: '{"error":"upstream metadata provider timed out after 30s"}',
        },
      ],
      "job-scan-music-done": [
        {
          id: "je-7",
          jobID: "job-scan-music-done",
          occurredAt: "2026-12-15T08:01:48Z",
          type: "completed",
          payload: '{"current":312,"total":312}',
        },
      ],
    },
    governor: {
      available: true,
      generationWorkers: 4,
      backgroundCPUBudget: 50,
      activeTranscodes: 1,
      activeGeneration: 1,
      generationAllowed: true,
      lowPowerMode: false,
      transcodePreemptingBackground: true,
    },
    governorState: {
      available: true,
      kinds: [
        { kind: "scan", state: "running", holding: 1, yields: 0, waitingPosition: 0 },
        {
          kind: "preview-sprites",
          state: "waiting",
          holding: 0,
          yields: 2,
          waitingPosition: 1,
          waitingSince: "2026-12-15T11:45:10Z",
          reason: "transcode",
        },
      ],
    },
    playbackCache: {
      configured: true,
      ready: 148,
      generating: 3,
      failed: 1,
      evicted: 22,
      readyBytes: 18_400_000_000,
      budgetBytes: 32_000_000_000,
    },
    stalls: {
      enabled: true,
      intervalSeconds: 15,
      retentionSeconds: 6 * 3600,
      incidents: [
        {
          id: "stall-1",
          sessionID: "sess-remote-1",
          mediaID: "film-meridian",
          title: "The Meridian Protocol",
          deviceName: "Elena's iPhone",
          profileName: "Elena",
          startedAt: "2026-12-15T11:18:00Z",
          endedAt: "2026-12-15T11:18:09Z",
          lostSeconds: 9,
          source: "client",
          cause: "upload-saturated",
          confidence: 0.86,
          confidenceKnown: true,
        },
        {
          id: "stall-2",
          sessionID: "sess-tv-2",
          mediaID: "ep-northern-104",
          title: "Northern Array · S01E04",
          deviceName: "Living Room Apple TV 4K",
          profileName: "Russell",
          startedAt: "2026-12-15T09:42:00Z",
          endedAt: "2026-12-15T09:42:05Z",
          lostSeconds: 5,
          source: "inferred",
          cause: "transcode-slow",
          confidence: 0.74,
          confidenceKnown: true,
        },
        {
          id: "stall-3",
          sessionID: "sess-anon-3",
          mediaID: "film-hidden",
          title: "",
          deviceName: "",
          profileName: "",
          startedAt: "2026-12-15T08:10:00Z",
          endedAt: "2026-12-15T08:10:12Z",
          lostSeconds: 12,
          source: "operator",
          cause: "",
          confidence: 0,
          confidenceKnown: false,
        },
      ],
    },
    stallAnalysis: {
      "stall-1": {
        incident: {
          id: "stall-1",
          sessionID: "sess-remote-1",
          mediaID: "film-meridian",
          title: "The Meridian Protocol",
          deviceName: "Elena's iPhone",
          profileName: "Elena",
          startedAt: "2026-12-15T11:18:00Z",
          endedAt: "2026-12-15T11:18:09Z",
          lostSeconds: 9,
          source: "client",
          cause: "upload-saturated",
          confidence: 0.86,
          confidenceKnown: true,
        },
        findings: [
          {
            cause: "upload-saturated",
            confidence: 0.86,
            confidenceKnown: true,
            evidence: [
              { key: "upload-bps", value: 19_400_000 },
              { key: "upload-capacity-bps", value: 20_000_000 },
              { key: "stream-bitrate-bps", value: 14_800_000 },
              { key: "remote-streams", value: 2 },
            ],
            fixes: ["lower-remote-bitrate", "set-upload-capacity"],
          },
          {
            cause: "bitrate-over-path",
            confidence: 0.42,
            confidenceKnown: true,
            evidence: [{ key: "server-latency-ms", value: 145 }],
            fixes: ["check-client-network"],
          },
        ],
        otherStreams: 1,
        uploadCapacityBps: 20_000_000,
        uploadCapacityEstimated: true,
      },
      "stall-2": {
        incident: {
          id: "stall-2",
          sessionID: "sess-tv-2",
          mediaID: "ep-northern-104",
          title: "Northern Array · S01E04",
          deviceName: "Living Room Apple TV 4K",
          profileName: "Russell",
          startedAt: "2026-12-15T09:42:00Z",
          endedAt: "2026-12-15T09:42:05Z",
          lostSeconds: 5,
          source: "inferred",
          cause: "transcode-slow",
          confidence: 0.74,
          confidenceKnown: true,
        },
        findings: [
          {
            cause: "transcode-slow",
            confidence: 0.74,
            confidenceKnown: true,
            evidence: [
              { key: "encode-speed", value: 0.78 },
              { key: "encode-lead-seconds", value: 1.4 },
              { key: "cpu-percent", value: 92 },
            ],
            fixes: ["enable-hardware-transcode", "pause-background-work"],
          },
        ],
        otherStreams: 0,
        uploadCapacityBps: 20_000_000,
        uploadCapacityEstimated: true,
      },
      "stall-3": {
        incident: {
          id: "stall-3",
          sessionID: "sess-anon-3",
          mediaID: "film-hidden",
          title: "",
          deviceName: "",
          profileName: "",
          startedAt: "2026-12-15T08:10:00Z",
          endedAt: "2026-12-15T08:10:12Z",
          lostSeconds: 12,
          source: "operator",
          cause: "",
          confidence: 0,
          confidenceKnown: false,
        },
        findings: [],
        otherStreams: 0,
        uploadCapacityBps: 0,
        uploadCapacityEstimated: false,
      },
    },
    playHistory: [
      {
        profileID: "prof-russell",
        profileName: "Russell",
        mediaID: "film-meridian",
        title: "The Meridian Protocol",
        libraryID: "lib-films",
        libraryTitle: "Cinema",
        deviceID: "dev-appletv",
        deviceName: "Living Room Apple TV 4K",
        deviceClient: "tvOS",
        playMethod: "direct",
        startedAt: "2026-12-15T10:30:00Z",
        watchedSeconds: 5400,
        finished: true,
      },
      {
        profileID: "prof-elena",
        profileName: "Elena",
        mediaID: "ep-northern-104",
        title: "Northern Array · S01E04",
        libraryID: "lib-series",
        libraryTitle: "Series",
        deviceID: "dev-phone",
        deviceName: "Elena's iPhone",
        deviceClient: "iOS",
        playMethod: "transcode",
        startedAt: "2026-12-15T09:15:00Z",
        watchedSeconds: 1840,
        finished: false,
      },
      {
        profileID: "prof-kids",
        profileName: "Living Room Kids",
        mediaID: "film-solstice",
        title: "Solstice Drift",
        libraryID: "lib-films",
        libraryTitle: "Cinema",
        deviceID: "dev-appletv",
        deviceName: "Living Room Apple TV 4K",
        deviceClient: "tvOS",
        playMethod: "remux",
        startedAt: "2026-12-14T18:05:00Z",
        watchedSeconds: 4620,
        finished: true,
      },
      {
        profileID: "prof-russell",
        profileName: "Russell",
        mediaID: "trk-trains-01",
        title: "Central Terminal 05:40",
        libraryID: "lib-music",
        libraryTitle: "Lossless Audio",
        deviceID: "dev-current",
        deviceName: "MacBook Pro · Safari",
        deviceClient: "Web",
        playMethod: "direct",
        startedAt: "2026-12-14T14:20:00Z",
        watchedSeconds: 312,
        finished: true,
      },
    ],
    playStats: {
      windowDays: 30,
      since: "2026-11-15T00:00:00Z",
      until: "2026-12-15T23:59:59Z",
      totalPlays: 48,
      totalWatchedSeconds: 128_400,
      profiles: [
        { profileID: "prof-russell", profileName: "Russell", plays: 24, watchedSeconds: 68_200 },
        { profileID: "prof-elena", profileName: "Elena", plays: 15, watchedSeconds: 41_800 },
        {
          profileID: "prof-kids",
          profileName: "Living Room Kids",
          plays: 9,
          watchedSeconds: 18_400,
        },
      ],
      items: [
        {
          mediaID: "film-meridian",
          title: "The Meridian Protocol",
          libraryID: "lib-films",
          plays: 7,
          watchedSeconds: 31_500,
        },
        {
          mediaID: "ep-northern-104",
          title: "Northern Array · S01E04",
          libraryID: "lib-series",
          plays: 5,
          watchedSeconds: 12_900,
        },
        {
          mediaID: "film-solstice",
          title: "Solstice Drift",
          libraryID: "lib-films",
          plays: 4,
          watchedSeconds: 18_480,
        },
      ],
      devices: [
        {
          deviceID: "dev-appletv",
          deviceName: "Living Room Apple TV 4K",
          deviceClient: "tvOS",
          plays: 26,
          watchedSeconds: 82_400,
        },
        {
          deviceID: "dev-phone",
          deviceName: "Elena's iPhone",
          deviceClient: "iOS",
          plays: 14,
          watchedSeconds: 31_200,
        },
        {
          deviceID: "dev-current",
          deviceName: "MacBook Pro · Safari",
          deviceClient: "Web",
          plays: 8,
          watchedSeconds: 14_800,
        },
      ],
      methods: [
        { playMethod: "direct", plays: 31, watchedSeconds: 88_100 },
        { playMethod: "remux", plays: 10, watchedSeconds: 26_400 },
        { playMethod: "transcode", plays: 7, watchedSeconds: 13_900 },
      ],
      days: [
        { day: "2026-12-13", plays: 14, watchedSeconds: 36_200 },
        { day: "2026-12-14", plays: 19, watchedSeconds: 51_400 },
        { day: "2026-12-15", plays: 15, watchedSeconds: 40_800 },
      ],
    },
    retentionRules: [
      {
        id: "ret-1",
        name: "Watched screeners",
        smartCollectionID: "sc-ret-1",
        sourceExpr: '{"kind":"all-items"}',
        targetLibraryID: "lib-films",
        graceDays: 14,
        revealedAtAuthoring: false,
        enabled: true,
        createdAt: "2026-11-20T10:00:00Z",
      },
      {
        id: "ret-2",
        name: "Temporary festival cuts",
        smartCollectionID: "sc-ret-2",
        sourceExpr: '{"tag":"screener"}',
        targetLibraryID: "lib-docs",
        graceDays: 7,
        revealedAtAuthoring: false,
        enabled: true,
        createdAt: "2026-12-01T14:30:00Z",
      },
      {
        id: "ret-3",
        name: "Completed seasonal series",
        smartCollectionID: "sc-ret-3",
        sourceExpr: '{"watched":true}',
        targetLibraryID: "lib-series",
        graceDays: 30,
        revealedAtAuthoring: false,
        enabled: false,
        createdAt: "2026-12-05T08:15:00Z",
      },
    ],
    serverLogs: {
      available: true,
      capacity: 2000,
      lines: [
        "2026-12-15T11:40:01Z INFO  server.boot version=0.9.4 addr=[redacted-ip]:8443",
        "2026-12-15T11:41:02Z INFO  watcher.init libraries=4 roots=4",
        "2026-12-15T11:44:19Z INFO  relay.connected host=relay.beamfall.example",
        "2026-12-15T11:46:05Z INFO  scan.started library=lib-films root=[redacted-path]",
        "2026-12-15T11:48:11Z INFO  device.enrolled device=dev-appletv role=viewer",
        "2026-12-15T11:50:42Z WARN  governor.yield job=job-preview-series reason=transcode",
        "2026-12-15T11:52:09Z INFO  transcode.started session=sess-2 codec=h264 bitrate=3200000",
        "2026-12-15T11:54:33Z INFO  cache.precompute media=film-meridian renditions=3",
        "2026-12-15T11:56:20Z INFO  scan.progress library=lib-films current=84 total=142",
        "2026-12-15T11:58:00Z INFO  webhook.delivered endpoint=hook-1 event=media.added ms=64",
      ],
    },
    apiTokens: [
      {
        id: "tok-1",
        name: "Home Assistant Automation",
        createdAt: "2026-11-18T10:00:00Z",
        lastUsedAt: "2026-12-15T11:30:00Z",
        revoked: false,
      },
      {
        id: "tok-2",
        name: "Legacy Backup Script",
        createdAt: "2026-10-04T08:20:00Z",
        lastUsedAt: "2026-11-01T03:00:00Z",
        revoked: true,
      },
    ],
    apiKeys: [
      {
        id: "key-seerr",
        name: "Seerr Media Sync",
        scopes: ["read-catalog", "events-subscribe"],
        profileID: "prof-russell",
        createdAt: "2026-12-01T09:00:00Z",
        lastUsedAt: "2026-12-15T11:45:00Z",
        revoked: false,
      },
      {
        id: "key-kiosk",
        name: "Wall Tablet Kiosk",
        scopes: ["read-sessions", "playback-control"],
        profileID: "prof-russell",
        createdAt: "2026-11-24T17:15:00Z",
        revoked: false,
      },
    ],
    uploadGrants: [
      {
        id: "grant-1",
        libraryID: "lib-docs",
        deviceID: "dev-phone",
        profileID: "prof-elena",
        createdAt: "2026-12-15T11:10:00Z",
        expiresAt: "2026-12-15T17:10:00Z",
      },
      {
        id: "grant-2",
        libraryID: "lib-films",
        deviceID: "dev-current",
        profileID: "prof-russell",
        createdAt: "2026-12-15T10:00:00Z",
        expiresAt: "2026-12-15T16:00:00Z",
      },
    ],
    jellyfinCompat: {
      enabled: true,
      allowedCIDRs: ["10.0.0.0/8", "192.168.1.0/24"],
      trustedProxyCIDRs: ["127.0.0.1/32"],
      libraries: STORY_LIBRARIES.map((lib) => ({
        id: lib.id,
        title: lib.title,
        allowed: lib.id === "lib-films" || lib.id === "lib-series",
      })),
      profiles: [
        { id: "prof-russell", name: "Russell", integrationSignIn: true },
        { id: "prof-elena", name: "Elena", integrationSignIn: false },
      ],
    },
    jellyfinKeys: [
      {
        id: "jf-key-1",
        profileID: "prof-russell",
        profileName: "Russell",
        name: "Overseerr",
        scopes: ["read", "refresh"],
        createdAt: "2026-12-02T12:00:00Z",
        lastUsedAt: "2026-12-15T11:15:00Z",
      },
      {
        id: "jf-key-2",
        profileID: "prof-russell",
        profileName: "Russell",
        name: "Sonarr Old",
        scopes: ["read", "refresh"],
        createdAt: "2026-11-10T09:30:00Z",
        revokedAt: "2026-12-01T14:00:00Z",
      },
    ],
    enforcedProfiles: [
      {
        id: "prof-russell",
        name: "Russell",
        kind: "adult",
        libraryIDs: ["lib-films", "lib-series", "lib-music", "lib-docs"],
        remoteMaxBitrate: 0,
        certificationCeilings: [],
      },
      {
        id: "prof-elena",
        name: "Elena",
        kind: "adult",
        libraryIDs: ["lib-films", "lib-series", "lib-music"],
        remoteMaxBitrate: 20_000_000,
        certificationCeilings: [],
      },
      {
        id: "prof-kids",
        name: "Living Room Kids",
        kind: "managed",
        libraryIDs: ["lib-films", "lib-series"],
        remoteMaxBitrate: 8_000_000,
        certificationCeilings: [{ pluginID: "tmdb-metadata", ceiling: "PG", allowUnrated: false }],
      },
    ],
    enforcedPlugins: [
      {
        id: "tmdb-metadata",
        displayName: { en: "TMDB Film & Series" },
        certificationScale: ["G", "PG", "PG-13", "R", "NC-17"],
      },
    ],
    accessSchedules: {
      "prof-kids": {
        profileID: "prof-kids",
        windows: [
          { weekday: 1, startMinute: 960, endMinute: 1200 },
          { weekday: 6, startMinute: 540, endMinute: 1260 },
        ],
      },
    },
    accessRequests: [
      {
        id: "req-1",
        profileID: "prof-kids",
        mediaID: "film-meridian",
        status: "pending",
        verdict: "",
        createdAt: "2026-12-15T10:15:00Z",
        ttlExpiresAt: "2026-12-16T10:15:00Z",
        responder: "",
      },
    ],
    accessGrants: [
      {
        profileID: "prof-kids",
        mediaID: "film-solstice",
        requestID: "req-0",
        actorProfileID: "prof-russell",
        createdAt: "2026-12-14T19:00:00Z",
        updatedAt: "2026-12-14T19:00:00Z",
      },
    ],
    playerProfiles: [
      {
        id: "prof-player-lounge",
        name: "Living Room TV",
        kind: "player",
        libraryIDs: ["lib-films", "lib-series"],
        disabled: false,
        walkUpEnabled: true,
        playerControllers: {
          profileID: "prof-player-lounge",
          allAdults: true,
          include: [],
          exclude: [],
        },
      },
      {
        id: "prof-player-studio",
        name: "Studio Reference Display",
        kind: "player",
        libraryIDs: ["lib-films", "lib-music"],
        disabled: false,
        walkUpEnabled: false,
        playerControllers: {
          profileID: "prof-player-studio",
          allAdults: false,
          include: ["prof-russell"],
          exclude: [],
        },
      },
    ],
    webhooks: [
      {
        id: "hook-1",
        name: "Home Discord Alerts",
        format: "discord",
        url: "https://discord.com/api/webhooks/...",
        eventKinds: ["media.added", "item.reported"],
        disabled: false,
        allowPrivateNetwork: false,
        secretSet: false,
        from: "",
        to: [],
        username: "",
        problem: "",
      },
      {
        id: "hook-2",
        name: "Ntfy Mobile Push",
        format: "ntfy",
        url: "https://ntfy.beamfall.example/alerts",
        eventKinds: ["admin.signed_in", "device.enrolled"],
        disabled: true,
        allowPrivateNetwork: true,
        secretSet: true,
        from: "",
        to: [],
        username: "",
        problem: "",
      },
    ],
    webhookSettings: {
      publicBaseURL: "https://media.beamfall.example",
      formats: ["discord", "slack", "ntfy", "gotify", "email", "generic"],
      eventKinds: [
        "media.added",
        "playback.started",
        "playback.stopped",
        "admin.signed_in",
        "device.enrolled",
        "item.reported",
      ],
    },
    webhookDeliveries: [
      {
        endpointID: "hook-1",
        eventKind: "media.added",
        outcome: "delivered",
        statusClass: "2xx",
        attempts: 1,
        durationMs: 64,
        at: "2026-12-15T11:58:00Z",
        test: false,
      },
      {
        endpointID: "hook-2",
        eventKind: "device.enrolled",
        outcome: "failed",
        statusClass: "5xx",
        attempts: 3,
        durationMs: 412,
        at: "2026-12-15T11:48:05Z",
        test: false,
      },
    ],
    securityMode: "home",
    audiobookIssues: {
      "missing-cover": [
        {
          id: "ab-1",
          libraryID: "lib-audiobooks",
          title: "The Sound of Glass Waves",
          credit: "Maren Lindqvist",
          coverURL: createSquareArtSvgDataUri("Glass Waves", "Maren Lindqvist", "ab-1"),
        },
        {
          id: "ab-2",
          libraryID: "lib-audiobooks",
          title: "Cartography of Quiet Bays",
          credit: "Henrik Solberg",
          coverURL: createSquareArtSvgDataUri("Quiet Bays", "Henrik Solberg", "ab-2"),
        },
      ],
      unmatched: [
        {
          id: "ab-3",
          libraryID: "lib-audiobooks",
          title: "Fjord_Chronicles_Unabridged_Pt1",
          credit: "Unknown narrator",
        },
      ],
      "scan-refusal": [
        {
          id: "ab-4",
          libraryID: "lib-audiobooks",
          title: "Winter_Radio_Anthology",
          credit: "Various Authors",
          reason: "conflicting-albums",
        },
      ],
      "suspected-split": [
        {
          id: "ab-5",
          libraryID: "lib-audiobooks",
          title: "Harbour Signals (Disc 2)",
          credit: "Astrid Nyman",
        },
      ],
    },
    feedSearch: [
      {
        title: "Syntax — Tasty Web Development Treats",
        feedURL: "https://feed.syntax.fm/rss",
        description: "Full-stack web development podcast.",
      },
      {
        title: "The Changelog",
        feedURL: "https://changelog.com/podcast/feed",
        description: "Conversations with the hackers, leaders, and innovators of open source.",
      },
    ],
  };
}

const OPS_STATE_BY_STORE = new WeakMap<StoryMockStore, ConsoleOpsMutableState>();

function getOpsState(store: StoryMockStore): ConsoleOpsMutableState {
  let state = OPS_STATE_BY_STORE.get(store);
  if (!state) {
    state = createInitialConsoleOpsState();
    OPS_STATE_BY_STORE.set(store, state);
  }
  return state;
}

function asString(value: unknown, fallback = ""): string {
  return typeof value === "string" ? value : fallback;
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function asBoolean(value: unknown, fallback = false): boolean {
  return typeof value === "boolean" ? value : fallback;
}

function withStateGuard(
  fn: (ctx: StoryMockHandlerContext, ops: ConsoleOpsMutableState) => unknown,
): StoryMockHandler {
  return (ctx) => {
    if (ctx.state === "error") return undefined;
    const ops = getOpsState(ctx.store);
    return fn(ctx, ops);
  };
}

export const CONSOLE_OPS_MOCK_HANDLERS: Record<string, StoryMockHandler> = {
  // --- Activity Log --------------------------------------------------------
  ActivityRecords: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") return { activityLog: [] };
    const offset = asNumber(ctx.variables.offset, 0);
    const limit = asNumber(ctx.variables.limit, 200);
    return { activityLog: ops.activity.slice(offset, offset + limit) };
  }),

  MediaRows: withStateGuard((ctx) => {
    const out: Record<string, unknown> = {};
    for (const [key, val] of Object.entries(ctx.variables)) {
      if (!key.startsWith("id")) continue;
      const idx = key.slice(2);
      const id = asString(val);
      const detail = ctx.store.mediaDetails[id] ?? STORY_MEDIA_DETAILS[id];
      out[`m${idx}`] = detail
        ? {
            id: detail.id,
            title: detail.title,
            durationSeconds: detail.durationSeconds,
            mediaClass: detail.mediaClass,
            credits: [],
          }
        : null;
    }
    return out;
  }),

  // --- Add Library & Setup Fields ------------------------------------------
  LibraryTypes: withStateGuard((ctx) => {
    if (ctx.state === "empty") return { libraryTypes: [] };
    return { libraryTypes: STORY_LIBRARY_TYPES };
  }),

  CreateTypedLibrary: withStateGuard((ctx) => ({
    createLibrary: {
      id: `lib-${Date.now()}`,
      title: asString(ctx.variables.title, "New Library"),
      roots: Array.isArray(ctx.variables.roots) ? ctx.variables.roots : [],
      setupRefused: [],
    },
  })),

  SearchFeeds: withStateGuard((ctx, ops) => {
    const q = asString(ctx.variables.query).trim().toLowerCase();
    return {
      searchFeeds: q
        ? ops.feedSearch.filter((f) => f.title.toLowerCase().includes(q))
        : ops.feedSearch,
    };
  }),

  FollowFeed: withStateGuard((ctx) => ({
    followFeed: {
      id: `sub-${Date.now()}`,
      libraryID: asString(ctx.variables.libraryID, "lib-podcasts"),
      feedURL: asString(ctx.variables.feedURL),
      title: "Followed Feed",
      downloadPolicy: "latest",
      retentionKind: "all",
      retentionN: null,
      paused: false,
      lastPolledAt: "2026-12-15T12:00:00Z",
      lastError: "",
      entryCount: 12,
      downloadedCount: 3,
    },
  })),

  ValidateScraperCredential: withStateGuard((ctx) => ({
    validateScraperCredential: {
      authRef: asString(ctx.variables.authRef, "tmdb-v3"),
      credentialConfigured: true,
      credentialStatus: "configured",
      credentialError: null,
      scraperIDs: ["tmdb-api"],
    },
  })),

  // --- Audiobook Health ----------------------------------------------------
  LibraryHealthIssues: withStateGuard((ctx, ops) => {
    const kind = asString(ctx.variables.kind, "missing-cover") as LibraryIssueKind;
    if (ctx.state === "empty") {
      const zeroCounts: Record<LibraryIssueKind, number> = {
        "missing-cover": 0,
        unmatched: 0,
        "scan-refusal": 0,
        "suspected-split": 0,
      };
      return {
        libraryHealthIssues: { items: [], counts: zeroCounts } satisfies LibraryHealthIssuePage,
      };
    }
    const items = ops.audiobookIssues[kind] ?? [];
    const offset = asNumber(ctx.variables.offset, 0);
    const limit = asNumber(ctx.variables.limit, 25);
    const counts: Record<LibraryIssueKind, number> = {
      "missing-cover": ops.audiobookIssues["missing-cover"].length,
      unmatched: ops.audiobookIssues.unmatched.length,
      "scan-refusal": ops.audiobookIssues["scan-refusal"].length,
      "suspected-split": ops.audiobookIssues["suspected-split"].length,
    };
    return {
      libraryHealthIssues: {
        items: items.slice(offset, offset + limit),
        counts,
      } satisfies LibraryHealthIssuePage,
    };
  }),

  // --- Capabilities --------------------------------------------------------
  CapabilityStates: withStateGuard((ctx, ops) => ({
    capabilityStates: ctx.state === "empty" ? [] : ops.capabilities,
  })),

  SetCapabilityEnabled: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.capability);
    const enabled = asBoolean(ctx.variables.enabled);
    ops.capabilities = ops.capabilities.map((c) => (c.id === id ? { ...c, enabled } : c));
    return { setCapabilityEnabled: ops.capabilities };
  }),

  // --- Deleted Libraries ---------------------------------------------------
  TrashedLibraries: withStateGuard((ctx) => ({
    trashedLibraries: ctx.state === "empty" ? [] : STORY_TRASHED_LIBRARIES,
  })),

  RestoreLibrary: withStateGuard(() => ({ restoreLibrary: true })),

  PurgeLibrary: withStateGuard((ctx) => ({
    purgeLibrary: {
      libraryID: asString(ctx.variables.libraryID),
      title: "4K Remux Staging",
      mediaRemoved: 42,
      entitiesRemoved: 18,
    },
  })),

  // --- Refresh Metadata ----------------------------------------------------
  RefreshLibraryMetadata: withStateGuard(() => ({
    refreshLibraryMetadata: { id: `job-refresh-${Date.now()}`, status: "queued" },
  })),

  // --- Item Reports --------------------------------------------------------
  ItemReports: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") return { itemReports: [] };
    const status = asString(ctx.variables.status);
    const list = status ? ops.itemReports.filter((r) => r.status === status) : ops.itemReports;
    return { itemReports: list };
  }),

  CommentItemReport: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    const body = asString(ctx.variables.body);
    let updated: ItemReportInfo | undefined;
    ops.itemReports = ops.itemReports.map((r) => {
      if (r.id !== id) return r;
      updated = {
        ...r,
        updatedAt: new Date().toISOString(),
        comments: [
          ...r.comments,
          {
            id: `rep-c-${Date.now()}`,
            authorName: "Russell",
            body,
            createdAt: new Date().toISOString(),
          },
        ],
      };
      return updated;
    });
    return { commentItemReport: updated ?? ops.itemReports[0] };
  }),

  SetItemReportStatus: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    const status = asString(ctx.variables.status, "resolved") as "open" | "resolved";
    let updated: ItemReportInfo | undefined;
    ops.itemReports = ops.itemReports.map((r) => {
      if (r.id !== id) return r;
      updated = {
        ...r,
        status,
        resolvedAt: status === "resolved" ? new Date().toISOString() : "",
        updatedAt: new Date().toISOString(),
      };
      return updated;
    });
    return { setItemReportStatus: updated ?? ops.itemReports[0] };
  }),

  // --- Library Lock --------------------------------------------------------
  EncryptedLibraryStatus: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-locked");
    const entry = ops.locks[libraryID] ?? {
      libraryID,
      provisioned: true,
      sealed: true,
      unsealMode: "passphrase",
      pinEnrolled: true,
      pinArmed: true,
      pinAttemptsRemaining: 5,
    };
    ops.locks[libraryID] = entry;
    return { encryptedLibraryStatus: entry };
  }),

  UnsealEncryptedLibrary: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-locked");
    const next: EncryptedLibraryStatus = {
      ...(ops.locks[libraryID] ?? { libraryID, provisioned: true, unsealMode: "passphrase" }),
      sealed: false,
      pinArmed: true,
    };
    ops.locks[libraryID] = next;
    return { unsealEncryptedLibrary: next };
  }),

  UnlockLibraryWithPin: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-locked");
    const next: EncryptedLibraryStatus = {
      ...(ops.locks[libraryID] ?? { libraryID, provisioned: true, unsealMode: "passphrase" }),
      sealed: false,
    };
    ops.locks[libraryID] = next;
    return { unlockLibraryWithPin: next };
  }),

  SealEncryptedLibrary: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-unlocked");
    const next: EncryptedLibraryStatus = {
      ...(ops.locks[libraryID] ?? { libraryID, provisioned: true, unsealMode: "passphrase" }),
      sealed: true,
    };
    ops.locks[libraryID] = next;
    return { sealEncryptedLibrary: next };
  }),

  EnrollLibraryPin: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-unlocked");
    const next: EncryptedLibraryStatus = {
      ...(ops.locks[libraryID] ?? { libraryID, provisioned: true, unsealMode: "passphrase" }),
      pinEnrolled: true,
      pinArmed: true,
    };
    ops.locks[libraryID] = next;
    return { enrollLibraryPin: next };
  }),

  RemoveLibraryPin: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-unlocked");
    const next: EncryptedLibraryStatus = {
      ...(ops.locks[libraryID] ?? { libraryID, provisioned: true, unsealMode: "passphrase" }),
      pinEnrolled: false,
      pinArmed: false,
    };
    ops.locks[libraryID] = next;
    return { removeLibraryPin: next };
  }),

  // --- Live Source Settings ------------------------------------------------
  LiveSourceConfig: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-live");
    return {
      liveSourceConfig: {
        libraryID,
        configured: ctx.state === "empty" ? false : (ops.liveSources[libraryID] ?? true),
      },
    };
  }),

  SetLiveSourceConfig: withStateGuard((ctx, ops) => {
    const libraryID = asString(ctx.variables.libraryID, "lib-live");
    ops.liveSources[libraryID] = true;
    return { setLiveSourceConfig: { libraryID, configured: true } };
  }),

  // --- Operations / Update Awareness / Governor / Cache / Jobs -------------
  UpdateStatus: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") {
      return {
        updateStatus: {
          state: "upToDate",
          enabled: true,
          channel: "stable",
          currentVersion: "0.9.4",
          latestVersion: "0.9.4",
          updateAvailable: false,
        } satisfies UpdateStatusInfo,
      };
    }
    return { updateStatus: ops.updateStatus };
  }),

  Jobs: withStateGuard((ctx, ops) => ({
    jobs: ctx.state === "empty" ? [] : ops.jobs,
  })),

  JobEvents: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    return { jobEvents: ops.jobEvents[id] ?? [] };
  }),

  JobCancel: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    let updated: JobInfo | undefined;
    ops.jobs = ops.jobs.map((j) => {
      if (j.id !== id) return j;
      updated = { ...j, status: "canceled", finishedAt: new Date().toISOString() };
      return updated;
    });
    return { jobCancel: updated ?? ops.jobs[0] };
  }),

  JobRetry: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    let updated: JobInfo | undefined;
    ops.jobs = ops.jobs.map((j) => {
      if (j.id !== id) return j;
      updated = {
        ...j,
        status: "queued",
        error: "",
        attempts: (j.attempts ?? 1) + 1,
      };
      return updated;
    });
    return { jobRetry: updated ?? ops.jobs[0] };
  }),

  RunEventsCompaction: withStateGuard((_ctx, ops) => {
    const job: JobInfo = {
      id: `job-compact-${Date.now()}`,
      kind: "events-compaction",
      class: "background",
      status: "queued",
      attempts: 1,
      createdAt: new Date().toISOString(),
      progress: { current: 0, total: 0, unit: "rows" },
    };
    ops.jobs = [job, ...ops.jobs];
    return { runEventsCompaction: job };
  }),

  OperationsGovernor: withStateGuard((ctx, ops) => ({
    operationsGovernor:
      ctx.state === "empty" ? { ...ops.governor, available: false } : ops.governor,
  })),

  GovernorState: withStateGuard((ctx, ops) => ({
    governorState: ctx.state === "empty" ? { available: false, kinds: [] } : ops.governorState,
  })),

  PlaybackRenditionCache: withStateGuard((ctx, ops) => ({
    playbackRenditionCache:
      ctx.state === "empty"
        ? {
            ...ops.playbackCache,
            configured: false,
            ready: 0,
            generating: 0,
            failed: 0,
            evicted: 0,
            readyBytes: 0,
          }
        : ops.playbackCache,
  })),

  PrecomputePlaybackRenditions: withStateGuard((_ctx, ops) => {
    ops.playbackCache = {
      ...ops.playbackCache,
      generating: ops.playbackCache.generating + 3,
    };
    return { precomputePlaybackRenditions: { affected: 3 } };
  }),

  EvictPlaybackRenditionCache: withStateGuard((_ctx, ops) => {
    ops.playbackCache = {
      ...ops.playbackCache,
      readyBytes: Math.max(0, ops.playbackCache.readyBytes - 3_200_000_000),
      evicted: ops.playbackCache.evicted + 5,
    };
    return { evictPlaybackRenditionCache: { affected: 5 } };
  }),

  // --- Play History & Stalls -----------------------------------------------
  PlayHistory: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") return { playHistory: [] };
    const profileID = asString(ctx.variables.profileID);
    const libraryID = asString(ctx.variables.libraryID);
    const deviceID = asString(ctx.variables.deviceID);
    const playMethod = asString(ctx.variables.playMethod);
    const filtered = ops.playHistory.filter(
      (p) =>
        (!profileID || p.profileID === profileID) &&
        (!libraryID || p.libraryID === libraryID) &&
        (!deviceID || p.deviceID === deviceID) &&
        (!playMethod || p.playMethod === playMethod),
    );
    return { playHistory: filtered };
  }),

  PlayStats: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") {
      return {
        playStats: {
          windowDays: 30,
          since: "",
          until: "",
          totalPlays: 0,
          totalWatchedSeconds: 0,
          profiles: [],
          items: [],
          devices: [],
          methods: [],
          days: [],
        } satisfies PlayStatsInfo,
      };
    }
    return { playStats: ops.playStats };
  }),

  PlaybackStalls: withStateGuard((ctx, ops) => ({
    playbackStalls: ctx.state === "empty" ? { ...ops.stalls, incidents: [] } : ops.stalls,
  })),

  PlaybackStallAnalysis: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.incidentID, "stall-1");
    return { playbackStallAnalysis: ops.stallAnalysis[id] ?? ops.stallAnalysis["stall-1"] };
  }),

  // --- Retention Rules -----------------------------------------------------
  CreateRetentionRule: withStateGuard((ctx, ops) => {
    const created: RetentionRuleInfo = {
      id: `ret-${Date.now()}`,
      name: asString(ctx.variables.name, "New rule"),
      smartCollectionID: `sc-${Date.now()}`,
      sourceExpr: asString(ctx.variables.sourceExpr, '{"kind":"all-items"}'),
      targetLibraryID: asString(ctx.variables.targetLibraryID, "lib-films"),
      graceDays: asNumber(ctx.variables.graceDays, 7),
      revealedAtAuthoring: false,
      enabled: asBoolean(ctx.variables.enabled, true),
      createdAt: new Date().toISOString(),
    };
    ops.retentionRules = [created, ...ops.retentionRules];
    return { createRetentionRule: created };
  }),

  UpdateRetentionRule: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    let updated: RetentionRuleInfo | undefined;
    ops.retentionRules = ops.retentionRules.map((r) => {
      if (r.id !== id) return r;
      updated = {
        ...r,
        ...(ctx.variables.enabled !== undefined ? { enabled: Boolean(ctx.variables.enabled) } : {}),
        ...(ctx.variables.graceDays !== undefined
          ? { graceDays: Number(ctx.variables.graceDays) }
          : {}),
        updatedAt: new Date().toISOString(),
      };
      return updated;
    });
    return { updateRetentionRule: updated ?? ops.retentionRules[0] };
  }),

  DeleteRetentionRule: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    const target = ops.retentionRules.find((r) => r.id === id) ?? ops.retentionRules[0];
    ops.retentionRules = ops.retentionRules.filter((r) => r.id !== id);
    return { deleteRetentionRule: target };
  }),

  // --- Server Logs ---------------------------------------------------------
  ServerLogs: withStateGuard((ctx, ops) => ({
    serverLogs:
      ctx.state === "empty" ? { available: true, capacity: 2000, lines: [] } : ops.serverLogs,
  })),

  // --- Access, Devices, Player Profiles & Schedules ------------------------
  PlayerProfiles: withStateGuard((ctx, ops) => ({
    playerProfiles: ctx.state === "empty" ? [] : ops.playerProfiles,
  })),

  ProfilesAdmin: withStateGuard((ctx) => ({
    profiles: ctx.state === "empty" ? [] : STORY_ADMIN_PROFILES,
  })),

  SetDevicePlayerBinding: withStateGuard((ctx) => {
    const deviceID = asString(ctx.variables.deviceID);
    const profileID = asString(ctx.variables.profileID);
    const displayName = asString(ctx.variables.displayName);
    let updated: DeviceInfo | undefined;
    ctx.store.devices = ctx.store.devices.map((d) => {
      if (d.deviceID !== deviceID) return d;
      updated = {
        ...d,
        playerProfileID: profileID,
        playerDisplayName: displayName || d.name,
      };
      return updated;
    });
    return {
      setDevicePlayerBinding: updated ?? {
        ...STORY_DEVICES[1],
        deviceID,
        playerProfileID: profileID,
        playerDisplayName: displayName || STORY_DEVICES[1].name,
      },
    };
  }),

  ClearDevicePlayerBinding: withStateGuard((ctx) => {
    const deviceID = asString(ctx.variables.deviceID);
    let updated: DeviceInfo | undefined;
    ctx.store.devices = ctx.store.devices.map((d) => {
      if (d.deviceID !== deviceID) return d;
      const { playerProfileID: _p, playerDisplayName: _n, ...rest } = d;
      updated = rest;
      return rest;
    });
    return { clearDevicePlayerBinding: updated ?? { ...STORY_DEVICES[1], deviceID } };
  }),

  EnforcedFilters: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") return { profiles: [], plugins: [] };
    return { profiles: ops.enforcedProfiles, plugins: ops.enforcedPlugins };
  }),

  AccessSchedule: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    return {
      accessSchedule: ops.accessSchedules[profileID] ?? { profileID, windows: [] },
    };
  }),

  SetAccessSchedule: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    const windows = Array.isArray(ctx.variables.windows)
      ? (ctx.variables.windows as AccessScheduleInfo["windows"])
      : [];
    const next: AccessScheduleInfo = { profileID, windows };
    ops.accessSchedules[profileID] = next;
    return { setAccessSchedule: next };
  }),

  PendingAccessRequests: withStateGuard((ctx, ops) => ({
    pendingaccessrequests: ctx.state === "empty" ? [] : ops.accessRequests,
  })),

  ResolveAccessRequest: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    const verdict = asString(ctx.variables.verdict, "granted");
    let resolved: AccessRequestInfo | undefined;
    ops.accessRequests = ops.accessRequests.map((req) => {
      if (req.id !== id) return req;
      resolved = { ...req, status: "resolved", verdict, responder: "prof-russell" };
      if (verdict === "granted") {
        ops.accessGrants = [
          {
            profileID: req.profileID,
            mediaID: req.mediaID,
            requestID: req.id,
            actorProfileID: "prof-russell",
            createdAt: new Date().toISOString(),
            updatedAt: new Date().toISOString(),
          },
          ...ops.accessGrants,
        ];
      }
      return resolved;
    });
    return { resolveaccessrequest: resolved ?? ops.accessRequests[0] };
  }),

  AccessGrantsForProfile: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") return { accessgrantsforprofile: [] };
    const profileID = asString(ctx.variables.profileID);
    return {
      accessgrantsforprofile: ops.accessGrants.filter((g) => g.profileID === profileID),
    };
  }),

  RevokeAccessGrant: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    const mediaID = asString(ctx.variables.mediaID);
    ops.accessGrants = ops.accessGrants.filter(
      (g) => !(g.profileID === profileID && g.mediaID === mediaID),
    );
    return { revokeaccessgrant: { profileID, mediaID } };
  }),

  SetCertificationCeiling: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    const pluginID = asString(ctx.variables.pluginID);
    const ceiling = asString(ctx.variables.ceiling);
    let updated: EnforcedFilterProfile | undefined;
    ops.enforcedProfiles = ops.enforcedProfiles.map((p) => {
      if (p.id !== profileID) return p;
      const rest = p.certificationCeilings.filter((c) => c.pluginID !== pluginID);
      const nextCeilings = ceiling ? [...rest, { pluginID, ceiling, allowUnrated: false }] : rest;
      updated = { ...p, certificationCeilings: nextCeilings };
      return updated;
    });
    return {
      setCertificationCeiling: {
        id: profileID,
        certificationCeilings: updated?.certificationCeilings ?? [],
      },
    };
  }),

  SetProfileLibraries: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    const libraryIDs = Array.isArray(ctx.variables.libraryIDs)
      ? (ctx.variables.libraryIDs as string[])
      : [];
    ops.enforcedProfiles = ops.enforcedProfiles.map((p) =>
      p.id === profileID ? { ...p, libraryIDs } : p,
    );
    return { setProfileLibraries: { id: profileID, libraryIDs } };
  }),

  SetExtensionPreauthorization: withStateGuard((ctx) => ({
    setExtensionPreauthorization: {
      profileID: asString(ctx.variables.profileID),
      enabled: asBoolean(ctx.variables.enabled),
    },
  })),

  UpdateProfile: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    const result: Record<string, unknown> = { id: profileID };
    if ("remoteMaxBitrate" in ctx.variables) {
      const bps = asNumber(ctx.variables.remoteMaxBitrate, 0);
      ops.enforcedProfiles = ops.enforcedProfiles.map((p) =>
        p.id === profileID ? { ...p, remoteMaxBitrate: bps } : p,
      );
      result.remoteMaxBitrate = bps;
    }
    if ("maxConcurrentStreams" in ctx.variables) {
      result.maxConcurrentStreams = asNumber(ctx.variables.maxConcurrentStreams, 0);
    }
    if ("name" in ctx.variables) result.name = asString(ctx.variables.name);
    if ("kind" in ctx.variables) result.kind = asString(ctx.variables.kind);
    if ("disabled" in ctx.variables) result.disabled = asBoolean(ctx.variables.disabled);
    return { updateProfile: result };
  }),

  // --- API Credentials -----------------------------------------------------
  APITokens: withStateGuard((ctx, ops) => ({
    apiTokens: ctx.state === "empty" ? [] : ops.apiTokens,
  })),

  CreateAPIToken: withStateGuard((ctx, ops) => {
    const info: APITokenInfo = {
      id: `tok-${Date.now()}`,
      name: asString(ctx.variables.name, "New Token"),
      createdAt: new Date().toISOString(),
      revoked: false,
    };
    ops.apiTokens = [info, ...ops.apiTokens];
    return {
      createApiToken: {
        token: "bf_adm_live_9f8e7d6c5b4a3210fedcba9876543210",
        info,
      },
    };
  }),

  RevokeAPIToken: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    let updated: APITokenInfo | undefined;
    ops.apiTokens = ops.apiTokens.map((t) => {
      if (t.id !== id) return t;
      updated = { ...t, revoked: true };
      return updated;
    });
    return { revokeApiToken: updated ?? ops.apiTokens[0] };
  }),

  APIKeys: withStateGuard((ctx, ops) => ({
    apiKeys: ctx.state === "empty" ? [] : ops.apiKeys,
  })),

  CreateAPIKey: withStateGuard((ctx, ops) => {
    const info: ScopedAPIKeyInfo = {
      id: `key-${Date.now()}`,
      name: asString(ctx.variables.name, "New Key"),
      scopes: Array.isArray(ctx.variables.scopes) ? (ctx.variables.scopes as string[]) : [],
      profileID: "prof-russell",
      createdAt: new Date().toISOString(),
      revoked: false,
    };
    ops.apiKeys = [info, ...ops.apiKeys];
    return {
      createApiKey: {
        key: "bf_key_4a2b8c9d0e1f2a3b4c5d6e7f8a9b0c1d",
        info,
      },
    };
  }),

  RevokeAPIKey: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    let updated: ScopedAPIKeyInfo | undefined;
    ops.apiKeys = ops.apiKeys.map((k) => {
      if (k.id !== id) return k;
      updated = { ...k, revoked: true };
      return updated;
    });
    return { revokeApiKey: updated ?? ops.apiKeys[0] };
  }),

  // --- Jellyfin Compatibility ----------------------------------------------
  JellyfinCompat: withStateGuard((ctx, ops) => {
    if (ctx.state === "empty") {
      return {
        jellyfinCompat: {
          enabled: false,
          allowedCIDRs: [],
          trustedProxyCIDRs: [],
          libraries: [],
          profiles: [],
        } satisfies JellyfinCompatInfo,
      };
    }
    return { jellyfinCompat: ops.jellyfinCompat };
  }),

  SetJellyfinCompat: withStateGuard((ctx, ops) => {
    const next: JellyfinCompatInfo = { ...ops.jellyfinCompat };
    if (typeof ctx.variables.enabled === "boolean") next.enabled = ctx.variables.enabled;
    if (Array.isArray(ctx.variables.allowedCIDRs)) {
      next.allowedCIDRs = ctx.variables.allowedCIDRs as string[];
    }
    if (Array.isArray(ctx.variables.trustedProxyCIDRs)) {
      next.trustedProxyCIDRs = ctx.variables.trustedProxyCIDRs as string[];
    }
    if (Array.isArray(ctx.variables.libraryIDs)) {
      const allowedSet = new Set(ctx.variables.libraryIDs as string[]);
      next.libraries = next.libraries.map((l) => ({ ...l, allowed: allowedSet.has(l.id) }));
    }
    ops.jellyfinCompat = next;
    return { setJellyfinCompat: next };
  }),

  SetProfileIntegrationSignIn: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID);
    const enabled = asBoolean(ctx.variables.enabled);
    let updated = ops.jellyfinCompat.profiles[0];
    ops.jellyfinCompat = {
      ...ops.jellyfinCompat,
      profiles: ops.jellyfinCompat.profiles.map((p) => {
        if (p.id !== profileID) return p;
        updated = { ...p, integrationSignIn: enabled };
        return updated;
      }),
    };
    if (!enabled) {
      ops.jellyfinKeys = ops.jellyfinKeys.map((k) =>
        k.profileID === profileID && !k.revokedAt
          ? { ...k, revokedAt: new Date().toISOString() }
          : k,
      );
    }
    return { setProfileIntegrationSignIn: updated };
  }),

  JellyfinCompatKeys: withStateGuard((ctx, ops) => ({
    jellyfinCompatKeys: ctx.state === "empty" ? [] : ops.jellyfinKeys,
  })),

  CreateJellyfinCompatKey: withStateGuard((ctx, ops) => {
    const profileID = asString(ctx.variables.profileID, "prof-russell");
    const profileName =
      ops.jellyfinCompat.profiles.find((p) => p.id === profileID)?.name ?? "Russell";
    const key: JellyfinCompatKeyInfo = {
      id: `jf-key-${Date.now()}`,
      profileID,
      profileName,
      name: asString(ctx.variables.name, "Integration Key"),
      scopes: ["read", "refresh"],
      createdAt: new Date().toISOString(),
    };
    ops.jellyfinKeys = [key, ...ops.jellyfinKeys];
    return {
      createJellyfinCompatKey: {
        token: "jf_compat_7e8d9c0a1b2c3d4e5f6a7b8c",
        key,
      },
    };
  }),

  RevokeJellyfinCompatKey: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    let updated = ops.jellyfinKeys[0];
    ops.jellyfinKeys = ops.jellyfinKeys.map((k) => {
      if (k.id !== id) return k;
      updated = { ...k, revokedAt: new Date().toISOString() };
      return updated;
    });
    return { revokeJellyfinCompatKey: updated };
  }),

  // --- Webhooks ------------------------------------------------------------
  Webhooks: withStateGuard((ctx, ops) => ({
    webhooks: ctx.state === "empty" ? [] : ops.webhooks,
  })),

  WebhookSettings: withStateGuard((_ctx, ops) => ({
    webhookSettings: ops.webhookSettings,
  })),

  WebhookDeliveries: withStateGuard((ctx, ops) => ({
    webhookDeliveries: ctx.state === "empty" ? [] : ops.webhookDeliveries,
  })),

  SaveWebhook: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id) || `hook-${Date.now()}`;
    const existing = ops.webhooks.find((w) => w.id === id);
    const saved: WebhookEndpointInfo = {
      id,
      name: asString(ctx.variables.name, existing?.name ?? "Webhook"),
      format: asString(ctx.variables.format, existing?.format ?? "discord"),
      url: asString(ctx.variables.url) || existing?.url || "https://hooks.beamfall.example/...",
      eventKinds: Array.isArray(ctx.variables.eventKinds)
        ? (ctx.variables.eventKinds as string[])
        : (existing?.eventKinds ?? []),
      disabled: asBoolean(ctx.variables.disabled, existing?.disabled ?? false),
      allowPrivateNetwork: asBoolean(
        ctx.variables.allowPrivateNetwork,
        existing?.allowPrivateNetwork ?? false,
      ),
      secretSet: Boolean(asString(ctx.variables.secret)) || Boolean(existing?.secretSet),
      from: asString(ctx.variables.from, existing?.from ?? ""),
      to: Array.isArray(ctx.variables.to) ? (ctx.variables.to as string[]) : (existing?.to ?? []),
      username: asString(ctx.variables.username, existing?.username ?? ""),
      problem: "",
    };
    ops.webhooks = existing
      ? ops.webhooks.map((w) => (w.id === id ? saved : w))
      : [saved, ...ops.webhooks];
    return { saveWebhook: saved };
  }),

  DeleteWebhook: withStateGuard((ctx, ops) => {
    const id = asString(ctx.variables.id);
    ops.webhooks = ops.webhooks.filter((w) => w.id !== id);
    return { deleteWebhook: true };
  }),

  TestWebhook: withStateGuard((ctx, ops) => {
    const endpointID = asString(ctx.variables.id, "hook-1");
    ops.webhookDeliveries = [
      {
        endpointID,
        eventKind: "webhook.test",
        outcome: "delivered",
        statusClass: "2xx",
        attempts: 1,
        durationMs: 42,
        at: new Date().toISOString(),
        test: true,
      },
      ...ops.webhookDeliveries,
    ];
    return {
      testWebhook: {
        ok: true,
        statusClass: "2xx",
        diagnostic: "",
        durationMs: 42,
      },
    };
  }),

  SetWebhookSettings: withStateGuard((ctx, ops) => {
    ops.webhookSettings = {
      ...ops.webhookSettings,
      publicBaseURL: asString(ctx.variables.publicBaseURL),
    };
    return { setWebhookSettings: ops.webhookSettings };
  }),

  // --- REST endpoints (DeviceUploadGrants & SignInSecurity) ----------------
  "/api/media/upload-grants": withStateGuard((ctx, ops) => ({
    grants: ctx.state === "empty" ? [] : ops.uploadGrants,
  })),

  "/api/setup": withStateGuard((_ctx, ops) => ({
    required: false,
    tokenRequired: false,
    securityMode: ops.securityMode,
  })),

  "/api/web/signin-security": withStateGuard((ctx, ops) => {
    const body = ctx.body as { mode?: string } | undefined;
    ops.securityMode = body?.mode === "strict" ? "strict" : "home";
    return { securityMode: ops.securityMode };
  }),

  "/api/web/oidc/status": withStateGuard((ctx) =>
    ctx.state === "empty"
      ? { enabled: false }
      : {
          enabled: true,
          providerName: "Pocket ID",
          issuer: "https://id.beamfall.example",
        },
  ),

  "/api/web/oidc/links": withStateGuard((ctx) => {
    if (ctx.method === "DELETE") {
      const urlObj = new URL(ctx.url, "http://localhost");
      return {
        subjectKey: urlObj.searchParams.get("subject") ?? "sub-1",
        removed: true,
      };
    }
    const body = ctx.body as { profileID?: string; subject?: string } | undefined;
    return {
      profileID: body?.profileID ?? "prof-russell",
      subjectKey: body?.subject ?? "sub-1",
    };
  }),

  // --- Fallback for unnamed GraphQL queries & parameterized REST routes ----
  "*": withStateGuard((ctx, ops) => {
    const path = ctx.url.split("?")[0] ?? ctx.url;

    // Unnamed GraphQL queries (e.g. retentionRules)
    if (path === "/api/graphql" && ctx.query) {
      if (ctx.query.includes("retentionRules")) {
        return { retentionRules: ctx.state === "empty" ? [] : ops.retentionRules };
      }
      return undefined;
    }

    // DELETE /api/media/upload-grants/:id
    if (path.startsWith("/api/media/upload-grants/") && ctx.method === "DELETE") {
      const id = decodeURIComponent(path.slice("/api/media/upload-grants/".length));
      const grant = ops.uploadGrants.find((g) => g.id === id) ??
        ops.uploadGrants[0] ?? {
          id,
          libraryID: "lib-docs",
          deviceID: "dev-phone",
          profileID: "prof-elena",
          createdAt: "2026-12-15T11:10:00Z",
          expiresAt: "2026-12-15T17:10:00Z",
        };
      ops.uploadGrants = ops.uploadGrants.filter((g) => g.id !== id);
      return { grant };
    }

    return undefined;
  }),
};
