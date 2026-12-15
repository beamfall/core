import type { Meta, StoryObj } from "@storybook/react-vite";
import { type ReactNode, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { expect, within } from "storybook/test";
import { ManageSection, ManageTable } from "@/components/beamfall/workbench";
import { TableBody, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type {
  BackupKeyStatusInfo,
  BackupStatusInfo,
  FeedSettingsInfo,
  FolderEntryInfo,
  LibraryInfo,
  LibraryTypeInfo,
  NavigationManifest,
  PluginSummary,
  RevealedBackupKeyInfo,
  SeedFolderInfo,
  SubscriptionInfo,
  UnmatchedItemInfo,
} from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import type { SessionState } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import { BackupKeySection } from "./pages/BackupKeySection";
import { BackupOpsSection } from "./pages/BackupOpsSection";
import { BulkOpsPage } from "./pages/BulkOpsPage";
import { FeedSettingsSection } from "./pages/FeedSettingsSection";
import { FeedSubscriptionRow } from "./pages/FeedSubscriptionRow";
import { LibrariesPage } from "./pages/LibrariesPage";
import { RenamePage } from "./pages/RenamePage";
import { RestrictionsPage } from "./pages/RestrictionsPage";
import { SeedFolderSection } from "./pages/SeedFolderSection";
import { SourceHealthNote } from "./pages/SourceHealthNote";
import { UnmatchedPage } from "./pages/UnmatchedPage";

if (typeof globalThis.ResizeObserver === "undefined") {
  globalThis.ResizeObserver = class ResizeObserverStub {
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver;
}

const MANAGE_MANIFEST: NavigationManifest = {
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
      id: "lib-podcasts",
      title: "Podcasts",
      pluginID: "beamfall.rss",
      previewClips: false,
      icon: "rss",
    },
  ],
  layouts: [],
  navigation: [],
  theme: { accentColor: "var(--beam-gold-500)" },
};

function makeSession(revealed: boolean, revealPinSet = true): SessionState {
  return {
    session: {
      profileID: "profile-owner",
      profile: "adult",
      deviceRole: "manager",
      revealed,
      revealPinSet,
    },
    manifest: MANAGE_MANIFEST,
    profiles: [{ id: "profile-owner", name: "Ada", kind: "adult", avatar: "star" }],
    loading: false,
    needsEnroll: false,
    accessEnded: false,
    error: null,
    isManager: true,
    revealed,
    refresh: async () => {},
    promote: async () => {},
    reveal: async () => true,
    relock: async () => {},
    switchProfile: async () => {},
    refreshProfiles: async () => {},
    refreshSession: async () => {},
  };
}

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
    sourceHealth: { state: "healthy", lastSuccessAt: "2026-12-15T11:45:00Z" },
  },
  {
    id: "lib-archive",
    title: "Mounted NAS Archive",
    pluginID: "beamfall.tmdb",
    roots: ["/mnt/nas/films"],
    previewClips: false,
    restricted: true,
    showOnHome: false,
    icon: "folder",
    sourceHealth: { state: "notAnswering", lastSuccessAt: "2026-12-14T22:10:00Z" },
  },
];

const MOCK_PLUGINS: PluginSummary[] = [
  {
    id: "beamfall.tmdb",
    displayName: { en: "TMDB Film Metadata" },
  },
  {
    id: "beamfall.rss",
    displayName: { en: "Podcasts & Feeds" },
  },
];

const MOCK_FOLDER_TREE: FolderEntryInfo = {
  name: "roots",
  path: "",
  kind: "folder",
  size: 0,
  modifiedAt: "",
  children: [
    {
      name: "Meridian Protocol (2026)",
      path: "/srv/media/films/Meridian Protocol (2026)",
      kind: "folder",
      size: 0,
      modifiedAt: "2026-12-10T18:00:00Z",
      children: [
        {
          name: "Meridian.Protocol.2026.2160p.mkv",
          path: "/srv/media/films/Meridian Protocol (2026)/Meridian.Protocol.2026.2160p.mkv",
          kind: "file",
          size: 8_420_000_000,
          modifiedAt: "2026-12-10T18:00:00Z",
        },
      ],
    },
    {
      name: "Solstice Drift (2026)",
      path: "/srv/media/films/Solstice Drift (2026)",
      kind: "folder",
      size: 0,
      modifiedAt: "2026-12-12T12:00:00Z",
      children: [],
    },
  ],
};

const MOCK_SEEDS: SeedFolderInfo[] = [
  {
    libraryID: "lib-podcasts",
    folder: "/srv/media/podcasts/orbital-telemetry",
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
    libraryID: "lib-podcasts",
    folder: "/srv/media/podcasts/field-notes",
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

const MOCK_BACKUP_KEY_PENDING: BackupKeyStatusInfo = {
  pending: true,
  expiresAt: "2026-12-30T00:00:00Z",
  daysLeft: 15,
};

const MOCK_REVEALED_KEY: RevealedBackupKeyInfo = {
  escrowID: "escrow-demo-1",
  backupKey: "beamfall-demo-key-not-a-real-secret-7a9f",
  expiresAt: "2026-12-30T00:00:00Z",
  daysLeft: 15,
};

const MOCK_BACKUP_STATUS: BackupStatusInfo = {
  backupFailedBanner: true,
  integrityFailedBanner: false,
  lastFailure: {
    at: "2026-12-14T03:15:00Z",
    failureClass: "destination-full",
    set: "nightly-nas",
  },
  lastSuccess: {
    at: "2026-12-13T03:00:00Z",
    failureClass: "",
    set: "nightly-nas",
  },
  lastIntegrityFailure: null,
  upgradeGate: "soft",
  lastDrill: {
    at: "2026-12-01T14:20:00Z",
    verified: true,
    set: "nightly-nas",
    reason: "",
  },
};

const MOCK_LIBRARY_TYPES: LibraryTypeInfo[] = [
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

const MOCK_UNMATCHED_ITEMS: UnmatchedItemInfo[] = [
  {
    mediaID: "unm-101",
    title: "The.Meridian.Protocol.2026.2160p",
    pluginID: "beamfall.tmdb",
    scraperID: "tmdb",
    confidence: 0.62,
    threshold: 0.75,
    candidateID: "tmdb:90421",
    candidateTitle: "The Meridian Protocol",
    failureReason: "below-threshold",
  },
  {
    mediaID: "unm-102",
    title: "Arctic.Relay.Raw.Transfer",
    pluginID: "beamfall.tmdb",
    scraperID: "tmdb",
    confidence: 0,
    threshold: 0.75,
    failureReason: "no-candidates",
  },
];

function MockManageBackend({
  session = makeSession(false),
  backupStatus = MOCK_BACKUP_STATUS,
  children,
}: {
  session?: SessionState;
  backupStatus?: BackupStatusInfo;
  children: ReactNode;
}) {
  const originalFetchRef = useRef<typeof fetch | null>(null);
  const backupStatusRef = useRef(backupStatus);
  backupStatusRef.current = backupStatus;

  const mockFetch = useMemo<typeof fetch>(() => {
    return async (input, init) => {
      const url =
        typeof input === "string" ? input : input instanceof Request ? input.url : String(input);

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
          case "Libraries":
            data = { libraries: MOCK_LIBRARIES };
            break;
          case "Plugins":
            data = { plugins: MOCK_PLUGINS };
            break;
          case "Jobs":
            data = { jobs: [] };
            break;
          case "FolderTree":
            data = { folderTree: MOCK_FOLDER_TREE };
            break;
          case "BrowseServerFolders":
            data = { browseServerFolders: MOCK_FOLDER_TREE };
            break;
          case "SubscriptionSeedFolders":
            data = { subscriptionSeedFolders: MOCK_SEEDS };
            break;
          case "AcceptSubscriptionSeedFolder":
            data = {
              acceptSubscriptionSeedFolder: {
                ...MOCK_SEEDS[0],
                state: "accepted",
              },
            };
            break;
          case "SkipSubscriptionSeedFolder":
            data = {
              skipSubscriptionSeedFolder: {
                ...MOCK_SEEDS[0],
                state: "skipped",
              },
            };
            break;
          case "BackupKeyStatus":
            data = { backupKeyStatus: MOCK_BACKUP_KEY_PENDING };
            break;
          case "RevealBackupKey":
            data = { revealBackupKey: MOCK_REVEALED_KEY };
            break;
          case "AcknowledgeBackupKey":
            data = {
              acknowledgeBackupKey: { pending: false, expiresAt: "", daysLeft: 0 },
            };
            break;
          case "AdminSession":
            data = {
              adminSession: {
                active: true,
                expiresAt: new Date(Date.now() + 60 * 60_000).toISOString(),
              },
            };
            break;
          case "BackupStatus":
            data = { backupStatus: backupStatusRef.current };
            break;
          case "AcknowledgeBackupBanner":
            data = {
              acknowledgeBackupBanner: {
                ...backupStatusRef.current,
                backupFailedBanner: false,
              },
            };
            break;
          case "SetBackupUpgradeGate":
            data = {
              setBackupUpgradeGate: {
                ...backupStatusRef.current,
                upgradeGate: String(parsed.variables?.gate ?? "soft"),
              },
            };
            break;
          case "LibraryTypes":
            data = { libraryTypes: MOCK_LIBRARY_TYPES };
            break;
          case "SetFeedSettings":
            data = {
              setFeedSettings: {
                viewerFollowAllowed: parsed.variables?.viewerFollowAllowed ?? true,
                defaultDownloadPolicy: parsed.variables?.defaultDownloadPolicy ?? "latest",
                defaultLatestN: parsed.variables?.defaultLatestN ?? 3,
                directoryCredentialSupported: true,
                directoryCredentialConfigured: true,
                directoryProvider: "Podcast Index",
              },
            };
            break;
          case "UnmatchedQueue":
            data = { unmatchedQueue: MOCK_UNMATCHED_ITEMS };
            break;
          case "MediaFiles":
            data = {
              mediaFiles: [
                {
                  id: "file-1",
                  path: "/srv/media/films/Meridian Protocol (2026)/Meridian.Protocol.2026.2160p.mkv",
                  sizeBytes: 8_420_000_000,
                },
              ],
            };
            break;
          case "FixMatchSources":
            data = { fixMatchSources: [] };
            break;
          case "FixMatchCurrent":
            data = { fixMatchCurrent: null };
            break;
          case "FixMatchLockedFields":
            data = { fixMatchLockedFields: [] };
            break;
          case "FixMatchCandidates":
            data = { fixMatchCandidates: [] };
            break;
          case "IdentifySearch":
            data = { identifySearch: [] };
            break;
          case "BulkEditPreview":
            data = { bulkEditPreview: [] };
            break;
          case "OrganizePreview":
            data = { organizePreview: [] };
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
    <SessionContext.Provider value={session}>
      <div className="manage-area mx-auto max-w-5xl space-y-6">{children}</div>
    </SessionContext.Provider>
  );
}

const meta: Meta = {
  title: "Manage/Library Manager Views",
  tags: ["autodocs"],
  parameters: {
    register: "manage",
  },
};

export default meta;

type Story = StoryObj;

export const SourceHealthNotes: Story = {
  render: () => (
    <MockManageBackend>
      <ManageSection title="Library Source Health">
        <div className="space-y-3">
          <div>
            <p className="m-0 text-sm font-medium">Mounted NAS Archive (Offline)</p>
            <SourceHealthNote
              sourceHealth={{ state: "notAnswering", lastSuccessAt: "2026-12-14T22:10:00Z" }}
            />
          </div>
          <div>
            <p className="m-0 text-sm font-medium">Remote Feed Mirror (Never reached)</p>
            <SourceHealthNote sourceHealth={{ state: "notAnswering", lastSuccessAt: null }} />
          </div>
        </div>
      </ManageSection>
    </MockManageBackend>
  ),
};

const SUBSCRIPTION_ROWS: SubscriptionInfo[] = [
  {
    id: "sub-orbit",
    libraryID: "lib-podcasts",
    feedURL: "https://feeds.example.org/orbital-telemetry.xml",
    title: "Orbital Telemetry Dispatch",
    root: "/srv/media/podcasts/orbital-telemetry",
    retentionKind: "keep-last-n",
    retentionN: 10,
    downloadPolicy: "latest",
    downloadLatestN: 3,
    entryCount: 148,
    downloadedCount: 10,
    catalogBytes: 4_850_000_000,
    lastPolledAt: "2026-12-15T11:30:00Z",
    nextPollAt: "2026-12-15T13:30:00Z",
    healthStatus: "ok",
    followers: 3,
  },
  {
    id: "sub-field",
    libraryID: "lib-podcasts",
    feedURL: "https://feeds.example.org/field-notes.xml",
    title: "Field Notes Radio",
    root: "/srv/media/podcasts/field-notes",
    retentionKind: "keep-all",
    retentionN: null,
    downloadPolicy: "new-only",
    downloadLatestN: 3,
    entryCount: 64,
    downloadedCount: 12,
    catalogBytes: 1_920_000_000,
    lastPolledAt: "2026-12-05T09:00:00Z",
    failingSince: "2026-12-05T10:00:00Z",
    nextPollAt: "2026-12-15T15:00:00Z",
    healthStatus: "warning",
    lastErrorClass: "timeout",
    followers: 1,
  },
];

function FeedSubscriptionTableStory() {
  const t = useT();
  const [rows, setRows] = useState<SubscriptionInfo[]>(SUBSCRIPTION_ROWS);
  const now = new Date("2026-12-15T12:00:00Z");

  return (
    <ManageSection title={t("subscriptions")}>
      <ManageTable>
        <TableHeader>
          <TableRow>
            <TableHead>{t("feedsManageColFeed")}</TableHead>
            <TableHead>{t("feedsManageColLibrary")}</TableHead>
            <TableHead>{t("feedsManageColFollowers")}</TableHead>
            <TableHead>{t("feedsManageColEntries")}</TableHead>
            <TableHead>{t("feedsManageColSize")}</TableHead>
            <TableHead>{t("feedsPolicyLabel")}</TableHead>
            <TableHead>{t("feedsManageColRetention")}</TableHead>
            <TableHead>{t("feedsManageColLastChecked")}</TableHead>
            <TableHead>{t("feedsManageColNextCheck")}</TableHead>
            <TableHead>{t("feedsManageColStatus")}</TableHead>
            <TableHead className="text-right">
              <span className="sr-only">{t("feedsManageColActions")}</span>
            </TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((sub) => (
            <FeedSubscriptionRow
              key={sub.id}
              subscription={sub}
              libraryTitle="Podcasts"
              now={now}
              onRefresh={async () => "queued"}
              onSave={async (target, edit) => {
                setRows((prev) =>
                  prev.map((row) =>
                    row.id === target.id
                      ? {
                          ...row,
                          downloadPolicy: edit.downloadPolicy,
                          downloadLatestN: edit.latestN,
                          retentionKind: edit.retentionKind,
                          retentionN: edit.retentionN,
                        }
                      : row,
                  ),
                );
                return true;
              }}
              onRemove={async (target) => {
                setRows((prev) => prev.filter((row) => row.id !== target.id));
              }}
            />
          ))}
        </TableBody>
      </ManageTable>
    </ManageSection>
  );
}

export const FeedSubscriptionTable: Story = {
  render: () => (
    <MockManageBackend>
      <FeedSubscriptionTableStory />
    </MockManageBackend>
  ),
};

export const SeedFolderImport: Story = {
  render: () => (
    <MockManageBackend>
      <SeedFolderSection
        libraries={[
          { id: "lib-podcasts", title: "Podcasts" },
          { id: "lib-audiobooks", title: "Audiobooks" },
        ]}
        onAccepted={() => {}}
      />
    </MockManageBackend>
  ),
};

export const BackupKeyAndOperations: Story = {
  render: () => (
    <MockManageBackend>
      <div className="space-y-6">
        <BackupKeySection />
        <BackupOpsSection envelope="demo-envelope-v1" setName="nightly-nas" />
      </div>
    </MockManageBackend>
  ),
};

function FeedSettingsStory() {
  const [settings, setSettings] = useState<FeedSettingsInfo>({
    viewerFollowAllowed: true,
    defaultDownloadPolicy: "latest",
    defaultLatestN: 3,
    directoryCredentialSupported: true,
    directoryCredentialConfigured: true,
    directoryProvider: "Podcast Index",
  });
  return <FeedSettingsSection settings={settings} onChange={setSettings} />;
}

export const FeedSettingsView: Story = {
  render: () => (
    <MockManageBackend>
      <FeedSettingsStory />
    </MockManageBackend>
  ),
};

export const LibrariesManagerView: Story = {
  render: () => (
    <MockManageBackend>
      <LibrariesPage renameEnabled />
    </MockManageBackend>
  ),
};

export const UnmatchedQueueView: Story = {
  render: () => (
    <MockManageBackend>
      <UnmatchedPage />
    </MockManageBackend>
  ),
};

export const BulkOperationsView: Story = {
  render: () => (
    <MockManageBackend>
      <BulkOpsPage />
    </MockManageBackend>
  ),
};

export const RestrictionsStates: Story = {
  render: () => (
    <div className="space-y-6">
      <MockManageBackend session={makeSession(false, true)}>
        <RestrictionsPage />
      </MockManageBackend>
      <MockManageBackend session={makeSession(true, true)}>
        <RestrictionsPage />
      </MockManageBackend>
    </div>
  ),
};

export const BatchRenameWorkbench: Story = {
  render: () => (
    <div className="manage-area mx-auto max-w-5xl space-y-6">
      <RenamePage initialFolder="/media/cinema" autoLoad />
    </div>
  ),
  play: async ({ canvasElement }) => {
    const canvas = within(canvasElement);
    await expect(
      await canvas.findAllByText("the.meridian.protocol.2026.1080p.bluray.[x265].mkv"),
    ).not.toHaveLength(0);
  },
};
