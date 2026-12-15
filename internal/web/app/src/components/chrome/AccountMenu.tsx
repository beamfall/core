import {
  BookmarkPlus,
  CalendarDays,
  Cast,
  CircleHelp,
  Database,
  Heart,
  History,
  LayoutDashboard,
  ListOrdered,
  ListVideo,
  Settings,
  Users,
  Wrench,
} from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { Link, useLocation } from "react-router";
import { SignOutButton } from "@/areas/enroll";
import { ProfileAvatar } from "@/components/beamfall/profile";
import { ServerActivity } from "@/components/beamfall/ServerActivity";
import { useT } from "@/lib/i18n";
import { useLibraryRequestsStatus } from "@/lib/libraryRequests";
import { useSession } from "@/lib/session";
import { hasCalendarEnabled } from "./LibrarySidebar";

// The avatar button and its account menu (CORE-1131): the profile, My Data,
// Profile settings, the manager surfaces and Sign out, out of the header bar.
// Favorites, Playlists and History are the Profile's own lists (CORE-1635).
// A disclosure, not an ARIA menu: plain links in tab order, closed by Escape,
// an outside click or navigation.
export function AccountMenu({ showActivity = false }: { showActivity?: boolean } = {}) {
  const t = useT();
  const location = useLocation();
  const { profiles, session, isManager, manifest } = useSession();
  const requestsStatus = useLibraryRequestsStatus();
  const showCalendar = hasCalendarEnabled(manifest?.libraries);
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const signOutHintId = useId();
  const rootRef = useRef<HTMLDivElement>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);

  const currentProfile = profiles.find((p) => p.id === session?.profileID);
  const name = currentProfile?.name ?? t("profile");
  // The Profile's chosen avatar (CORE-1196), so the header shows who is watching.
  const avatarProfile = currentProfile ?? { id: "", name };
  // Same rule as the header link: an adult Profile can unlock the Console on
  // any Device Role. Manage stays a Manager-Device surface. The two are named
  // for what each one runs, so neither reads as a copy of the other (CORE-2322).
  const canOpenConsole = session?.profile === "adult";

  // Navigating away closes the menu.
  useEffect(() => {
    setOpen(false);
  }, [location.pathname]);

  useEffect(() => {
    if (!open) return;
    function onPointer(event: PointerEvent) {
      if (!rootRef.current?.contains(event.target as Node)) setOpen(false);
    }
    function onKey(event: KeyboardEvent) {
      if (event.key !== "Escape") return;
      setOpen(false);
      buttonRef.current?.focus();
    }
    document.addEventListener("pointerdown", onPointer);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onPointer);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const current = (path: string) => (location.pathname === path ? "page" : undefined);

  return (
    <div ref={rootRef} className="bf-account">
      <button
        ref={buttonRef}
        type="button"
        className="bf-avatar-button"
        aria-expanded={open}
        aria-controls={panelId}
        aria-label={t("accountMenu", { name })}
        onClick={() => setOpen((value) => !value)}
      >
        <ProfileAvatar profile={avatarProfile} size="sm" />
      </button>
      {open && (
        <div id={panelId} className="bf-account-panel">
          <div className="bf-account-head">
            <ProfileAvatar profile={avatarProfile} />
            <div className="min-w-0">
              <div className="bf-account-name">{name}</div>
              {isManager && <div className="bf-account-role">{t("managerRole")}</div>}
            </div>
          </div>
          <div>
            {profiles.length > 1 && (
              <Link to="/profiles" className="bf-account-item" aria-current={current("/profiles")}>
                <Users aria-hidden />
                {t("switchProfile")}
              </Link>
            )}
            <Link to="/mydata" className="bf-account-item" aria-current={current("/mydata")}>
              <Database aria-hidden />
              {t("myData")}
            </Link>
            <Link
              to="/collections"
              className="bf-account-item"
              aria-current={current("/collections")}
            >
              <ListVideo aria-hidden />
              {t("viewerCollectionsTitle")}
            </Link>
            <Link to="/favorites" className="bf-account-item" aria-current={current("/favorites")}>
              <Heart aria-hidden />
              {t("favoritesTitle")}
            </Link>
            <Link to="/playlists" className="bf-account-item" aria-current={current("/playlists")}>
              <ListOrdered aria-hidden />
              {t("playlistsTitle")}
            </Link>
            <Link to="/history" className="bf-account-item" aria-current={current("/history")}>
              <History aria-hidden />
              {t("historyTitle")}
            </Link>
            {showCalendar && (
              <Link to="/calendar" className="bf-account-item" aria-current={current("/calendar")}>
                <CalendarDays aria-hidden />
                {t("calendarTitle")}
              </Link>
            )}
            {requestsStatus.enabled && (
              <Link to="/requests" className="bf-account-item" aria-current={current("/requests")}>
                <BookmarkPlus aria-hidden />
                {t("requestsTitle")}
              </Link>
            )}
            <Link to="/remote" className="bf-account-item" aria-current={current("/remote")}>
              <Cast aria-hidden />
              {t("remoteTitle")}
            </Link>
            <Link to="/settings" className="bf-account-item" aria-current={current("/settings")}>
              <Settings aria-hidden />
              {t("settingsTitle")}
            </Link>
            <Link to="/about" className="bf-account-item" aria-current={current("/about")}>
              <CircleHelp aria-hidden />
              {t("helpAboutTitle")}
            </Link>
            {(canOpenConsole || isManager) && <hr className="bf-account-rule" />}
            {showActivity && isManager && <ServerActivity menuItem />}
            {canOpenConsole && (
              <Link to="/console" className="bf-account-item">
                <LayoutDashboard aria-hidden />
                {t("accountMenuConsole")}
              </Link>
            )}
            {isManager && (
              <Link to="/manage" className="bf-account-item">
                <Wrench aria-hidden />
                {t("manage")}
              </Link>
            )}
          </div>
          {session && (
            <>
              <hr className="bf-account-rule" />
              <SignOutButton
                className="bf-account-signout w-full"
                aria-describedby={signOutHintId}
              />
              {/* Signing out forgets this browser (CORE-1608): say so before
                  the click, not after. */}
              <p id={signOutHintId} className="m-0 pr-2.5 pb-1 pl-10 text-xs text-muted-foreground">
                {t("signOutHint")}
              </p>
            </>
          )}
        </div>
      )}
    </div>
  );
}
