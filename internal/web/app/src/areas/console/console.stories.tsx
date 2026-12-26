import type { Meta, StoryObj } from "@storybook/react-vite";
import { type ReactNode, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Button } from "@/components/ui/button";
import type { PairingRequest } from "@/lib/graphql";
import type {
  ConsoleConfigInfo,
  DeviceInfo,
  HostMetricsInfo,
  JobInfo,
  LibraryHealthInfo,
  LibraryInfo,
  LiveSessionInfo,
  NavigationManifest,
  PluginCatalogResultInfo,
  PluginRegistryConfigInfo,
  PluginSummary,
  ProfileAdminInfo,
  RemoteAccessInfo,
  SetupState,
  UnmatchedItemInfo,
  WatcherStatusInfo,
} from "@/lib/graphql/types";
import type { ProviderKey } from "@/lib/providerKeys";
import type { SessionState } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import { AdminSessionBadge } from "./AdminSessionBadge";
import { PairingRequestsProvider } from "./lib/pairingRequests";
import { OwnerTasks } from "./OwnerTasks";
import { PairingPrompt } from "./PairingPrompt";
import { ProviderKeyRow } from "./ProviderKeys";
import { Section } from "./Section";
import { HostGraphs, LiveSessions } from "./sections/Dashboard";
import { Devices } from "./sections/Devices";
import { Health } from "./sections/Health";
import { Libraries } from "./sections/Libraries";
import { PluginStore } from "./sections/PluginStore";
import { Plugins } from "./sections/Plugins";
import { Profiles } from "./sections/Profiles";
import { RemoteAccess } from "./sections/RemoteAccess";
import { SetupChecklist } from "./sections/SetupChecklist";

if (typeof globalThis.ResizeObserver === "undefined") {
  globalThis.ResizeObserver = class ResizeObserverStub {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
}

const CONSOLE_MANIFEST: NavigationManifest = {
  profileID: "profile-owner",
  revealed: false,
  generatedAt: "2026-12-15T12:00:00Z",
  libraries: [
    {
      id: "lib-films",
      title: "Films",
      pluginID: "beamfall.tmdb",
      previewClips: true,
      icon: "film",
    },
    {
      id: "lib-music",
      title: "Music",
      pluginID: "beamfall.musicbrainz",
      previewClips: false,
      icon: "music",
    },
    {
      id: "lib-home",
      title: "Home Videos",
      pluginID: null,
      previewClips: true,
      icon: "folder",
    },
  ],
  layouts: [],
  navigation: [],
  theme: { accentColor: "var(--beam-gold-500)" },
};

const CONSOLE_SESSION: SessionState = {
  session: {
    profileID: "profile-owner",
    profile: "adult",
    deviceRole: "manager",
    revealed: false,
    revealPinSet: true,
  },
  manifest: CONSOLE_MANIFEST,
  profiles: [
    { id: "profile-owner", name: "Ada", kind: "adult", avatar: "star" },
    { id: "profile-kid", name: "Sam", kind: "managed", avatar: "rocket" },
  ],
  loading: false,
  needsEnroll: false,
  accessEnded: false,
  error: null,
  isManager: true,
  revealed: false,
  refresh: async () => {},
  promote: async () => {},
  reveal: async () => false,
  relock: async () => {},
  switchProfile: async () => {},
  refreshProfiles: async () => {},
  refreshSession: async () => {},
};

const MOCK_LIBRARIES: LibraryInfo[] = [
  {
    id: "lib-films",
    title: "Films",
    pluginID: "beamfall.tmdb",
    roots: ["/srv/media/films"],
    previewClips: true,
    restricted: false,
    showOnHome: true,
    icon: "film",
  },
  {
    id: "lib-music",
    title: "Music",
    pluginID: "beamfall.musicbrainz",
    roots: ["/srv/media/music"],
    previewClips: false,
    restricted: false,
    showOnHome: true,
    icon: "music",
  },
  {
    id: "lib-home",
    title: "Home Videos",
    pluginID: null,
    roots: ["/srv/media/home-videos"],
    previewClips: true,
    restricted: false,
    showOnHome: true,
    icon: "folder",
  },
];

const MOCK_PLUGINS: PluginSummary[] = [
  {
    id: "beamfall.tmdb",
    displayName: { en: "TMDB Film Metadata" },
  },
  {
    id: "beamfall.musicbrainz",
    displayName: { en: "MusicBrainz Audio" },
  },
];

const MOCK_CONSOLE_CONFIG: ConsoleConfigInfo = {
  backgroundWorkers: 4,
  updateCheckEnabled: true,
  updateCheckChannel: "stable",
  remoteEnrollmentEnabled: true,
  remoteMaxBitrate: 12_000_000,
  viewerPairingCodesDisabled: false,
  eventsRetentionDays: 180,
  sessionLifetimeDays: 30,
  deviceExpiryDays: 30,
  adminSessionMinutes: 15,
  stripPhotoMetadata: true,
  lanViewerAutoJoin: true,
  plugins: [
    {
      id: "beamfall.tmdb",
      displayName: { en: "TMDB Film Metadata" },
      active: true,
      controlPolicy: "auto",
      config: [
        {
          name: "language",
          type: "string",
          label: { en: "Metadata language" },
          required: false,
          default: "en-US",
          value: "en-US",
          configured: true,
        },
      ],
      permissions: [
        {
          kind: "network",
          label: { en: "Metadata lookup" },
          description: { en: "Queries api.themoviedb.org for film metadata and artwork." },
          highRisk: false,
        },
      ],
      status: [{ id: "ready", label: { en: "Status" }, state: "ok", detail: "Reachable" }],
      actions: [],
      scrapers: [
        {
          pluginID: "beamfall.tmdb",
          scraperID: "tmdb-api",
          displayName: "TMDB API",
          kind: "metadata",
          endpoint: "https://api.themoviedb.org",
          authRef: "tmdb-v3",
          authStyle: "bearer",
          credentialRequired: true,
          credentialConfigured: false,
          credentialStatus: "missing",
          credentialHelp: {
            label: { en: "TMDB API Key" },
            helpURL: "https://www.themoviedb.org/settings/api",
            helpLabel: { en: "Get a key" },
          },
        },
      ],
    },
    {
      id: "beamfall.musicbrainz",
      displayName: { en: "MusicBrainz Audio" },
      active: true,
      controlPolicy: "auto",
      config: [],
      permissions: [],
      status: [{ id: "ready", label: { en: "Status" }, state: "ok", detail: "Active" }],
      actions: [],
      scrapers: [],
    },
  ],
};

const MOCK_SETUP_STATE: SetupState = {
  adminPasswordSet: true,
  hasLibrary: true,
  hasOwnerProfile: true,
  pluginsActivated: true,
  complete: true,
};

const MOCK_JOBS: JobInfo[] = [
  {
    id: "job-scan-films",
    kind: "scan",
    status: "completed",
    progress: { current: 142, total: 142, unit: "items" },
    target: { libraryID: "lib-films", libraryTitle: "Films" },
  },
];

const MOCK_HEALTH: LibraryHealthInfo[] = [
  {
    libraryID: "lib-films",
    title: "Films",
    counts: {
      broken: 1,
      duplicate: 2,
      unmatched: 3,
      "scrape-failure": 1,
      "missing-artwork": 4,
    },
  },
  {
    libraryID: "lib-music",
    title: "Music",
    counts: {
      broken: 0,
      duplicate: 0,
      unmatched: 0,
      "scrape-failure": 0,
      "missing-artwork": 2,
    },
  },
  {
    libraryID: "lib-home",
    title: "Home Videos",
    counts: {
      broken: 0,
      duplicate: 1,
      "no-scraper": 5,
    },
  },
];

const MOCK_UNMATCHED: UnmatchedItemInfo[] = [
  {
    mediaID: "unm-1",
    title: "Meridian.Protocol.2026.1080p",
    pluginID: "beamfall.tmdb",
    scraperID: "tmdb",
    confidence: 0.62,
    threshold: 0.75,
    failureReason: "below-threshold",
  },
  {
    mediaID: "unm-2",
    title: "Northern.Array.S02E04",
    pluginID: "beamfall.tmdb",
    scraperID: "tmdb",
    confidence: 0.55,
    threshold: 0.75,
    failureReason: "ambiguous",
  },
  {
    mediaID: "unm-3",
    title: "Solaris.Drift.2023",
    pluginID: "beamfall.tmdb",
    scraperID: "tmdb",
    confidence: 0,
    threshold: 0.75,
    failureReason: "no-candidates",
  },
];

const MOCK_WATCHERS: WatcherStatusInfo[] = [
  { libraryID: "lib-films", title: "Films", state: "watching" },
  { libraryID: "lib-music", title: "Music", state: "watching" },
  { libraryID: "lib-home", title: "Home Videos", state: "watching" },
];

const MOCK_LIVE_SESSIONS: LiveSessionInfo[] = [
  {
    sessionID: "sess-1",
    deviceID: "dev-tv",
    deviceName: "Living Room Apple TV",
    profileID: "profile-owner",
    profileName: "Ada",
    mediaID: "media-1",
    title: "The Meridian Protocol",
    transcoding: false,
    playMethod: "direct",
    playReason: "",
    bitrate: 14_800_000,
    positionSeconds: 1845,
    durationSeconds: 5400,
  },
  {
    sessionID: "sess-2",
    deviceID: "dev-phone",
    deviceName: "Pixel 9 Pro",
    profileID: "profile-kid",
    profileName: "Sam",
    mediaID: "media-2",
    title: "Northern Array · S02E04",
    transcoding: true,
    playMethod: "transcode",
    playReason: "video-codec",
    bitrate: 3_200_000,
    positionSeconds: 610,
    durationSeconds: 2640,
  },
];

function buildMetricSamples(): HostMetricsInfo {
  const base = Date.parse("2026-12-15T11:00:00Z");
  const samples = Array.from({ length: 12 }, (_, idx) => ({
    at: new Date(base + idx * 300_000).toISOString(),
    cpuPercent: 18 + ((idx * 11) % 34),
    cpuKnown: true,
    memoryUsedBytes: (4.2 + (idx % 4) * 0.35) * 1024 ** 3,
    memoryTotalBytes: 16 * 1024 ** 3,
    sentBytesPerSecond: (1.8 + (idx % 5) * 0.9) * 1024 ** 2,
    receivedBytesPerSecond: (0.4 + (idx % 3) * 0.25) * 1024 ** 2,
  }));
  return { intervalSeconds: 300, samples };
}

const MOCK_HOST_METRICS = buildMetricSamples();

const MOCK_DEVICES: DeviceInfo[] = [
  {
    deviceID: "dev-browser",
    name: "Studio MacBook Pro (Chrome)",
    role: "manager",
    revoked: false,
    current: true,
    signedIn: true,
  },
  {
    deviceID: "dev-tv",
    name: "Living Room Apple TV",
    role: "viewer",
    revoked: false,
    current: false,
    signedIn: true,
    playerProfileID: "player-living-room",
    playerDisplayName: "Living Room TV",
  },
  {
    deviceID: "dev-tablet",
    name: "Kitchen iPad",
    role: "viewer",
    revoked: false,
    current: false,
    signedIn: true,
  },
];

const MOCK_REMOTE_ACCESS: RemoteAccessInfo = {
  plainHTTPPublicWarning: false,
  directHTTPS: {
    enabled: true,
    domain: "media.beamfall.example",
    certState: "issued",
  },
  relay: {
    enabled: true,
    endpoint: "wss://relay.beamfall.com",
    publicHost: "relay.beamfall.example",
    connectionState: "connected",
  },
  portMapping: {
    enabled: true,
    state: "mapped",
    protocol: "upnp",
    internalPort: 8443,
    externalPort: 8443,
  },
  endpoints: [
    { kind: "lan", url: "https://192.168.1.40:8443" },
    { kind: "direct-https", url: "https://media.beamfall.example:8443" },
  ],
  reachability: {
    checkedAt: "2026-12-15T11:50:00Z",
    verdicts: [
      { path: "direct", reachable: true, method: "relay_dial_back" },
      { path: "relay", reachable: true, method: "relay" },
    ],
  },
};

const MOCK_PROFILES_ADMIN: ProfileAdminInfo[] = [
  {
    id: "profile-owner",
    name: "Ada",
    kind: "adult",
    disabled: false,
    avatar: "star",
    entryPinSet: true,
  },
  {
    id: "profile-kid",
    name: "Sam",
    kind: "managed",
    disabled: false,
    avatar: "rocket",
    entryPinSet: false,
  },
];

const MOCK_PLUGIN_CATALOG: PluginCatalogResultInfo = {
  stale: false,
  offlineMode: false,
  entries: [
    {
      registryID: "official",
      pluginID: "beamfall.tmdb",
      version: "1.4.2",
      sdkFloor: "1.0.0",
      sdkCeiling: "1.9.0",
      deliveryRef: "ghcr.io/beamfall/plugin-tmdb:1.4.2",
      artifactSHA256: "e3b0c44298fc1c149afbf4c8996fb924",
      license: "MIT",
      official: true,
      installed: true,
      installedVersion: "1.4.2",
      staged: false,
      stale: false,
    },
    {
      registryID: "official",
      pluginID: "beamfall.opensubtitles",
      version: "2.1.0",
      sdkFloor: "1.0.0",
      sdkCeiling: "1.9.0",
      deliveryRef: "ghcr.io/beamfall/plugin-subtitles:2.1.0",
      artifactSHA256: "9b74c9897bac770ffc029102a200c5de",
      license: "Apache-2.0",
      official: true,
      installed: false,
      staged: false,
      stale: false,
    },
  ],
};

const MOCK_PLUGIN_REGISTRIES: PluginRegistryConfigInfo = {
  offlineMode: false,
  historyCount: 2,
  pendingRestart: false,
  registries: [
    {
      id: "official",
      name: "Beamfall Official Registry",
      baseURL: "https://plugins.beamfall.com",
      publicKeys: [{ kid: "k1", publicKey: "ed25519:beamfall-official" }],
      allowThirdParty: false,
      official: true,
      enabled: true,
    },
  ],
};

function createIdleEventStreamResponse(signal?: AbortSignal | null): Response {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      signal?.addEventListener("abort", () => {
        try {
          controller.close();
        } catch {
          // already closed
        }
      });
    },
  });
  return new Response(stream, {
    status: 200,
    headers: { "Content-Type": "text/event-stream" },
  });
}

function MockConsoleBackend({
  pairingRequests = [],
  children,
}: {
  pairingRequests?: PairingRequest[];
  children: ReactNode;
}) {
  const originalFetchRef = useRef<typeof fetch | null>(null);
  const pairingRef = useRef<PairingRequest[]>(pairingRequests);
  pairingRef.current = pairingRequests;

  const mockFetch = useMemo<typeof fetch>(() => {
    return async (input, init) => {
      const url =
        typeof input === "string" ? input : input instanceof Request ? input.url : String(input);

      if (url.endsWith("/api/events")) {
        return createIdleEventStreamResponse(init?.signal);
      }

      if (url.endsWith("/api/pairing-requests")) {
        return new Response(JSON.stringify({ requests: pairingRef.current }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (
        url.endsWith("/api/pairing-requests/approve") ||
        url.endsWith("/api/pairing-requests/deny")
      ) {
        const body = init?.body ? (JSON.parse(String(init.body)) as { code?: string }) : {};
        pairingRef.current = pairingRef.current.filter((req) => req.code !== body.code);
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (url.endsWith("/api/media/upload-grants")) {
        return new Response(JSON.stringify({ grants: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (url.endsWith("/api/graphql") && init?.body) {
        const parsed = JSON.parse(String(init.body)) as {
          query?: string;
          variables?: Record<string, unknown>;
        };
        const q = parsed.query ?? "";
        const opMatch = /\b(?:query|mutation)\s+([A-Za-z0-9_]+)/.exec(q);
        const op = opMatch?.[1] ?? "";

        let data: Record<string, unknown> = {};
        switch (op) {
          case "SetupState":
            data = { setupState: MOCK_SETUP_STATE };
            break;
          case "Jobs":
            data = { jobs: MOCK_JOBS };
            break;
          case "SourceItems":
            data = {
              sourceItems: [
                { id: "m-1", kind: "media", mediaClass: "video", title: "The Meridian Protocol" },
              ],
            };
            break;
          case "Libraries":
            data = { libraries: MOCK_LIBRARIES };
            break;
          case "Plugins":
            data = { plugins: MOCK_PLUGINS };
            break;
          case "UnmatchedQueue":
            data = { unmatchedQueue: MOCK_UNMATCHED };
            break;
          case "LibraryHealth":
            data = { libraryHealth: MOCK_HEALTH };
            break;
          case "ConsoleConfig":
            data = { consoleConfig: MOCK_CONSOLE_CONFIG };
            break;
          case "ConsolePluginStanding":
            data = {
              consoleConfig: {
                plugins: [
                  { id: "beamfall.tmdb", provenance: "First-Party", trustState: "Trusted" },
                  { id: "beamfall.musicbrainz", provenance: "First-Party", trustState: "Trusted" },
                ],
              },
            };
            break;
          case "WatcherStatus":
            data = { watcherStatus: MOCK_WATCHERS };
            break;
          case "LiveSessions":
            data = { liveSessions: MOCK_LIVE_SESSIONS };
            break;
          case "MySessions":
            data = { mySessions: { sessions: [], streamTokens: [] } };
            break;
          case "HostMetrics":
            data = { hostMetrics: MOCK_HOST_METRICS };
            break;
          case "Devices":
            data = { devices: MOCK_DEVICES };
            break;
          case "PlayerProfiles":
            data = {
              playerProfiles: [
                {
                  id: "player-living-room",
                  name: "Living Room TV",
                  walkUpEnabled: true,
                },
              ],
            };
            break;
          case "RemoteAccess":
            data = { remoteAccess: MOCK_REMOTE_ACCESS };
            break;
          case "ProfilesAdmin":
            data = { profiles: MOCK_PROFILES_ADMIN };
            break;
          case "Schedules":
            data = { schedules: [] };
            break;
          case "SkipDetectionEnabled":
            data = {
              skipDetectionEnabled: [
                { libraryID: "lib-films", enabled: true },
                { libraryID: "lib-music", enabled: false },
              ],
            };
            break;
          case "SonicAnalysisEnabled":
            data = {
              sonicAnalysisEnabled: [{ libraryID: "lib-music", enabled: true, available: true }],
            };
            break;
          case "TrashedLibraries":
            data = { trashedLibraries: [] };
            break;
          case "PluginCatalog":
            data = { pluginCatalog: MOCK_PLUGIN_CATALOG };
            break;
          case "PluginRegistries":
            data = { pluginRegistries: MOCK_PLUGIN_REGISTRIES };
            break;
          case "FetchPluginRegistryKeys":
            data = { fetchPluginRegistryKeys: [] };
            break;
          case "PluginDiagnostics":
            data = { pluginDiagnostics: [] };
            break;
          case "Importers":
            data = { importers: [] };
            break;
          case "QBittorrentIngest":
            data = { qbittorrentIngest: { configured: false } };
            break;
          case "UpdateStatus":
            data = {
              updateStatus: {
                state: "upToDate",
                enabled: true,
                channel: "stable",
                currentVersion: "0.9.4",
                latestVersion: "0.9.4",
                updateAvailable: false,
              },
            };
            break;
          default:
            data = {};
            break;
        }
        return new Response(JSON.stringify({ data }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }

      if (originalFetchRef.current) {
        return originalFetchRef.current(input, init);
      }
      return new Response(JSON.stringify({ data: {} }), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    };
  }, []);

  if (originalFetchRef.current === null && globalThis.fetch !== mockFetch) {
    originalFetchRef.current = globalThis.fetch;
  }
  globalThis.fetch = mockFetch;

  useLayoutEffect(() => {
    globalThis.fetch = mockFetch;
  }, [mockFetch]);

  useEffect(() => {
    globalThis.fetch = mockFetch;
    return () => {
      if (originalFetchRef.current && globalThis.fetch === mockFetch) {
        globalThis.fetch = originalFetchRef.current;
      }
    };
  }, [mockFetch]);

  return (
    <SessionContext.Provider value={CONSOLE_SESSION}>
      <div className="console-area mx-auto max-w-5xl space-y-8">{children}</div>
    </SessionContext.Provider>
  );
}

const meta: Meta = {
  title: "Console/Admin Views",
  tags: ["autodocs"],
  parameters: {
    register: "console",
  },
};

export default meta;

type Story = StoryObj;

export const SectionBuildingBlock: Story = {
  render: () => (
    <MockConsoleBackend>
      <div className="space-y-6">
        <Section
          heading="ownerTasksHeading"
          lead="ownerTasksLead"
          actions={
            <Button type="button" size="sm" variant="outline">
              Refresh
            </Button>
          }
        >
          <div className="console-card console-card-pad text-sm text-muted-foreground">
            Standard Console section body using Workbench card chrome.
          </div>
        </Section>

        <Section heading="remoteEnrollHeading" lead="remoteEnrollLead" collapsible defaultOpen>
          <p className="m-0 text-sm text-muted-foreground">
            Collapsible secondary section rendered inside a CollapsibleCard.
          </p>
        </Section>
      </div>
    </MockConsoleBackend>
  ),
};

export const AdminSessionBadges: Story = {
  render: () => {
    const activeExpiry = new Date(Date.now() + 14 * 60_000).toISOString();
    const expiringSoon = new Date(Date.now() + 75_000).toISOString();
    return (
      <MockConsoleBackend>
        <div className="flex flex-wrap items-center gap-4">
          <AdminSessionBadge expiresAt={activeExpiry} />
          <AdminSessionBadge expiresAt={expiringSoon} />
          <AdminSessionBadge />
        </div>
      </MockConsoleBackend>
    );
  },
};

const SAMPLE_PAIRING_REQUESTS: PairingRequest[] = [
  {
    code: "MNGR-4821",
    deviceName: "Studio MacBook Pro",
    platform: "macOS",
    requestedRole: "manager",
    lan: true,
    requestedAt: new Date(Date.now() - 15_000).toISOString(),
    expiresAt: new Date(Date.now() + 540_000).toISOString(),
  },
  {
    code: "VIEW-9034",
    deviceName: "Living Room TV",
    platform: "tvOS",
    requestedRole: "viewer",
    lan: false,
    requestedAt: new Date(Date.now() - 40_000).toISOString(),
    expiresAt: new Date(Date.now() + 420_000).toISOString(),
  },
];

export const PairingPromptCard: Story = {
  render: () => (
    <MockConsoleBackend pairingRequests={SAMPLE_PAIRING_REQUESTS}>
      <PairingRequestsProvider>
        <div className="max-w-lg">
          <PairingPrompt />
        </div>
      </PairingRequestsProvider>
    </MockConsoleBackend>
  ),
};

export const SetupChecklistView: Story = {
  render: () => (
    <MockConsoleBackend>
      <SetupChecklist />
    </MockConsoleBackend>
  ),
};

export const OwnerTasksOverview: Story = {
  render: () => (
    <MockConsoleBackend>
      <OwnerTasks />
    </MockConsoleBackend>
  ),
};

const SAMPLE_PROVIDER_KEYS: ProviderKey[] = [
  {
    authRef: "tmdb-v3",
    pluginIDs: ["beamfall.tmdb"],
    hosts: ["api.themoviedb.org"],
    status: "missing",
    label: "TMDB Film Metadata",
    required: true,
    credentialHelp: {
      label: { en: "TMDB API Key" },
      helpURL: "https://www.themoviedb.org/settings/api",
      helpLabel: { en: "Get a key" },
    },
  },
  {
    authRef: "fanart-tv",
    pluginIDs: ["beamfall.fanart"],
    hosts: ["webservice.fanart.tv"],
    status: "configured",
    label: "Fanart.tv Artwork",
    required: false,
  },
  {
    authRef: "tvdb-v4",
    pluginIDs: ["beamfall.tvdb"],
    hosts: ["api4.thetvdb.com"],
    status: "invalid",
    label: "TheTVDB Series Key",
    required: true,
  },
];

export const ProviderKeyManagement: Story = {
  render: () => {
    const [note, setNote] = useState("");
    return (
      <MockConsoleBackend>
        <Section heading="taskProviderKeys" lead="taskProviderKeysLead">
          <div className="console-card console-card-pad divide-y divide-[var(--border-hairline)]">
            {SAMPLE_PROVIDER_KEYS.map((key) => (
              <ProviderKeyRow
                key={key.authRef}
                providerKey={key}
                onCredential={async () => {
                  setNote(`Updated credential for ${key.label ?? key.authRef}`);
                  return true;
                }}
              />
            ))}
          </div>
          {note && (
            <p role="status" className="text-xs text-muted-foreground">
              {note}
            </p>
          )}
        </Section>
      </MockConsoleBackend>
    );
  },
};

export const LiveDashboard: Story = {
  render: () => (
    <MockConsoleBackend>
      <div className="space-y-8">
        <LiveSessions />
        <HostGraphs />
      </div>
    </MockConsoleBackend>
  ),
};

export const LibraryHealthOverview: Story = {
  render: () => (
    <MockConsoleBackend>
      <Health />
    </MockConsoleBackend>
  ),
};

export const DevicesAndPairing: Story = {
  render: () => (
    <MockConsoleBackend pairingRequests={SAMPLE_PAIRING_REQUESTS}>
      <PairingRequestsProvider>
        <Devices />
      </PairingRequestsProvider>
    </MockConsoleBackend>
  ),
};

export const LibrariesOverview: Story = {
  render: () => (
    <MockConsoleBackend>
      <Libraries />
    </MockConsoleBackend>
  ),
};

export const PluginsAndStoreOverview: Story = {
  render: () => (
    <MockConsoleBackend>
      <div className="space-y-10">
        <Plugins />
        <PluginStore appStoreHost={false} />
      </div>
    </MockConsoleBackend>
  ),
};

export const ProfilesAndRemoteAccess: Story = {
  render: () => (
    <MockConsoleBackend>
      <div className="space-y-10">
        <Profiles />
        <RemoteAccess />
      </div>
    </MockConsoleBackend>
  ),
};
