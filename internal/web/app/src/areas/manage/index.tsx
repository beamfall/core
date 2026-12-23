import {
  Bookmark,
  FileCog,
  FilePen,
  FileQuestion,
  FolderKanban,
  FolderTree,
  ImageIcon,
  LibraryBig,
  ListTodo,
  Lock,
  type LucideProps,
  Music,
  PanelsTopLeft,
  PencilLine,
  RadioTower,
  Rss,
  Shapes,
  ShieldAlert,
  Sparkles,
  Tags,
  Trash2,
  Upload,
  UserCog,
} from "lucide-react";
import {
  type ComponentType,
  type ReactNode,
  Suspense,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { matchRoutes, Navigate, NavLink, Route, Routes, useLocation } from "react-router";
import { IconHeading } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import { SectionMenu } from "@/components/chrome/SectionMenu";
import { RevealSetting, SettingsMenuIntro } from "@/components/chrome/SettingsMenuIntro";
import { AdvancedSettingsSwitch, useAdvancedSettings } from "@/lib/advancedSettings";
import { setAdminUnlockHandler } from "@/lib/api";
import { useT } from "@/lib/i18n";
import { lazyRoute } from "@/lib/lazyRoute";
import { manageWorkflow, useManageCapabilities } from "@/lib/manageCapabilities";
import { useRegister } from "@/lib/register";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { AdminGate, type AdminGateCopy } from "../console/AdminGate";
import "./manage.css";
import { LibrariesPage } from "./pages/LibrariesPage";

const ArtworkPage = lazyRoute(() =>
  import("./pages/ArtworkPage").then((m) => ({
    default: m.ArtworkPage as ComponentType<never>,
  })),
);
const BulkOpsPage = lazyRoute(() =>
  import("./pages/BulkOpsPage").then((m) => ({
    default: m.BulkOpsPage as ComponentType<never>,
  })),
);
const CollectionsPage = lazyRoute(() =>
  import("./pages/CollectionsPage").then((m) => ({
    default: m.CollectionsPage as ComponentType<never>,
  })),
);
const ConvertPage = lazyRoute(() =>
  import("./pages/ConvertPage").then((m) => ({
    default: m.ConvertPage as ComponentType<never>,
  })),
);
const CurationPage = lazyRoute(() =>
  import("./pages/CurationPage").then((m) => ({
    default: m.CurationPage as ComponentType<never>,
  })),
);
const EntityPage = lazyRoute(() =>
  import("./pages/EntityPage").then((m) => ({
    default: m.EntityPage as ComponentType<never>,
  })),
);
const FieldLocksPage = lazyRoute(() =>
  import("./pages/FieldLocksPage").then((m) => ({
    default: m.FieldLocksPage as ComponentType<never>,
  })),
);
const ItemMetadataPage = lazyRoute(() =>
  import("./pages/ItemMetadataPage").then((m) => ({
    default: m.ItemMetadataPage as ComponentType<never>,
  })),
);
const MarkersPage = lazyRoute(() =>
  import("./pages/MarkersPage").then((m) => ({
    default: m.MarkersPage as ComponentType<never>,
  })),
);
const MediaManagerPage = lazyRoute(() =>
  import("./pages/MediaManagerPage").then((m) => ({
    default: m.MediaManagerPage as ComponentType<never>,
  })),
);
const NavOverridePage = lazyRoute(() =>
  import("./pages/NavOverridePage").then((m) => ({
    default: m.NavOverridePage as ComponentType<never>,
  })),
);
const ProfilePage = lazyRoute(() =>
  import("./pages/ProfilePage").then((m) => ({
    default: m.ProfilePage as ComponentType<never>,
  })),
);
const RenamePage = lazyRoute(() =>
  import("./pages/RenamePage").then((m) => ({
    default: m.RenamePage as ComponentType<never>,
  })),
);
const RestrictionsPage = lazyRoute(() =>
  import("./pages/RestrictionsPage").then((m) => ({
    default: m.RestrictionsPage as ComponentType<never>,
  })),
);
const SongbookPage = lazyRoute(() =>
  import("./pages/SongbookPage").then((m) => ({
    default: m.SongbookPage as ComponentType<never>,
  })),
);
const SubscriptionsPage = lazyRoute(() =>
  import("./pages/SubscriptionsPage").then((m) => ({
    default: m.SubscriptionsPage as ComponentType<never>,
  })),
);
const TagsPage = lazyRoute(() =>
  import("./pages/TagsPage").then((m) => ({
    default: m.TagsPage as ComponentType<never>,
  })),
);
const TrashPage = lazyRoute(() =>
  import("./pages/TrashPage").then((m) => ({
    default: m.TrashPage as ComponentType<never>,
  })),
);
const UnmatchedPage = lazyRoute(() =>
  import("./pages/UnmatchedPage").then((m) => ({
    default: m.UnmatchedPage as ComponentType<never>,
  })),
);
const UploadPage = lazyRoute(() =>
  import("./pages/UploadPage").then((m) => ({
    default: m.UploadPage as ComponentType<never>,
  })),
);
const UnmatchedRecordPage = lazyRoute(() =>
  import("./pages/unmatched/RecordInbox").then((m) => ({
    default: m.UnmatchedRecordPage as ComponentType<never>,
  })),
);

// MANAGE (ADR-0007 §3): the promoted browser's manager surface, rendered in the
// Workbench register. Every operation is manager-gated server-side; this area is
// only an affordance — the server is the authority on every mutation. Server
// strings render as React text only (never HTML, ADR-0012 §5). The nested routes
// are disjoint manage surfaces; this index wires them together and owns the
// register.
// The left-nav, grouped into operator clusters (Library / Curation / Access).
// Grouping is visual only — a keyline between clusters — so no new domain
// strings are introduced; the labels stay the existing localized keys.
// A nav item labels itself either by a localized string key (`label`) or, for the
// powertools surfaces that have no global string key yet, a literal `text`. Its
// icon, label and one-line `lead` also make the page's heading (CORE-1125).
// `advanced` items are expert destinations the Normal view leaves out of the nav
// (CORE-1117); their routes stay registered, so a link or bookmark still works.
type NavItem = {
  to: string;
  icon: ComponentType<LucideProps>;
  lead: StringKey;
  advanced?: true;
} & ({ label: StringKey; text?: undefined } | { text: string; label?: undefined });
// Exported so the test can check the settings search's MENU_PAGES against it.
export const MANAGE_NAV_GROUPS: NavItem[][] = [
  [
    { to: "/manage/libraries", icon: LibraryBig, label: "libraries", lead: "manageLibrariesLead" },
    { to: "/manage/sources", icon: RadioTower, label: "librarySources", lead: "manageSourcesLead" },
    {
      to: "/manage/media-manager",
      icon: FolderKanban,
      label: "mediaManagerTitle",
      lead: "mediaManagerLead",
    },
    {
      to: "/manage/convert",
      icon: FileCog,
      label: "convert",
      lead: "convertLead",
      advanced: true,
    },
    {
      to: "/manage/upload",
      icon: Upload,
      label: "mediaUpload",
      lead: "mediaUploadLead",
    },
    {
      to: "/manage/rename",
      icon: PencilLine,
      label: "rename",
      lead: "renameLead",
      advanced: true,
    },
    { to: "/manage/trash", icon: Trash2, label: "navTrash", lead: "manageTrashLead" },
    {
      to: "/manage/subscriptions",
      icon: Rss,
      label: "subscriptions",
      lead: "manageSubscriptionsLead",
    },
    {
      to: "/manage/unmatched",
      icon: FileQuestion,
      label: "unmatchedHeading",
      lead: "unmatchedLead",
    },
  ],
  [
    {
      to: "/manage/collections",
      icon: FolderTree,
      label: "collections",
      lead: "manageCollectionsLead",
    },
    {
      to: "/manage/bulk",
      icon: ListTodo,
      label: "bulkOpsHeading",
      lead: "bulkOpsLead",
      advanced: true,
    },
    {
      to: "/manage/songbook",
      icon: Music,
      label: "songbookHeading",
      lead: "songbookLead",
      advanced: true,
    },
    { to: "/manage/tags", icon: Tags, label: "tagsHeading", lead: "tagsLead" },
    {
      to: "/manage/curation",
      icon: Sparkles,
      label: "curationHeading",
      lead: "curationLead",
      advanced: true,
    },
    {
      to: "/manage/entities",
      icon: Shapes,
      label: "manageEntitiesTitle",
      lead: "manageEntitiesLead",
    },
    { to: "/manage/items", icon: FilePen, label: "itemMetadataHeading", lead: "itemMetadataLead" },
    {
      to: "/manage/artwork",
      icon: ImageIcon,
      label: "artworkCandidates",
      lead: "manageArtworkLead",
    },
    {
      to: "/manage/markers",
      icon: Bookmark,
      label: "markersHeading",
      lead: "markersLead",
      advanced: true,
    },
    {
      to: "/manage/field-locks",
      icon: Lock,
      label: "fieldLocksHeading",
      lead: "fieldLocksLead",
      advanced: true,
    },
    {
      to: "/manage/navigation",
      icon: PanelsTopLeft,
      label: "navOverrideHeading",
      lead: "navOverrideLead",
      advanced: true,
    },
  ],
  [
    {
      to: "/manage/restrictions",
      icon: ShieldAlert,
      label: "navUnlockRestricted",
      lead: "restrictionsLead",
    },
    { to: "/manage/profile", icon: UserCog, label: "navSwitchProfile", lead: "profilesLead" },
  ],
];

// One admin area (CORE-2014): a task the Server console owns has its one page
// there, so Manage keeps no copy of it. Each old Manage URL lands on the
// Console page that now owns the task, so a bookmark still opens it.
export const MOVED_TO_CONSOLE = [
  { path: "operations", to: "/console/operations" },
  { path: "backups", to: "/console/backups" },
];

// The nav item of the current route: the one whose path the location is on or
// under, falling back to the area itself.
const AREA_ROUTE: NavItem = {
  to: "/manage",
  icon: LibraryBig,
  label: "manageTitle",
  lead: "manageLead",
};
const MANAGE_NAV_ROUTES = MANAGE_NAV_GROUPS.flat().map((item) => ({
  path: `${item.to}/*`,
  item,
}));

function currentRoute(pathname: string): NavItem {
  // Use the same path decoding and case matching as the rendered Routes.
  return matchRoutes(MANAGE_NAV_ROUTES, pathname)?.[0]?.route.item ?? AREA_ROUTE;
}

// The Normal nav drops Advanced items, except the page being viewed, so a deep
// link never lands on a page missing from its own nav, and drops any group left
// empty. Advanced shows every group whole.
function visibleNavGroups(
  advanced: boolean,
  current: NavItem,
  enabled: (id: string | undefined) => boolean,
): NavItem[][] {
  return MANAGE_NAV_GROUPS.map((group) =>
    group.filter(
      (item) =>
        enabled(manageWorkflow(item.to)) && (advanced || !item.advanced || current === item),
    ),
  ).filter((group) => group.length > 0);
}

const MANAGE_LOCK_COPY: AdminGateCopy = {
  title: "manageLockedTitle",
  lead: "manageLockedLead",
  submit: "manageUnlockSubmit",
};

// Some Manage pages read or change server settings, which the server allows
// only under an Admin Session (ADR-0007 §4) — a manager without one is refused
// with "admin session required". Which operations those are is the server's
// call, so this keeps no list: when a request the current page sent is refused
// that way, the Console's own unlock gate is shown over the page and the
// request waits. Unlocking sends it again, so the page loads its data, or
// finishes the action the manager asked for, in place and with whatever they
// had entered still there. Pages that never need an Admin Session are never
// gated, and each page gets its own lock so leaving one abandons its prompt.
type ManageAdminLockProps = { children: ReactNode; onUnlock: () => void };

function ManageAdminLock(props: ManageAdminLockProps) {
  const { pathname } = useLocation();
  return <PageAdminLock key={pathname} {...props} />;
}

function PageAdminLock({ children, onUnlock }: ManageAdminLockProps) {
  // null until a request is refused. A refusal that arrives while the gate
  // believes it is open (the session was ended elsewhere) changes the number,
  // which mounts the gate afresh so it reads the session again.
  const [gate, setGate] = useState<number | null>(null);
  const [unlocked, setUnlocked] = useState(false);
  const prompting = useRef(false);
  const waiting = useRef<Array<(unlocked: boolean) => void>>([]);

  const settle = useCallback((result: boolean) => {
    for (const resolve of waiting.current.splice(0)) resolve(result);
  }, []);

  // A layout effect, so the handler is in place before the page's own effects
  // send their first requests.
  useLayoutEffect(() => {
    let alive = true;
    setAdminUnlockHandler(() => {
      if (!alive) return Promise.resolve(false);
      return new Promise<boolean>((resolve) => {
        waiting.current.push(resolve);
        if (prompting.current) return;
        prompting.current = true;
        setUnlocked(false);
        setGate((current) => (current ?? 0) + 1);
      });
    });
    return () => {
      alive = false;
      setAdminUnlockHandler();
      settle(false);
    };
  }, [settle]);

  const onUnlockedChange = useCallback(
    (now: boolean) => {
      prompting.current = !now;
      setUnlocked(now);
      if (now) {
        settle(true);
        onUnlock();
      }
    },
    [onUnlock, settle],
  );

  const locked = gate !== null && !unlocked;
  return (
    <>
      {gate !== null && (
        <AdminGate key={gate} copy={MANAGE_LOCK_COPY}>
          <AdminUnlocked onChange={onUnlockedChange} />
        </AdminGate>
      )}
      {/* Kept mounted behind the prompt so nothing the manager entered is lost.
          Inert while locked, so nothing behind the prompt takes focus and a
          settings search waits to reveal its setting until the page shows. */}
      <div className={locked ? "hidden" : "contents"} inert={locked}>
        {children}
      </div>
    </>
  );
}

/** Rendered by the gate only while its Admin Session is open. */
function AdminUnlocked({ onChange }: { onChange: (unlocked: boolean) => void }) {
  useEffect(() => {
    onChange(true);
    return () => onChange(false);
  }, [onChange]);
  return null;
}

export function ManageArea() {
  const { setRegister } = useRegister();
  const { isManager, loading, needsEnroll, session, switchProfile } = useSession();
  const { key: locationKey } = useLocation();
  const t = useT();
  const [switchFailure, setSwitchFailure] = useState<{
    locationKey: string;
    profileID: string;
    reason: StringKey;
  } | null>(null);
  const [pinPrompt, setPinPrompt] = useState<{
    locationKey: string;
    profileID: string;
    targetID: string;
    reason?: StringKey;
  } | null>(null);
  useEffect(() => setRegister("manage"), [setRegister]);

  if (loading) {
    return (
      <AppShell>
        <p className="text-sm text-muted-foreground">{t("loading")}</p>
      </AppShell>
    );
  }

  if (needsEnroll || !isManager || session?.profile !== "adult") {
    return <Navigate to="/" replace />;
  }

  const { profileID } = session;
  const switchError =
    switchFailure?.locationKey === locationKey && switchFailure.profileID === profileID
      ? t(switchFailure.reason)
      : "";

  // A switch reloads the session and unmounts the workspace, even on refusal.
  // Keep only the localized failure reason, scoped to the originating visit.
  async function onSwitch(targetID: string, pin?: string) {
    setSwitchFailure(null);
    setPinPrompt(null);
    try {
      await switchProfile(targetID, pin);
    } catch (err) {
      const message = err instanceof Error ? err.message : "";
      // An entry PIN set elsewhere after the roster loaded: the refused switch has
      // reloaded the roster, so ask for the PIN instead of reporting a wrong one.
      if (message === "profile PIN required" && pin === undefined) {
        setPinPrompt({ locationKey, profileID, targetID });
        return;
      }
      // A refused PIN reopens its prompt with the reason beside the field.
      if (pin !== undefined && message === "profile PIN required") {
        setPinPrompt({ locationKey, profileID, targetID, reason: "whosWatchingPinWrong" });
        return;
      }
      if (pin !== undefined && message === "profile PIN attempts throttled") {
        setPinPrompt({ locationKey, profileID, targetID, reason: "whosWatchingPinThrottled" });
        return;
      }
      const reason =
        message === "profile PIN attempts throttled"
          ? "whosWatchingPinThrottled"
          : "couldNotSwitchProfile";
      setSwitchFailure({ locationKey, profileID, reason });
    }
  }

  const activePrompt =
    pinPrompt?.locationKey === locationKey && pinPrompt.profileID === profileID
      ? pinPrompt
      : undefined;

  return (
    <ManageWorkspace
      key={profileID}
      onSwitch={onSwitch}
      switchError={switchError}
      pinPromptTarget={activePrompt?.targetID ?? ""}
      pinPromptError={activePrompt?.reason ? t(activePrompt.reason) : ""}
    />
  );
}

function ManageWorkspace({
  onSwitch,
  switchError,
  pinPromptTarget,
  pinPromptError,
}: {
  onSwitch: (id: string, pin?: string) => Promise<void>;
  switchError: string;
  pinPromptTarget: string;
  pinPromptError: string;
}) {
  const { pathname } = useLocation();
  const { session } = useSession();
  const t = useT();
  const [advanced] = useAdvancedSettings();
  const [unlockCount, setUnlockCount] = useState(0);
  const onUnlock = useCallback(() => setUnlockCount((count) => count + 1), []);
  const {
    loading: capabilitiesLoading,
    enabled,
    visibleManagePage,
  } = useManageCapabilities(unlockCount);
  const route = currentRoute(pathname);
  const capability = manageWorkflow(route.to);
  const routeTitle = route.text ?? t(route.label);
  const routeLead =
    route.to !== "/manage/restrictions"
      ? route.lead
      : session?.revealPinSet === false
        ? "restrictionsSetupSubtitle"
        : session?.revealed
          ? "restrictionsUnlockedSubtitle"
          : route.lead;
  if (capability && capabilitiesLoading) {
    return (
      <AppShell>
        <p className="text-sm text-muted-foreground">{t("loading")}</p>
      </AppShell>
    );
  }
  if (!enabled(capability)) return <Navigate to="/manage/libraries" replace />;

  return (
    <AppShell>
      <div className="manage-area flex flex-col gap-5 md:flex-row md:gap-6">
        <SectionMenu
          label={t("manageTitle")}
          className="md:w-52 md:shrink-0"
          current={routeTitle}
          footer={<AdvancedSettingsSwitch className="manage-advanced-switch" />}
        >
          <SettingsMenuIntro area="manage" visibleManagePage={visibleManagePage} />
          <div className="manage-nav">
            {visibleNavGroups(advanced, route, enabled).map((group, i) => (
              <div key={i} className="manage-nav-group">
                {group.map((item) => (
                  // NavLink sets aria-current="page" on the active <a>; the
                  // Workbench active treatment (raised fill) keys off that attribute in manage.css — so the visual
                  // state and the assistive-tech state share one source of truth.
                  <NavLink key={item.to} to={item.to} className="manage-nav-link">
                    <item.icon className="manage-nav-icon" aria-hidden />
                    {item.text ?? t(item.label)}
                  </NavLink>
                ))}
              </div>
            ))}
          </div>
        </SectionMenu>

        <div className="min-w-0 grow">
          {/* The route's one h1 and its lead; each ManageSection card title below is an h2. */}
          <IconHeading icon={route.icon} title={routeTitle} lead={t(routeLead)} />
          <ManageAdminLock onUnlock={onUnlock}>
            <RevealSetting />
            <Suspense fallback={<p className="text-sm text-muted-foreground">{t("loading")}</p>}>
              <Routes>
                <Route index element={<Navigate to="/manage/libraries" replace />} />
                <Route
                  path="libraries"
                  element={
                    <LibrariesPage renameEnabled={!capabilitiesLoading && enabled("rename")} />
                  }
                />
                <Route
                  path="sources"
                  element={
                    <LibrariesPage
                      sourcesOnly
                      renameEnabled={!capabilitiesLoading && enabled("rename")}
                    />
                  }
                />
                <Route path="convert" element={<ConvertPage />} />
                <Route path="media-manager" element={<MediaManagerPage />} />
                <Route path="rename" element={<RenamePage />} />
                <Route path="upload" element={<UploadPage />} />
                <Route path="trash" element={<TrashPage />} />
                <Route path="subscriptions" element={<SubscriptionsPage />} />
                <Route path="collections" element={<CollectionsPage />} />
                <Route path="bulk" element={<BulkOpsPage />} />
                <Route path="songbook" element={<SongbookPage />} />
                <Route path="tags" element={<TagsPage />} />
                <Route path="curation" element={<CurationPage />} />
                <Route path="entities" element={<EntityPage />} />
                <Route path="items" element={<ItemMetadataPage />} />
                <Route path="items/:mediaID" element={<ItemMetadataPage />} />
                <Route path="artwork" element={<ArtworkPage />} />
                <Route path="markers" element={<MarkersPage />} />
                <Route path="field-locks" element={<FieldLocksPage />} />
                <Route path="navigation" element={<NavOverridePage />} />
                <Route path="unmatched" element={<UnmatchedPage />} />
                <Route path="unmatched/:recordID" element={<UnmatchedRecordPage />} />
                <Route path="restrictions" element={<RestrictionsPage />} />
                <Route
                  path="profile"
                  element={
                    <ProfilePage
                      onSwitch={onSwitch}
                      error={switchError}
                      pinPromptTarget={pinPromptTarget}
                      pinPromptError={pinPromptError}
                    />
                  }
                />
                {MOVED_TO_CONSOLE.map((route) => (
                  <Route
                    key={route.path}
                    path={route.path}
                    element={<Navigate to={route.to} replace />}
                  />
                ))}
                <Route path="*" element={<Navigate to="/manage/libraries" replace />} />
              </Routes>
            </Suspense>
          </ManageAdminLock>
        </div>
      </div>
    </AppShell>
  );
}
