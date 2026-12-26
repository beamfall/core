import {
  FileCog,
  FilePen,
  FileQuestion,
  FolderKanban,
  FolderTree,
  LibraryBig,
  ListTodo,
  type LucideProps,
  Music,
  PencilLine,
  Rss,
  Tags,
  Trash2,
  Upload,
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
import {
  matchPath,
  matchRoutes,
  Navigate,
  NavLink,
  Route,
  Routes,
  useLocation,
} from "react-router";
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
import { FoldersPage } from "./pages/FoldersPage";
import { MOVED_TO_ITEM_EDITOR, MovedToItemEditor } from "./pages/item-editor/MovedToItemEditor";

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
const ItemEditorPage = lazyRoute(() =>
  import("./pages/item-editor/ItemEditorPage").then((m) => ({
    default: m.ItemEditorPage as ComponentType<never>,
  })),
);
const MediaManagerPage = lazyRoute(() =>
  import("./pages/MediaManagerPage").then((m) => ({
    default: m.MediaManagerPage as ComponentType<never>,
  })),
);
const RenamePage = lazyRoute(() =>
  import("./pages/RenamePage").then((m) => ({
    default: m.RenamePage as ComponentType<never>,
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
// The left-nav, in three headed groups (CORE-5036): Files for what is on disk,
// Organize for how the catalog is arranged, Fix for items that came in wrong.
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
export const MANAGE_NAV_GROUPS: { label: StringKey; items: NavItem[] }[] = [
  {
    label: "contentGroupFiles",
    items: [
      {
        to: "/manage/folders",
        icon: LibraryBig,
        label: "libraryFolders",
        lead: "manageLibrariesLead",
      },
      {
        to: "/manage/media-manager",
        icon: FolderKanban,
        label: "mediaManagerTitle",
        lead: "mediaManagerLead",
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
      {
        to: "/manage/trash",
        icon: Trash2,
        label: "navTrash",
        lead: "manageTrashLead",
      },
      {
        to: "/manage/subscriptions",
        icon: Rss,
        label: "subscriptions",
        lead: "manageSubscriptionsLead",
      },
    ],
  },
  {
    label: "contentGroupOrganize",
    items: [
      {
        to: "/manage/collections",
        icon: FolderTree,
        label: "collections",
        lead: "manageCollectionsLead",
      },
      {
        to: "/manage/tags",
        icon: Tags,
        label: "tagsHeading",
        lead: "tagsLead",
      },
      {
        to: "/manage/songbook",
        icon: Music,
        label: "songbookHeading",
        lead: "songbookLead",
        advanced: true,
      },
      {
        to: "/manage/bulk",
        icon: ListTodo,
        label: "bulkOpsHeading",
        lead: "bulkOpsLead",
        advanced: true,
      },
    ],
  },
  {
    label: "contentGroupFix",
    items: [
      {
        to: "/manage/unmatched",
        icon: FileQuestion,
        label: "unmatchedHeading",
        lead: "unmatchedLead",
      },
      {
        to: "/manage/items",
        icon: FilePen,
        label: "itemMetadataHeading",
        lead: "itemEditorLead",
      },
    ],
  },
];

// Pages with a route and a heading but no menu entry: nothing in the menu or
// the settings search opens them (CORE-5036).
const OFF_MENU_ROUTES: NavItem[] = [
  { to: "/manage/convert", icon: FileCog, label: "convert", lead: "convertLead" },
];

// One admin area (CORE-2014): each task has one page. An old URL of a page that
// moved lands on the page that now owns the task, so a bookmark still opens it.
// `reveal` names the control to show there, in a card that may be closed.
export const MOVED_PAGES: { path: string; to: string; reveal?: string }[] = [
  { path: "operations", to: "/console/operations" },
  { path: "backups", to: "/console/backups" },
  { path: "libraries", to: "/manage/folders" },
  { path: "sources", to: "/console/sources" },
  { path: "navigation", to: "/console/navigation" },
  { path: "restrictions", to: "/settings", reveal: "settings.restrictions.pin" },
  { path: "profile", to: "/profiles" },
];

// The nav item of the current route: the one whose path the location is on or
// under, falling back to the area itself.
const AREA_ROUTE: NavItem = {
  to: "/manage",
  icon: LibraryBig,
  label: "manageTitle",
  lead: "manageLead",
};
const MANAGE_NAV_ROUTES = [
  ...MANAGE_NAV_GROUPS.flatMap((group) => group.items),
  ...OFF_MENU_ROUTES,
].map((item) => ({ path: `${item.to}/*`, item }));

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
): typeof MANAGE_NAV_GROUPS {
  return MANAGE_NAV_GROUPS.map((group) => ({
    ...group,
    items: group.items.filter(
      (item) =>
        enabled(manageWorkflow(item.to)) && (advanced || !item.advanced || current === item),
    ),
  })).filter((group) => group.items.length > 0);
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
  // The Edit item tabs share one page, so moving between them must not start
  // it afresh and drop unsaved edits.
  const item = matchPath("/manage/items/:mediaID/*", pathname)?.pathnameBase;
  return <PageAdminLock key={item ?? pathname} {...props} />;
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
  const { isManager, loading, needsEnroll, session } = useSession();
  const t = useT();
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

  // Keyed so a Profile switch starts every page afresh.
  return <ManageWorkspace key={session.profileID} />;
}

function ManageWorkspace() {
  const { pathname } = useLocation();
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
  if (capability && capabilitiesLoading) {
    return (
      <AppShell>
        <p className="text-sm text-muted-foreground">{t("loading")}</p>
      </AppShell>
    );
  }
  if (!enabled(capability)) return <Navigate to="/manage/folders" replace />;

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
            {visibleNavGroups(advanced, route, enabled).map((group) => (
              <div key={group.label} className="manage-nav-group">
                <p className="manage-nav-group-label">{t(group.label)}</p>
                {group.items.map((item) => (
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
          <IconHeading icon={route.icon} title={routeTitle} lead={t(route.lead)} />
          <ManageAdminLock onUnlock={onUnlock}>
            <RevealSetting />
            <Suspense fallback={<p className="text-sm text-muted-foreground">{t("loading")}</p>}>
              <Routes>
                <Route index element={<Navigate to="/manage/folders" replace />} />
                <Route
                  path="folders"
                  element={
                    <FoldersPage renameEnabled={!capabilitiesLoading && enabled("rename")} />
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
                <Route path="items" element={<ItemEditorPage />} />
                <Route path="items/:mediaID/:tab?" element={<ItemEditorPage />} />
                {MOVED_TO_ITEM_EDITOR.map(({ path, tab }) => (
                  <Route key={path} path={path} element={<MovedToItemEditor tab={tab} />} />
                ))}
                <Route path="unmatched" element={<UnmatchedPage />} />
                <Route path="unmatched/:recordID" element={<UnmatchedRecordPage />} />
                {MOVED_PAGES.map(({ path, to, reveal }) => (
                  <Route
                    key={path}
                    path={path}
                    element={
                      <Navigate
                        to={to}
                        replace
                        state={reveal ? { revealSetting: reveal } : undefined}
                      />
                    }
                  />
                ))}
                <Route path="*" element={<Navigate to="/manage/folders" replace />} />
              </Routes>
            </Suspense>
          </ManageAdminLock>
        </div>
      </div>
    </AppShell>
  );
}
