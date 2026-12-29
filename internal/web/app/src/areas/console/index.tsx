import {
  Activity,
  Boxes,
  Cable,
  Clock,
  Database,
  Flag,
  Gauge,
  HardDrive,
  History,
  Home,
  KeyRound,
  Layers,
  Lock,
  type LucideProps,
  Network,
  PanelsTopLeft,
  Plug,
  RadioTower,
  Rocket,
  Rss,
  ScrollText,
  ServerCog,
  ShieldAlert,
  ShieldCheck,
  Stethoscope,
  Store,
  TriangleAlert,
  Users,
  Webhook,
} from "lucide-react";
import { type ComponentType, type ReactElement, Suspense, useEffect, useState } from "react";
import { Link, Navigate, NavLink, Route, Routes, useLocation } from "react-router";
import {
  fetchLibraryRootProblems,
  ROOT_PROBLEM_LABEL,
} from "@/components/beamfall/LibraryRootHealth";
import { EmptyState, StatusChip } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import { SectionMenu } from "@/components/chrome/SectionMenu";
import { RevealSetting, SettingsMenuIntro } from "@/components/chrome/SettingsMenuIntro";
import { WorkspaceHeading } from "@/components/layout/WorkspaceHeading";
import { Button } from "@/components/ui/button";
import { AdvancedSettingsSwitch, useAdvancedSettings } from "@/lib/advancedSettings";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { fetchBackupKeyStatus, fetchLibraryHealth, fetchSetupState } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { jobKindLabel, jobTargetDetail } from "@/lib/jobDisplay";
import { lazyRoute } from "@/lib/lazyRoute";
import { useManageCapabilities } from "@/lib/manageCapabilities";
import { useRegister } from "@/lib/register";
import { useSession } from "@/lib/session";
import { APP_STORE_FIREWALL_PATHS } from "@/lib/settingsIndex";
import { cn } from "@/lib/utils";
import type { StringKey } from "@/strings";
import { enrollPathFor, enrollReturnPath } from "../enroll/returnTo";
import { AdminGate } from "./AdminGate";
import { AdminSessionBadge, type AdminSessionState } from "./AdminSessionBadge";
import { fetchConsoleJobs, redactJobLogPayload, unresolvedFailedJobs } from "./lib/jobQueue";
import { healthAttention, jobAttentionSummary, libraryFoldersLink } from "./lib/overviewAttention";
import { PairingRequestsProvider } from "./lib/pairingRequests";
import { OwnerTasks } from "./OwnerTasks";
import { PairingPrompt } from "./PairingPrompt";
import { ConsolePageTitle, Section } from "./Section";
import { HostGraphs, LiveSessionCount } from "./sections/Dashboard";
import { RemoteAccess } from "./sections/RemoteAccess";
import {
  fetchHasBrowsableContent,
  firstValueOpen,
  SetupChecklist,
} from "./sections/SetupChecklist";
import { useAsync } from "./useAsync";
import "./console.css";

const BackupExportPage = lazyRoute(() =>
  import("../manage/pages/BackupExportPage").then((m) => ({
    default: m.BackupExportPage as ComponentType<never>,
  })),
);
const OperationsPage = lazyRoute(() =>
  import("../manage/pages/OperationsPage").then((m) => ({
    default: m.OperationsPage as ComponentType<never>,
  })),
);
const AccessAdmin = lazyRoute(() =>
  import("./sections/AccessAdmin").then((m) => ({
    default: m.AccessAdmin as ComponentType<never>,
  })),
);
const ScheduleAdmin = lazyRoute(() =>
  import("./sections/AccessAdmin").then((m) => ({
    default: m.ScheduleAdmin as ComponentType<never>,
  })),
);
const ActivityLog = lazyRoute(() =>
  import("./sections/ActivityLog").then((m) => ({
    default: m.ActivityLog as ComponentType<never>,
  })),
);
const ApiCredentials = lazyRoute(() =>
  import("./sections/ApiCredentials").then((m) => ({
    default: m.ApiCredentials as ComponentType<never>,
  })),
);
const Capabilities = lazyRoute(() =>
  import("./sections/Capabilities").then((m) => ({
    default: m.Capabilities as ComponentType<never>,
  })),
);
const Config = lazyRoute(() =>
  import("./sections/Config").then((m) => ({
    default: m.Config as ComponentType<never>,
  })),
);
const LiveSessions = lazyRoute(() =>
  import("./sections/Dashboard").then((m) => ({
    default: m.LiveSessions as ComponentType<never>,
  })),
);
const FeedDefaults = lazyRoute(() =>
  import("./sections/FeedDefaults").then((m) => ({
    default: m.FeedDefaults as ComponentType<never>,
  })),
);
const Health = lazyRoute(() =>
  import("./sections/Health").then((m) => ({
    default: m.Health as ComponentType<never>,
  })),
);
const ItemReports = lazyRoute(() =>
  import("./sections/ItemReports").then((m) => ({
    default: m.ItemReports as ComponentType<never>,
  })),
);
const JellyfinCompat = lazyRoute(() =>
  import("./sections/JellyfinCompat").then((m) => ({
    default: m.JellyfinCompat as ComponentType<never>,
  })),
);
const Libraries = lazyRoute(() =>
  import("./sections/Libraries").then((m) => ({
    default: m.Libraries as ComponentType<never>,
  })),
);
const Sources = lazyRoute(() =>
  import("./sections/Libraries").then((m) => ({
    default: m.Sources as ComponentType<never>,
  })),
);
const NavOverridePage = lazyRoute(() =>
  import("./sections/NavOverridePage").then((m) => ({
    default: m.NavOverridePage as ComponentType<never>,
  })),
);
const UpdateAwareness = lazyRoute(() =>
  import("./sections/Operations").then((m) => ({
    default: m.UpdateAwareness as ComponentType<never>,
  })),
);
const OperationsControls = lazyRoute(() =>
  import("./sections/OperationsControls").then((m) => ({
    default: m.OperationsControls as ComponentType<never>,
  })),
);
const PlaybackStalls = lazyRoute(() =>
  import("./sections/PlaybackStalls").then((m) => ({
    default: m.PlaybackStalls as ComponentType<never>,
  })),
);
const PlayHistory = lazyRoute(() =>
  import("./sections/PlayHistory").then((m) => ({
    default: m.PlayHistory as ComponentType<never>,
  })),
);
const PluginStore = lazyRoute(() =>
  import("./sections/PluginStore").then((m) => ({
    default: m.PluginStore as ComponentType<never>,
  })),
);
const Plugins = lazyRoute(() =>
  import("./sections/Plugins").then((m) => ({
    default: m.Plugins as ComponentType<never>,
  })),
);
const MigrationWizard = lazyRoute(() =>
  import("./sections/RemoteAccess").then((m) => ({
    default: m.MigrationWizard as ComponentType<never>,
  })),
);
const Restrictions = lazyRoute(() =>
  import("./sections/Restrictions").then((m) => ({
    default: m.Restrictions as ComponentType<never>,
  })),
);
const Retention = lazyRoute(() =>
  import("./sections/Retention").then((m) => ({
    default: m.Retention as ComponentType<never>,
  })),
);
const ServerLogs = lazyRoute(() =>
  import("./sections/ServerLogs").then((m) => ({
    default: m.ServerLogs as ComponentType<never>,
  })),
);
const Webhooks = lazyRoute(() =>
  import("./sections/Webhooks").then((m) => ({
    default: m.Webhooks as ComponentType<never>,
  })),
);

// The Console section nav (ADR-0007 §4 enumeration), grouped into operator
// clusters: getting the server set up, the content plane, who can see it, what
// it's doing right now, and how it's reached + automated. Each entry is a route
// under /console; `path === ""` is the index. Labels reuse existing keys.
interface NavItem {
  path: string;
  label: StringKey;
  icon: ComponentType<LucideProps>;
  element: ReactElement;
  placement: string;
  // Hidden from the rail in the Normal view unless it is the current page (CORE-1117).
  advanced?: boolean;
}

interface NavGroup {
  label: StringKey;
  items: NavItem[];
}

export const CONSOLE_IA_PLACEMENTS = [
  "0080:Overview",
  "0064:Library/Libraries",
  "0069:Library/Identification",
  "0070:Library/Plugins",
  "0071:Library/Navigation",
  "0030:Library/Feed defaults",
  "0074:Monitor/Live Sessions",
  "0007:Monitor/Play History",
  "0075:Monitor/Operations",
  "0076:Monitor/Operations",
  "0073:Monitor/Activity & Logs",
  "0042:Monitor/Library Health",
  "0061:Monitor/Library Health",
  "0086:Access/Profiles & Devices",
  "0081:Access/Profiles & Devices",
  "0087:Access/Schedules & Policy",
  "0012:Access/Remote Access",
  "0018:Access/Remote Access",
  "0025:Access/Remote Access",
  "0013:Access/API Keys",
  "0040:Access/API Keys",
  "0004:Access/Restrictions",
  "0077:Maintain/Backup & Export",
  "0078:Maintain/Trash & Retention",
  "0051:Maintain/Trash & Retention",
  "0037:Maintain/Migration",
  "0079:Maintain/Updates",
  "0013:Maintain/Server Config",
] as const;

function Overview() {
  const t = useT();
  const { data, loading } = useAsync(fetchSetupState);
  const needsLibrary = !loading && data && !data.hasLibrary;
  const needsOwner = !loading && data && !data.hasOwnerProfile;
  // A missing or unreadable Library folder is never "nothing needs attention"
  // (CORE-1606); the checklist leads the page until first value is reached.
  const rootProblems = useAsync(fetchLibraryRootProblems).data ?? [];
  const browse = useAsync(fetchHasBrowsableContent);
  const jobs = useAsync(fetchConsoleJobs);
  // Needs attention also reads Library health, failed jobs and the backup key
  // (CORE-2310), so it agrees with the pages that report them. Each read is
  // best-effort: a failed one adds no rows.
  const health = useAsync(fetchLibraryHealth);
  const backupKey = useAsync(fetchBackupKeyStatus);
  // Decide only once every answer is in, so a set-up server's Overview does
  // not flash the checklist at the top and then drop it to the bottom.
  const checklistFirst =
    !loading &&
    !browse.loading &&
    !jobs.loading &&
    firstValueOpen(data, browse.data, jobs.failed ? null : jobs.data);
  const queue = [
    needsLibrary && {
      to: "/console/libraries",
      label: "consoleOverviewNeedsLibrary" as const,
    },
    needsOwner && {
      to: "/console/access",
      label: "consoleOverviewNeedsOwner" as const,
    },
    backupKey.data?.pending && {
      to: "/console/backups",
      label: "consoleAttentionBackupKey" as const,
    },
  ].filter(Boolean) as { to: string; label: StringKey }[];
  const failedJobs = unresolvedFailedJobs(jobs.failed ? [] : (jobs.data ?? []));
  const healthRows = healthAttention(health.failed ? null : health.data);
  const attentionCount = queue.length + rootProblems.length + failedJobs.length + healthRows.length;

  const libraryState =
    needsLibrary || rootProblems.length > 0 || healthRows.length > 0
      ? "consoleAttentionReview"
      : "consoleOverviewReady";

  return (
    <div className="space-y-10">
      {/* The page h1 already names the route, so this Section titles the status strip. */}
      <Section heading="consoleOverviewStatus" lead="consoleOverviewLead">
        <div className="console-status-strip">
          {(
            [
              ["consoleOverviewServer", t("consoleOverviewReady"), false],
              ["libraries", t(libraryState), libraryState === "consoleAttentionReview"],
              [
                "jobs",
                failedJobs.length > 0
                  ? t("consoleOverviewJobsFailed", { count: failedJobs.length })
                  : t("consoleOverviewReady"),
                failedJobs.length > 0,
              ],
            ] as const
          ).map(([label, state, warn]) => (
            <div className="console-status-cell" key={label}>
              <span className="console-status-label">{t(label)}</span>
              <span className="console-status-value">
                <span
                  className="console-status-dot"
                  data-tone={warn ? "amber" : "green"}
                  aria-hidden
                />
                {state}
              </span>
            </div>
          ))}
          <Link className="console-status-cell" to="/console/sessions">
            <span className="console-status-label">{t("liveSessionsHeading")}</span>
            <LiveSessionCount />
          </Link>
        </div>
      </Section>

      <Section heading="consoleNeedsAttentionHeading" lead="consoleNeedsAttentionLead">
        {attentionCount === 0 ? (
          <EmptyState message="consoleNeedsAttentionEmpty" />
        ) : (
          <div className="console-card">
            {rootProblems.map((problem) => (
              <Link
                className="console-triage-row"
                key={`${problem.libraryID}:${problem.root}`}
                to={libraryFoldersLink(problem.libraryID)}
              >
                <span className="min-w-0 break-all">
                  {t("libraryRootAttention", { library: problem.title, path: problem.root })}
                </span>
                <StatusChip tone="red">{t(ROOT_PROBLEM_LABEL[problem.reason])}</StatusChip>
              </Link>
            ))}
            {failedJobs.map((job) => {
              const error = job.error ? redactJobLogPayload(job.error) : "";
              const summary = jobAttentionSummary(job);
              const showDetails =
                !!error && (!!summary || error.length > 200 || error.includes("\n"));
              const description = summary ? t(summary) : showDetails ? "" : error;
              const target = jobTargetDetail(job);
              const title = t("consoleAttentionJobFailed", { job: jobKindLabel(job.kind, t) });
              return (
                <div className="console-triage-item" key={job.id}>
                  <Link
                    className="console-triage-row"
                    // A failed job on a Library folder is fixed at that folder (CORE-2309).
                    to={
                      job.target?.libraryID && job.target.root
                        ? libraryFoldersLink(job.target.libraryID)
                        : "/console/operations"
                    }
                  >
                    <span className="min-w-0 break-words">
                      {title}
                      {target && (
                        <span className="block break-all text-xs text-muted-foreground">
                          {target}
                        </span>
                      )}
                      {description && (
                        <span className="block text-xs text-muted-foreground">{description}</span>
                      )}
                    </span>
                    <StatusChip tone="red">{t("jobStatusFailed")}</StatusChip>
                  </Link>
                  {showDetails && (
                    <details className="px-4 pb-3 text-xs text-muted-foreground">
                      <summary className="w-fit cursor-pointer">
                        {t("consoleAttentionDetails")}
                      </summary>
                      <p className="mt-2 whitespace-pre-wrap break-words">{error}</p>
                    </details>
                  )}
                </div>
              );
            })}
            {healthRows.map((row) => (
              <Link className="console-triage-row" key={row.dimension} to={row.to}>
                <span>
                  {t("consoleAttentionHealthCount", { label: t(row.label), count: row.count })}
                </span>
                <StatusChip tone="amber">{t("consoleAttentionReview")}</StatusChip>
              </Link>
            ))}
            {queue.map((row) => (
              <Link className="console-triage-row" key={row.label} to={row.to}>
                <span>{t(row.label)}</span>
                <StatusChip tone="amber">{t("consoleAttentionReview")}</StatusChip>
              </Link>
            ))}
          </div>
        )}
      </Section>

      {checklistFirst && <SetupChecklist />}

      <OwnerTasks />

      <HostGraphs />

      {!checklistFirst && <SetupChecklist />}
    </div>
  );
}

// Exported so the test can check the settings search's MENU_PAGES against it.
export const CONSOLE_NAV_GROUPS: NavGroup[] = [
  {
    label: "consoleOverviewHeading",
    items: [
      {
        path: "",
        label: "consoleOverviewHeading",
        icon: Home,
        element: <Overview />,
        placement: "Overview",
      },
    ],
  },
  {
    label: "consoleMonitorGroup",
    items: [
      {
        path: "operations",
        label: "consoleOperationsDestination",
        icon: Gauge,
        // The one page for jobs (CORE-2014): the queue and governor, then the
        // schedules and watchers that were Manage's Jobs page.
        element: (
          <div className="space-y-8">
            <OperationsControls />
            <OperationsPage />
          </div>
        ),
        placement: "Monitor/Operations",
      },
      {
        path: "sessions",
        label: "liveSessionsHeading",
        icon: Users,
        element: <LiveSessions />,
        placement: "Monitor/Live Sessions",
      },
      {
        path: "history",
        label: "playHistoryHeading",
        icon: History,
        element: <PlayHistory />,
        placement: "Monitor/Play History",
      },
      {
        path: "stalls",
        label: "playbackStallsHeading",
        icon: TriangleAlert,
        element: <PlaybackStalls />,
        placement: "Monitor/Play History",
      },
      {
        path: "reports",
        label: "itemReportsHeading",
        icon: Flag,
        element: <ItemReports />,
        placement: "Monitor/Library Health",
      },
      {
        path: "health",
        label: "libraryHealthHeading",
        icon: Stethoscope,
        element: <Health />,
        placement: "Monitor/Library Health",
      },
      {
        path: "activity",
        advanced: true,
        label: "activityLogHeading",
        icon: Activity,
        element: <ActivityLog />,
        placement: "Monitor/Activity & Logs",
      },
      {
        path: "logs",
        label: "serverLogsHeading",
        icon: ScrollText,
        element: <ServerLogs />,
        placement: "Monitor/Activity & Logs",
      },
    ],
  },
  {
    label: "consoleLibraryGroup",
    items: [
      {
        path: "libraries",
        label: "libraries",
        icon: Boxes,
        element: <Libraries />,
        placement: "Library/Libraries",
      },
      {
        path: "sources",
        label: "librarySources",
        icon: RadioTower,
        element: <Sources />,
        placement: "Library/Sources",
      },
      {
        path: "plugins",
        label: "consoleConfigPlugins",
        icon: Plug,
        element: <Plugins />,
        placement: "Library/Plugins",
      },
      {
        path: "plugin-store",
        label: "pluginStoreHeading",
        icon: Store,
        element: <PluginStore />,
        placement: "Library/Plugins",
      },
      {
        path: "navigation",
        advanced: true,
        label: "navOverrideHeading",
        icon: PanelsTopLeft,
        element: <NavOverridePage />,
        placement: "Library/Navigation",
      },
      {
        path: "feeds",
        label: "feedDefaultsNav",
        icon: Rss,
        element: <FeedDefaults />,
        placement: "Library/Feed defaults",
      },
    ],
  },
  {
    label: "consoleAccessRailGroup",
    items: [
      {
        path: "access",
        label: "consoleAccessGroup",
        icon: ShieldCheck,
        element: <AccessAdmin />,
        placement: "Access/Profiles & Devices",
      },
      {
        path: "schedules",
        label: "navParentalControls",
        icon: Clock,
        element: <ScheduleAdmin />,
        placement: "Access/Schedules & Policy",
      },
      {
        path: "remote",
        label: "remoteAccessHeading",
        icon: Network,
        element: <RemoteAccess />,
        placement: "Access/Remote Access",
      },
      {
        path: "api",
        advanced: true,
        label: "navApiKeys",
        icon: KeyRound,
        element: <ApiCredentials />,
        placement: "Access/API Keys",
      },
      {
        path: "webhooks",
        advanced: true,
        label: "webhooksHeading",
        icon: Webhook,
        element: <Webhooks />,
        placement: "Access/Webhooks",
      },
      {
        path: "jellyfin-compat",
        advanced: true,
        label: "navJellyfinCompat",
        icon: Cable,
        element: <JellyfinCompat />,
        placement: "Access/Jellyfin Compatibility",
      },
      {
        path: "restrictions",
        label: "navUnlockRestricted",
        icon: ShieldAlert,
        element: <Restrictions />,
        placement: "Access/Restrictions",
      },
    ],
  },
  {
    label: "consoleMaintainGroup",
    items: [
      {
        path: "backups",
        label: "backupHeading",
        icon: Database,
        element: <BackupExportPage />,
        placement: "Maintain/Backup & Export",
      },
      {
        path: "retention",
        advanced: true,
        label: "navLeavingSoonRules",
        icon: Clock,
        element: <Retention />,
        placement: "Maintain/Trash & Retention",
      },
      {
        path: "identification",
        advanced: true,
        label: "navOptionalFeatures",
        icon: Layers,
        element: <Capabilities />,
        placement: "Library/Identification",
      },
      {
        path: "migrate",
        label: "jobKindMigration",
        icon: Rocket,
        element: <MigrationWizard />,
        placement: "Maintain/Migration",
      },
      {
        path: "updates",
        label: "navUpdateNotifications",
        icon: HardDrive,
        element: <UpdateAwareness />,
        placement: "Maintain/Updates",
      },
      {
        path: "config",
        label: "consolePlaybackHeading",
        icon: ServerCog,
        element: <Config />,
        placement: "Maintain/Server Config",
      },
    ],
  },
];

// Old URLs of a page that moved. Each one lands on the page that now owns the
// same purpose, never on another feature's page (CORE-0059).
export const ROUTE_ALIASES = [
  { path: "capabilities", to: "/console/identification" },
  // Layout & Navigation became the Navigation page (CORE-5036).
  { path: "layout", to: "/console/navigation" },
  { path: "operations-controls", to: "/console/operations" },
  { path: "playback-cache", to: "/console/operations" },
  // Audiobook checks are part of Library health (CORE-5036).
  { path: "audiobook-health", to: "/console/health" },
];

function groupsForHost(appStoreHost: boolean): NavGroup[] {
  if (!appStoreHost) return CONSOLE_NAV_GROUPS;
  return CONSOLE_NAV_GROUPS.map((group) => ({
    ...group,
    items: group.items
      .filter((item) => !APP_STORE_FIREWALL_PATHS.has(item.path))
      .map((item) => {
        if (item.path === "remote") {
          return {
            ...item,
            element: <RemoteAccess suppressDispatchSurfaces />,
          };
        }
        if (item.path === "plugins") {
          return {
            ...item,
            element: <Plugins suppressAddonSurfaces />,
          };
        }
        return item;
      }),
  })).filter((group) => group.items.length > 0);
}

// The foot of the rail, visible at every width: the one Normal/Advanced switch
// (CORE-1117), then the active-session status: the Console is "unlocked" as
// visible STATE (design system: admin is visible state, never a hidden mode),
// with the lock action. On a phone it folds to one row, the switch then Lock
// Console, and the status line is left to screen readers: the top-bar badge
// already shows the session there (CORE-4060, console.css).
function SessionBar({ onLock }: { onLock: () => void }) {
  const t = useT();
  return (
    <div className="console-session-bar">
      <AdvancedSettingsSwitch className="console-advanced-switch" />
      <span className="console-session-lead">
        <span className="console-session-dot" aria-hidden />
        {t("consoleActiveLead")}
      </span>
      {/* The short word keeps the phone row on one line (CORE-4060). */}
      <Button
        variant="ghost"
        size="sm"
        onClick={onLock}
        aria-label={t("adminLock")}
        className="console-session-lock -ml-2"
      >
        <Lock className="console-nav-icon" aria-hidden />
        {t("relock")}
      </Button>
    </div>
  );
}

// The Normal view leaves out Advanced destinations, except the page the operator
// is on, and any group that is then empty. Every route stays registered.
function visibleNavGroups(groups: NavGroup[], advanced: boolean, pathname: string): NavGroup[] {
  if (advanced) return groups;
  return groups
    .map((group) => ({
      ...group,
      items: group.items.filter((item) => !item.advanced || pathname === `/console/${item.path}`),
    }))
    .filter((group) => group.items.length > 0);
}

function ConsoleNav({ groups }: { groups: NavGroup[] }) {
  const t = useT();
  const { pathname } = useLocation();
  const [advanced] = useAdvancedSettings();
  return (
    <div className="console-nav">
      {visibleNavGroups(groups, advanced, pathname).map((group) => (
        <div className="console-nav-group" key={group.label}>
          {/* A group of one destination with the group's own name (Overview) shows
              only the link, so the name is not repeated (CORE-2310). */}
          {!(group.items.length === 1 && group.items[0].label === group.label) && (
            <p className="console-nav-group-label">{t(group.label)}</p>
          )}
          {group.items.map((item) => {
            const Icon = item.icon;
            return (
              <NavLink
                key={item.path}
                to={item.path ? `/console/${item.path}` : "/console"}
                end={item.path === ""}
                className={({ isActive }) => cn("console-nav-link", isActive && "is-active")}
              >
                <Icon className="console-nav-icon" aria-hidden />
                {t(item.label)}
              </NavLink>
            );
          })}
        </div>
      ))}
    </div>
  );
}

function ConsoleSettingsMenuIntro() {
  const { visibleManagePage } = useManageCapabilities();
  return <SettingsMenuIntro area="console" visibleManagePage={visibleManagePage} />;
}

// CONSOLE (Admin, ADR-0007 §4): the operator surface — onboarding wizard,
// Libraries, Plugins, server/transcode config, Profiles & access, Operations
// (jobs + live sessions), Library Health, remote access/ingest/migration, API
// credentials, and the activity log. Admin-session gated; Workbench register.
//
// Any enrolled adult Profile may reach the Console AdminGate; the server-side
// Admin Session check enforces owner/admin eligibility. MANAGER status is
// intentionally orthogonal to Console administration (ADR-0060 §8).
export function ConsoleArea() {
  const { setRegister } = useRegister();
  const { loading, needsEnroll } = useSession();
  const t = useT();
  const location = useLocation();
  const appStoreHost = isBeamfallAppStoreHost();
  const groups = groupsForHost(appStoreHost);
  const allItems = groups.flatMap((g) => g.items);
  const routeTitle = allItems.find((item) =>
    item.path === ""
      ? /^\/console\/?$/.test(location.pathname)
      : location.pathname === `/console/${item.path}`,
  )?.label;

  const [adminSession, setAdminSession] = useState<AdminSessionState | null>(null);

  useEffect(() => setRegister("manage"), [setRegister]);

  if (loading) {
    return (
      <AppShell>
        <p className="text-sm text-muted-foreground">{t("loading")}</p>
      </AppShell>
    );
  }

  // An unenrolled browser is a true enrollment state, not a Console-authority
  // lock — route it to the enroll/setup hand-off. A non-adult (managed) Profile,
  // however, must NOT be silently bounced (ADR-0085 §30): it falls through to
  // the AdminGate, which renders the explicit "not adult" locked reason.
  if (needsEnroll) {
    // A TV's sign-in QR (CORE-3710) goes straight to the enroll gate, which
    // brings the phone back to this approval once it has signed in.
    const next = enrollReturnPath(location.pathname, location.search);
    return <Navigate to={next ? enrollPathFor(location.pathname, location.search) : "/"} replace />;
  }

  return (
    <AppShell
      actions={
        adminSession ? (
          <AdminSessionBadge key={adminSession.expiresAt} {...adminSession} />
        ) : undefined
      }
    >
      <div className="console-area">
        {/* The route's one h1 (also while the AdminGate is locked); each Section title is an h2. */}
        {!adminSession && <h1 className="sr-only">{t(routeTitle ?? "consoleHeading")}</h1>}
        <AdminGate onSessionChange={setAdminSession}>
          {(lock) => (
            <PairingRequestsProvider>
              <div className="console-layout">
                <SectionMenu
                  label={t("consoleHeading")}
                  className="console-rail"
                  current={t(routeTitle ?? "consoleHeading")}
                  footer={<SessionBar onLock={lock} />}
                >
                  {appStoreHost ? (
                    <SettingsMenuIntro area="console" />
                  ) : (
                    <ConsoleSettingsMenuIntro />
                  )}
                  <ConsoleNav groups={groups} />
                </SectionMenu>
                <div className="console-content">
                  <ConsolePageTitle.Provider value={t(routeTitle ?? "consoleHeading")}>
                    {adminSession && (
                      <div className="sr-only md:not-sr-only md:mb-5">
                        <WorkspaceHeading title={t(routeTitle ?? "consoleHeading")} />
                      </div>
                    )}
                    <RevealSetting />
                    <Suspense
                      fallback={<p className="text-sm text-muted-foreground">{t("loading")}</p>}
                    >
                      <Routes>
                        {allItems.map((item) => (
                          <Route key={item.path} path={item.path} element={item.element} />
                        ))}
                        {ROUTE_ALIASES.map((route) => (
                          <Route
                            key={route.path}
                            path={route.path}
                            element={<Navigate to={route.to} replace />}
                          />
                        ))}
                        <Route path="*" element={<Navigate to="/console" replace />} />
                      </Routes>
                    </Suspense>
                  </ConsolePageTitle.Provider>
                </div>
                <PairingPrompt />
              </div>
            </PairingRequestsProvider>
          )}
        </AdminGate>
      </div>
    </AppShell>
  );
}
