import {
  Bell,
  ChevronDown,
  LayoutDashboard,
  LibraryBig,
  type LucideProps,
  Menu,
  MonitorPlay,
} from "lucide-react";
import {
  type ComponentType,
  type CSSProperties,
  createContext,
  type ReactNode,
  useContext,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { Link, useLocation } from "react-router";
import { ServerActivity } from "@/components/beamfall/ServerActivity";
import { Dialog as DialogPrimitive } from "@/components/ui/astryx-primitives";
import { Badge } from "@/components/ui/badge";
import { ActionTooltip } from "@/components/ui/tooltip";
import { getBeamfallHost, isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { useHeadingDocumentTitle } from "@/lib/documentTitle";
import { fetchPluginSurfaces, isPluginSurfaceAllowedForHost } from "@/lib/graphql/pluginSurfaces";
import type { PluginSurfaceDescriptor } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { findNodeBySlug } from "@/lib/nodePath";
import { useRegister } from "@/lib/register";
import { formatServerBuild, useServerBuild } from "@/lib/serverBuild";
import { useServerConnectionState } from "@/lib/serverConnection";
import { useSession } from "@/lib/session";
import type { StringKey } from "@/strings";
import { AccountMenu } from "./AccountMenu";
import { LibrarySidebar, type SidebarGroup, sidebarGroupId } from "./LibrarySidebar";
import { PhoneTabBar } from "./PhoneTabBar";
import { usePosterSizeRoot } from "./posterSize";
import { SidebarResizer } from "./SidebarResizer";
import { MAIN_CONTENT_ID, SkipLink } from "./SkipLink";
import { useSidebarPrefs } from "./sidebarPrefs";
import { readSidebarWidth, writeSidebarWidth } from "./sidebarWidth";
import { NOTIFICATION_BADGE_LIMIT, useUnreadNotifications } from "./unreadNotifications";
import "./chrome.css";

const PHONE_QUERY = "(max-width: 760px)";
const SIDEBAR_PREF = "beamfall.sidebarCollapsed";

// The desktop collapse choice is a per-browser convenience: storage may be
// unavailable (private window), so every access falls back silently.
function readCollapsedPref(): boolean {
  try {
    const stored = window.localStorage.getItem(SIDEBAR_PREF);
    if (stored != null) return stored === "1";
  } catch {
    // fall through to the width default
  }
  return (
    typeof window.matchMedia === "function" && window.matchMedia("(max-width: 1100px)").matches
  );
}

function writeCollapsedPref(collapsed: boolean) {
  try {
    window.localStorage.setItem(SIDEBAR_PREF, collapsed ? "1" : "0");
  } catch {
    // a convenience only
  }
}

function usePhoneLayout(): boolean {
  const [phone, setPhone] = useState(
    () => typeof window.matchMedia === "function" && window.matchMedia(PHONE_QUERY).matches,
  );
  useEffect(() => {
    if (typeof window.matchMedia !== "function") return;
    const query = window.matchMedia(PHONE_QUERY);
    const onChange = () => setPhone(query.matches);
    query.addEventListener("change", onChange);
    return () => query.removeEventListener("change", onChange);
  }, []);
  return phone;
}

function ServerBuildLabel({ hidden }: { hidden: boolean }) {
  const build = useServerBuild();
  const t = useT();
  const locale = useDisplayLocale();
  if (hidden || !build) return null;
  const { label, details } = formatServerBuild(build, locale, t);
  return (
    <span className="bf-build-label" role="note" aria-label={details} title={details}>
      <span aria-hidden="true">{label}</span>
    </span>
  );
}

// The three Core Web UI areas the header switches between (CORE-0058; the
// design contract's top bar, console-information-architecture.md §2).
export type ShellArea = "viewer" | "manage" | "console";

const AREA_ROUTES: {
  area: ShellArea;
  to: string;
  label: StringKey;
  icon: ComponentType<LucideProps>;
}[] = [
  { area: "viewer", to: "/", label: "areaViewer", icon: MonitorPlay },
  { area: "manage", to: "/manage", label: "manageTitle", icon: LibraryBig },
  { area: "console", to: "/console", label: "consoleHeading", icon: LayoutDashboard },
];

/** The area a route belongs to: Manage and Console own their prefixes, the Viewer the rest. */
export function areaOf(pathname: string): ShellArea {
  const path = pathname.toLowerCase();
  if (path === "/manage" || path.startsWith("/manage/")) return "manage";
  if (path === "/console" || path.startsWith("/console/")) return "console";
  return "viewer";
}

// Desktop shows the areas as one row of links beside the brand. A phone folds
// them behind one button that names the current area: Escape closes it and
// hands focus back to that button, a press outside or choosing an area closes
// it, and it is open for one route only. The current area's link carries
// aria-current, so the active state is announced as well as drawn.
function AreaSwitch({ areas, phone }: { areas: ShellArea[]; phone: boolean }) {
  const t = useT();
  const { pathname } = useLocation();
  const listId = useId();
  const navRef = useRef<HTMLElement>(null);
  const toggleRef = useRef<HTMLButtonElement>(null);
  const [openAt, setOpenAt] = useState<string | null>(null);
  const open = phone && openAt === pathname;
  const current = areaOf(pathname);
  const routes = AREA_ROUTES.filter((route) => areas.includes(route.area));
  const currentRoute = routes.find((route) => route.area === current) ?? routes[0];

  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape") return;
      setOpenAt(null);
      toggleRef.current?.focus();
    };
    const onPointerDown = (event: PointerEvent) => {
      if (!navRef.current?.contains(event.target as Node)) setOpenAt(null);
    };
    document.addEventListener("keydown", onKeyDown);
    document.addEventListener("pointerdown", onPointerDown);
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.removeEventListener("pointerdown", onPointerDown);
    };
  }, [open]);

  return (
    <nav
      ref={navRef}
      aria-label={t("areaSwitchLabel")}
      className="bf-area-switch"
      data-open={open || undefined}
    >
      {phone && (
        <button
          ref={toggleRef}
          type="button"
          className="bf-area-toggle"
          aria-expanded={open}
          aria-controls={listId}
          onClick={() => setOpenAt(open ? null : pathname)}
        >
          <currentRoute.icon aria-hidden className="size-[18px] flex-none" />
          <span className="bf-area-toggle-label">{t(currentRoute.label)}</span>
          <ChevronDown aria-hidden className="bf-area-chevron" />
        </button>
      )}
      {/* Choosing the current area does not change the route when already at
          its root, so any link press closes the list here. */}
      <ul
        id={listId}
        className="bf-area-list"
        hidden={phone && !open}
        onClick={(event) => {
          if ((event.target as Element).closest("a")) setOpenAt(null);
        }}
      >
        {routes.map((route) => (
          <li key={route.area}>
            <Link
              to={route.to}
              className="bf-area-link"
              aria-current={route.area === current ? "true" : undefined}
            >
              {phone && <route.icon aria-hidden className="size-[18px] flex-none" />}
              {t(route.label)}
            </Link>
          </li>
        ))}
      </ul>
    </nav>
  );
}

// When an area layout route (such as ViewerShellLayout) already provides <AppShell>,
// inner pages pass straight through so chrome never duplicates or remounts on
// navigation while standalone page unit tests still render <AppShell> directly.
export const ShellProvidedContext = createContext(false);

// The shared app chrome (ADR-0007): a register-aware header + content slot in
// the Cinema Dark / Workbench design language. Device Role and Reveal state are
// visible chips, never a hidden mode. Areas render their content inside
// <AppShell>; the header reads the session spine, so it is identical wiring
// across Viewer/Manage/Console.
export function AppShell({
  children,
  actions,
}: {
  children: ReactNode;
  /** Optional area-specific header actions, rendered before the icons (the Viewer search). */
  actions?: ReactNode;
}) {
  const shellProvided = useContext(ShellProvidedContext);
  if (shellProvided) {
    return <>{children}</>;
  }
  return <AppShellFrame actions={actions}>{children}</AppShellFrame>;
}

function AppShellFrame({ children, actions }: { children: ReactNode; actions?: ReactNode }) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const location = useLocation();
  const { register } = useRegister();
  const { session, manifest, isManager, revealed, needsEnroll } = useSession();
  const connectionState = useServerConnectionState();
  const [workflowSurfaces, setWorkflowSurfaces] = useState<PluginSurfaceDescriptor[]>([]);
  // Cached across remounts: every route mounts its own AppShell, and the bell
  // must not refetch the inbox on each navigation.
  const unreadNotifications = useUnreadNotifications(
    register === "viewer" && session && !needsEnroll
      ? `${session.profileID}:${session.revealed ? "revealed" : "locked"}`
      : null,
  );
  const beamfallHost = getBeamfallHost();
  const appStoreHost = isBeamfallAppStoreHost();
  // The poster size roams with the Profile in the Viewer (CORE-2914).
  usePosterSizeRoot(register === "viewer" && session && !needsEnroll ? session.profileID : null);
  const sidebarId = useId();
  const phone = usePhoneLayout();
  const [collapsed, setCollapsed] = useState(readCollapsedPref);
  const [drawerOpen, setDrawerOpen] = useState(false);
  // The group a phone tab opened the drawer at (CORE-2827), and the control
  // that opened it, which gets focus back when it closes.
  const [drawerGroup, setDrawerGroup] = useState<SidebarGroup | null>(null);
  const drawerOpenerRef = useRef<HTMLElement | null>(null);
  // The expanded desktop width the person dragged to (CORE-2734).
  const [sidebarWidth, setSidebarWidth] = useState(readSidebarWidth);
  const [resizing, setResizing] = useState(false);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  const hasSidebar = register === "viewer" && !!manifest && manifest.navigation.length > 0;
  useEffect(() => {
    if (!hasSidebar || !session || needsEnroll) {
      setWorkflowSurfaces([]);
      return;
    }
    let alive = true;
    void fetchPluginSurfaces("workflow", displayLocale)
      .then((list) => {
        if (!alive) return;
        setWorkflowSurfaces(list.filter((s) => isPluginSurfaceAllowedForHost(s, appStoreHost)));
      })
      .catch(() => {
        if (alive) setWorkflowSurfaces([]);
      });
    return () => {
      alive = false;
    };
  }, [hasSidebar, session?.profileID, needsEnroll, displayLocale, appStoreHost]);
  // The Profile's own pin and order choice over the server navigation (CORE-2435).
  const [sidebarPrefs, saveSidebarPrefs, sidebarPrefsReady] = useSidebarPrefs(
    hasSidebar && session && !needsEnroll ? session.profileID : null,
  );
  const sidebarEditable = hasSidebar && !!session && !needsEnroll;
  // Phone width trades the sidebar for a drawer and a bottom tab bar (CORE-2827).
  const tabBar = phone && hasSidebar;
  // The Console is reached by an Admin Session, which the server grants to the
  // adult owner Profile whatever the Device Role (auth.BeginAdminSession). The
  // Profile kind is the eligibility the client can see, so the link follows it
  // and an owner on a viewer-role Device still gets a way in.
  const canOpenConsole = session?.profile === "adult";
  // Manage follows the area's own entry rule (ManageArea): an enrolled
  // Manager browser on the adult Profile. The switch shows once there is
  // somewhere other than the Viewer to go.
  const areas: ShellArea[] = ["viewer"];
  if (isManager && session?.profile === "adult" && !needsEnroll) areas.push("manage");
  if (canOpenConsole) areas.push("console");
  // The tab names the page the shell is showing (CORE-2322).
  useHeadingDocumentTitle(MAIN_CONTENT_ID, t("brand"), !revealed);

  // The phone drawer is a modal dialog: the dialog primitive moves focus in,
  // traps it, closes on Escape or a press outside, and hands focus back to the
  // menu button. It also closes on navigation and when the layout grows past
  // phone width.
  useEffect(() => {
    setDrawerOpen(false);
  }, [location.pathname]);
  useEffect(() => {
    if (!phone) setDrawerOpen(false);
  }, [phone]);
  useEffect(() => {
    if (!drawerOpen) setDrawerGroup(null);
  }, [drawerOpen]);
  function openDrawerAt(group: SidebarGroup, opener: HTMLButtonElement) {
    drawerOpenerRef.current = opener;
    setDrawerGroup(group);
    setDrawerOpen(true);
  }
  // A tab opens the drawer with focus on its group's first entry, or on the
  // group's own control (More, Edit) when every entry is unpinned.
  function drawerInitialFocus(): HTMLElement | true {
    if (!drawerGroup) return true;
    const group = document.getElementById(sidebarGroupId(sidebarId, drawerGroup));
    return (
      group?.querySelector<HTMLElement>("ul a") ??
      group?.querySelector<HTMLElement>("a, button") ??
      true
    );
  }
  function toggleSidebar() {
    if (phone) {
      drawerOpenerRef.current = menuButtonRef.current;
      setDrawerGroup(null);
      setDrawerOpen((open) => !open);
      return;
    }
    setCollapsed((was) => {
      writeCollapsedPref(!was);
      return !was;
    });
  }

  // The active nav tab: a manifest node whose route matches the current path.
  // Home ("/") is the aggregate first layout node; "/n/:id" binds the named one.
  const homeNodeId = (manifest?.navigation || []).find((n) => n.view === "layout")?.id ?? "";
  const activeNodeId = (() => {
    const match = location.pathname.match(/^\/n\/([^/]+)/);
    if (match) {
      const segment = decodeURIComponent(match[1]);
      return findNodeBySlug(manifest?.navigation || [], segment)?.id ?? segment;
    }
    return location.pathname === "/" ? homeNodeId : "";
  })();

  const unreadLabel =
    unreadNotifications >= NOTIFICATION_BADGE_LIMIT
      ? `${NOTIFICATION_BADGE_LIMIT}+`
      : unreadNotifications;

  if (beamfallHost) {
    return (
      <ShellProvidedContext.Provider value={true}>
        <SkipLink />
        <main id={MAIN_CONTENT_ID} tabIndex={-1} className="bf-main px-4 py-6">
          {children}
        </main>
      </ShellProvidedContext.Provider>
    );
  }

  return (
    <ShellProvidedContext.Provider value={true}>
      <div className={"bf-shell min-h-screen text-foreground" + (tabBar ? " has-tabbar" : "")}>
        <SkipLink />
        <header className={"bf-header" + (revealed ? " is-revealed" : "")}>
          {hasSidebar && (
            <ActionTooltip label={t("navLabel")} side="bottom">
              <button
                ref={menuButtonRef}
                type="button"
                className="bf-icon-button bf-menu-button"
                aria-label={t("navLabel")}
                aria-haspopup={phone ? "dialog" : undefined}
                aria-controls={!phone || drawerOpen ? sidebarId : undefined}
                aria-expanded={phone ? drawerOpen : !collapsed}
                onClick={toggleSidebar}
              >
                <Menu aria-hidden className="size-5" />
              </button>
            </ActionTooltip>
          )}
          <Link to="/" className="bf-brand" aria-label={t("brand")}>
            <span aria-hidden className="bf-mark" />
            <span aria-hidden className="bf-wordmark" />
          </Link>
          <ServerBuildLabel hidden={phone} />
          {areas.length > 1 && <AreaSwitch areas={areas} phone={phone} />}

          <div className="bf-actions">
            {actions}
            {revealed && (
              <Badge variant="outline" className="bf-chip-revealed">
                {t("revealed")}
              </Badge>
            )}
            {!phone && isManager && <ServerActivity />}
            {register === "viewer" && session && !needsEnroll && (
              <ActionTooltip label={t("notifications")} side="bottom">
                <Link
                  to="/notifications"
                  className={
                    "bf-icon-button" + (location.pathname === "/notifications" ? " is-active" : "")
                  }
                  aria-label={t("notificationsUnreadAria", { count: unreadLabel })}
                >
                  <Bell aria-hidden className="size-[18px]" />
                  {unreadNotifications > 0 && (
                    <span className="bf-notification-count" aria-hidden>
                      {unreadLabel}
                    </span>
                  )}
                </Link>
              </ActionTooltip>
            )}
            {session && <AccountMenu showActivity={phone} />}
          </div>
        </header>

        <div className={"bf-body" + (resizing ? " is-resizing" : "")}>
          {hasSidebar &&
            manifest &&
            (phone ? (
              <DialogPrimitive.Root open={drawerOpen} onOpenChange={setDrawerOpen}>
                <DialogPrimitive.Portal>
                  <DialogPrimitive.Backdrop className="bf-sidebar-scrim" />
                  <DialogPrimitive.Popup
                    aria-label={t("navLabel")}
                    initialFocus={drawerInitialFocus}
                    finalFocus={drawerOpenerRef}
                    render={
                      <LibrarySidebar
                        id={sidebarId}
                        navigation={manifest.navigation}
                        libraries={manifest.libraries}
                        activeNodeId={activeNodeId}
                        collapsed={false}
                        drawer
                        onNavigate={() => setDrawerOpen(false)}
                        prefs={sidebarPrefs}
                        prefsReady={sidebarPrefsReady}
                        onSavePrefs={sidebarEditable ? saveSidebarPrefs : undefined}
                        showPersonal={sidebarEditable}
                        pathname={location.pathname}
                        workflowSurfaces={workflowSurfaces}
                      />
                    }
                  />
                </DialogPrimitive.Portal>
              </DialogPrimitive.Root>
            ) : (
              <LibrarySidebar
                id={sidebarId}
                navigation={manifest.navigation}
                libraries={manifest.libraries}
                activeNodeId={activeNodeId}
                collapsed={collapsed}
                drawer={false}
                onNavigate={() => setDrawerOpen(false)}
                prefs={sidebarPrefs}
                prefsReady={sidebarPrefsReady}
                onSavePrefs={sidebarEditable ? saveSidebarPrefs : undefined}
                showPersonal={sidebarEditable}
                pathname={location.pathname}
                workflowSurfaces={workflowSurfaces}
                style={{ "--bf-sidebar-width": `${sidebarWidth}px` } as CSSProperties}
              />
            ))}
          {hasSidebar && manifest && !phone && !collapsed && (
            <SidebarResizer
              sidebarId={sidebarId}
              width={sidebarWidth}
              onChange={setSidebarWidth}
              onCommit={writeSidebarWidth}
              onResizingChange={setResizing}
            />
          )}
          <div className="bf-content">
            {needsEnroll ? (
              <div role="status" className="bf-banner">
                {t("enrollLead")}
              </div>
            ) : (
              connectionState === "reconnecting" && (
                <div role="status" aria-live="polite" className="bf-banner">
                  {t("reconnecting")}
                </div>
              )
            )}

            <main id={MAIN_CONTENT_ID} tabIndex={-1} className="bf-main px-4 py-6">
              {children}
            </main>
          </div>
        </div>
        {tabBar && (
          <PhoneTabBar
            pathname={location.pathname}
            onHome={homeNodeId !== "" && activeNodeId === homeNodeId}
            sidebarId={sidebarId}
            drawerGroup={drawerOpen ? drawerGroup : null}
            showPersonal={sidebarEditable}
            onOpenGroup={openDrawerAt}
          />
        )}
      </div>
    </ShellProvidedContext.Provider>
  );
}
