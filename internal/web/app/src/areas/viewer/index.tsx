import { type MutableRefObject, Suspense, useEffect, useRef, useState } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router";
import { profilePickedThisTab } from "@/components/beamfall/profile";
import { AppShell } from "@/components/chrome/AppShell";
import { ExperienceLensProvider } from "@/components/chrome/experienceLens";
import { LaunchLensOverlay } from "@/components/chrome/LaunchLensOverlay";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { fetchSetupRequired } from "@/lib/api";
import { useT } from "@/lib/i18n";
import { useRegister } from "@/lib/register";
import { useSession } from "@/lib/session";
import { enrollReturnPath } from "../enroll/returnTo";
import { AmbientRemotePage } from "../slideshow/AmbientRemotePage";
import { SlideshowPage } from "../slideshow/SlideshowPage";
import { useScreensaver } from "../slideshow/useScreensaver";
import { HiddenUndoNotice, useEngagementEvents } from "./actions";
import { AccessEndedScreen } from "./components/AccessEndedScreen";
import { SectionSkeleton } from "./components/HydratedSection";
import { useScrollRestoration } from "./lib/useScrollRestoration";
import { LazyLivePlayerPage } from "./live/LazyLivePlayerPage";
import { BrowsePage } from "./pages/BrowsePage";
import { CastCrewPage } from "./pages/CastCrewPage";
import { CollectionListPage } from "./pages/CollectionListPage";
import { CollectionPage } from "./pages/CollectionPage";
import { EntityPage } from "./pages/EntityPage";
import { FavoritesPage } from "./pages/FavoritesPage";
import { HistoryPage } from "./pages/HistoryPage";
import { ImageViewerPage } from "./pages/ImageViewerPage";
import { LibraryBrowsePage } from "./pages/LibraryBrowsePage";
import { FeedCataloguePage, LibraryFeedsPage } from "./pages/LibraryFeedsPage";
import { LibraryPivotPage } from "./pages/LibraryPivotPages";
import { MediaDetailPage } from "./pages/MediaDetailPage";
import { MyDataPage } from "./pages/MyDataPage";
import { NotificationsPage } from "./pages/NotificationsPage";
import { PartyHostPage } from "./pages/PartyHostPage";
import { PartyStagePage } from "./pages/PartyStagePage";
import { PlaylistPage } from "./pages/PlaylistPage";
import { PlaylistsPage } from "./pages/PlaylistsPage";
import { PlayOnDisplayPage } from "./pages/PlayOnDisplayPage";
import { ProfilePickerPage } from "./pages/ProfilePickerPage";
import { ProfileSettingsPage } from "./pages/ProfileSettingsPage";
import { RemotePage } from "./pages/RemotePage";
import { SearchPage } from "./pages/SearchPage";
import { SeeAllPage } from "./pages/SeeAllPage";
import { SmartPlaylistPage } from "./pages/SmartPlaylistPage";
import { LazyPlayerPage } from "./player/LazyPlayerPage";
import { PlayerHost } from "./player/PlayerHost";
import "./player/player-deferred.css";
import { RemoteMessage, useRemoteReceiver } from "./remote/RemoteReceiver";

type SessionFailureKind = "outdated" | "offline" | "unreachable";

function browserOnline(): boolean {
  return typeof navigator === "undefined" || navigator.onLine !== false;
}

/** Which recovery a failed session read needs; exported for tests. */
export function sessionFailureKind(error: string, online: boolean): SessionFailureKind {
  if (error.startsWith("compat-")) return "outdated";
  return online ? "unreachable" : "offline";
}

const SESSION_FAILURE_COPY = {
  outdated: { title: "recoveryOutdatedTitle", lead: "recoveryOutdatedLead" },
  offline: { title: "recoveryOfflineTitle", lead: "recoveryOfflineLead" },
  unreachable: { title: "recoveryUnreachableTitle", lead: "recoveryUnreachableLead" },
} as const;

// A session read that failed for a reason other than authorization (an auth
// rejection routes to /enroll and an ended schedule to AccessEndedScreen).
// Three distinct, actionable states (CORE-0060): an out-of-date client
// reloads to fetch the current build; an offline browser waits for the
// network and retries the moment it returns; an unreachable server retries
// on a bounded backoff. Focus moves to the heading once so the state is
// announced without trapping focus.
function ViewerSessionError({
  error,
  onRetry,
  retryDelayRef,
}: {
  error: string;
  onRetry: () => Promise<void>;
  retryDelayRef: MutableRefObject<number>;
}) {
  const t = useT();
  const [online, setOnline] = useState(browserOnline);
  const kind = sessionFailureKind(error, online);
  const transient = kind === "unreachable";
  const headingRef = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    headingRef.current?.focus();
  }, []);

  useEffect(() => {
    const goOnline = () => {
      setOnline(true);
      void Promise.resolve(onRetry());
    };
    const goOffline = () => setOnline(false);
    window.addEventListener("online", goOnline);
    window.addEventListener("offline", goOffline);
    return () => {
      window.removeEventListener("online", goOnline);
      window.removeEventListener("offline", goOffline);
    };
  }, [onRetry]);

  useEffect(() => {
    if (!transient) return;
    let alive = true;
    const delayMs = retryDelayRef.current;
    const timer = window.setTimeout(() => {
      if (!alive) return;
      retryDelayRef.current = Math.min(delayMs * 2, 30000);
      void Promise.resolve(onRetry());
    }, delayMs);
    return () => {
      alive = false;
      window.clearTimeout(timer);
    };
  }, [transient, onRetry, retryDelayRef]);

  const copy = SESSION_FAILURE_COPY[kind];
  return (
    <AppShell>
      <section
        className="mx-auto flex max-w-xl flex-col items-start gap-3 py-12"
        data-session-failure={kind}
      >
        <h1 ref={headingRef} tabIndex={-1} className="m-0 text-xl font-semibold outline-none">
          {t(copy.title)}
        </h1>
        <p className="m-0 text-sm text-[var(--text-secondary)]">{t(copy.lead)}</p>
        {transient && (
          <p role="status" aria-live="polite" className="m-0 text-sm text-[var(--text-secondary)]">
            {t("reconnecting")}
          </p>
        )}
        {kind === "outdated" ? (
          <Button type="button" onClick={() => window.location.reload()}>
            {t("reloadPage")}
          </Button>
        ) : (
          <Button type="button" variant="outline" onClick={() => void onRetry()}>
            {t("tryAgain")}
          </Button>
        )}
      </section>
    </AppShell>
  );
}

// Painted while the session spine is still settling: the app chrome (which
// renders no session-scoped data while no session is bound) around the same
// inert section skeletons a Layout shows, so the first paint is the viewer's
// shape rather than a blank screen. No Viewer route mounts here, so no
// route-local request runs without a bound identity.
function ViewerSessionPending() {
  const t = useT();
  return (
    <AppShell>
      <div aria-busy="true" className="flex flex-col gap-10">
        <span className="sr-only">{t("loading")}</span>
        <SectionSkeleton hero />
        <SectionSkeleton hero={false} />
      </div>
    </AppShell>
  );
}

// The unenrolled setup probe's placeholder: deliberately no chrome (its enroll
// banner is the flash the probe avoids), but labelled busy, never blank. The
// probe itself is bounded by the JSON transport deadline and a failure
// resolves to the enroll gate.
function SetupProbePending() {
  const t = useT();
  return (
    <div aria-busy="true" className="flex min-h-screen items-center justify-center">
      <span className="sr-only">{t("loading")}</span>
      <Skeleton className="h-12 w-12 rounded-full" />
    </div>
  );
}

// VIEWER (root): the full client (ADR-0007) — Navigation Manifest + Layout
// rendering (the six Section renderers), profile picker, entity detail, See All,
// search, the Reveal contract, the My Data / Privacy panel (ADR-0036), and the
// player. Sets the Cinema Dark register at the area root and owns the viewer's
// nested routes. An unenrolled browser is routed to /enroll by App.tsx's
// session spine, so this area assumes a bound session.
export function ViewerArea() {
  const { setRegister } = useRegister();
  const { accessEnded, error, needsEnroll, profiles, refresh, session } = useSession();
  const location = useLocation();
  // When the browser is unenrolled (the 401 state), a FRESH server with setup
  // pending must reach the wizard, not the enroll gate (ADR-0007 §2). We probe
  // the unauthenticated GET /api/setup once needsEnroll flips, leaving the
  // session spine untouched. `null` = not yet known; `true`/`false` decide the
  // hand-off. A failed probe resolves to `false` (fetchSetupRequired), so a
  // normal enrolled server never gets stuck routed at /setup.
  const [setupRequired, setSetupRequired] = useState<boolean | null>(null);
  const sessionRetryDelayRef = useRef(2000);
  useScrollRestoration();

  useEffect(() => {
    if (session) sessionRetryDelayRef.current = 2000;
  }, [session]);

  useEffect(() => setRegister("viewer"), [setRegister]);

  useEffect(() => {
    if (!needsEnroll) return;
    let cancelled = false;
    void fetchSetupRequired().then((required) => {
      if (!cancelled) setSetupRequired(required);
    });
    return () => {
      cancelled = true;
    };
  }, [needsEnroll]);

  // An unenrolled browser cannot browse; decide between the first-run wizard
  // (fresh server) and the enroll gate. Wait for the probe before deciding so
  // a fresh server doesn't briefly flash the enroll form.
  // The pending probe shows a neutral placeholder, not the chrome: the chrome's
  // enroll banner is exactly the flash this wait avoids.
  if (needsEnroll) {
    if (setupRequired === null) {
      return <SetupProbePending />;
    }
    if (setupRequired) return <Navigate to="/setup" replace />;
    const next = enrollReturnPath(location.pathname, location.search);
    return <Navigate to={next ? `/enroll?next=${encodeURIComponent(next)}` : "/enroll"} replace />;
  }

  // Identity transitions clear SessionProvider before the departing-cookie
  // mutation runs. Do not keep (or remount) a Viewer route in that no-session
  // window: route-local effects would otherwise issue fresh requests against
  // the old cookie, and a generic session rejection could leave those results
  // mounted indefinitely.
  if (!session) {
    // A managed Profile outside its access schedule: the session is valid,
    // so this is not the enroll gate; the viewer may ask for more time.
    if (accessEnded) return <AccessEndedScreen onGranted={refresh} />;
    if (!error) return <ViewerSessionPending />;
    return (
      <ViewerSessionError error={error} onRetry={refresh} retryDelayRef={sessionRetryDelayRef} />
    );
  }

  // "Who's watching?" (CORE-1196): a server with more than one Profile opens on
  // the picker once per tab, then carries on to where the visitor was heading.
  // Playback links are exempt so a shared or cast-handoff watch URL still plays,
  // and so is a party stage window, which the host opens already picked.
  if (
    profiles.length > 1 &&
    location.pathname !== "/profiles" &&
    !location.pathname.startsWith("/watch/") &&
    !location.pathname.startsWith("/view/") &&
    !location.pathname.startsWith("/party/stage/") &&
    !profilePickedThisTab()
  ) {
    return <Navigate to="/profiles" state={{ from: location }} replace />;
  }

  return <ViewerRoutes key={session.profileID} profileID={session.profileID} />;
}

// The bound viewer: its routes, plus the one event subscription that keeps
// engagement-derived views current with changes made on other clients and
// carries remote commands from the Profile's other devices.
function ViewerRoutes({ profileID }: { profileID: string }) {
  const remote = useRemoteReceiver(profileID);
  useEngagementEvents(remote.onEvent, profileID);
  useScreensaver();
  // The player host sits above the routes so audio keeps playing, docked in a
  // mini player, while the listener browses (CORE-1633). Keyed like the routes:
  // a Profile switch ends playback.
  return (
    <PlayerHost key={profileID}>
      <ExperienceLensProvider>
        <Routes key={profileID}>
          <Route path="/" element={<BrowsePage />} />
          <Route path="/n/:nodeId" element={<BrowsePage />} />
          <Route path="/n/:nodeId/all" element={<LibraryBrowsePage />} />
          <Route path="/n/:nodeId/collections" element={<LibraryPivotPage pivot="collections" />} />
          <Route path="/n/:nodeId/categories" element={<LibraryPivotPage pivot="categories" />} />
          <Route path="/n/:nodeId/feeds" element={<LibraryFeedsPage />} />
          <Route path="/n/:nodeId/favorites" element={<LibraryPivotPage pivot="favorites" />} />
          <Route path="/n/:nodeId/hidden" element={<LibraryPivotPage pivot="hidden" />} />
          <Route path="/n/:nodeId/places" element={<LibraryPivotPage pivot="places" />} />
          <Route path="/n/:nodeId/feeds/:subscriptionId" element={<FeedCataloguePage />} />
          <Route path="/entity/:entityId" element={<EntityPage />} />
          <Route path="/media/*" element={<MediaDetailPage />} />
          <Route path="/credits/*" element={<CastCrewPage />} />
          <Route path="/seeall/:sourceId" element={<SeeAllPage />} />
          <Route path="/collections" element={<CollectionListPage />} />
          <Route path="/collections/:libraryId/:collectionId" element={<CollectionPage />} />
          <Route path="/search" element={<SearchPage />} />
          <Route path="/mydata" element={<MyDataPage />} />
          <Route path="/favorites" element={<FavoritesPage />} />
          <Route path="/history" element={<HistoryPage />} />
          <Route path="/playlists" element={<PlaylistsPage />} />
          <Route path="/playlists/smart/:smartId" element={<SmartPlaylistPage />} />
          <Route path="/playlists/:playlistId" element={<PlaylistPage />} />
          <Route path="/notifications" element={<NotificationsPage />} />
          <Route path="/remote" element={<RemotePage />} />
          <Route path="/play-on" element={<PlayOnDisplayPage />} />
          <Route path="/profiles" element={<ProfilePickerPage />} />
          <Route path="/settings" element={<ProfileSettingsPage />} />
          <Route path="/view/*" element={<ImageViewerPage />} />
          <Route path="/slideshow" element={<SlideshowPage />} />
          <Route path="/ambient-remote" element={<AmbientRemotePage />} />
          <Route path="/party" element={<PartyHostPage />} />
          <Route path="/party/stage/:sessionID" element={<PartyStagePage />} />
          <Route
            path="/watch/*"
            element={
              <Suspense fallback={<div className="min-h-screen bg-scrim" />}>
                <LazyPlayerPage />
              </Suspense>
            }
          />
          <Route
            path="/live/:libraryId/:sourceId"
            element={
              <Suspense fallback={<div className="min-h-screen bg-scrim" />}>
                <LazyLivePlayerPage />
              </Suspense>
            }
          />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
        <LaunchLensOverlay />
        <RemoteMessage message={remote.message} onDismiss={remote.dismissMessage} />
        <HiddenUndoNotice profileID={profileID} />
      </ExperienceLensProvider>
    </PlayerHost>
  );
}
