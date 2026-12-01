import { type MutableRefObject, Suspense, useCallback, useEffect, useRef, useState } from "react";
import { Navigate, Route, Routes, useLocation } from "react-router";
import { profilePickedThisTab } from "@/components/beamfall/profile";
import { ErrorState } from "@/components/beamfall/workbench";
import { AppShell } from "@/components/chrome/AppShell";
import { ExperienceLensProvider } from "@/components/chrome/experienceLens";
import { LaunchLensOverlay } from "@/components/chrome/LaunchLensOverlay";
import { Skeleton } from "@/components/ui/skeleton";
import { fetchSetupRequired } from "@/lib/api";
import { useT } from "@/lib/i18n";
import { useRegister } from "@/lib/register";
import { useSession } from "@/lib/session";
import { enrollReturnPath } from "../enroll/returnTo";
import { SlideshowPage } from "../slideshow/SlideshowPage";
import { useScreensaver } from "../slideshow/useScreensaver";
import { HiddenUndoNotice, useEngagementEvents } from "./actions";
import { AccessEndedScreen } from "./components/AccessEndedScreen";
import { SectionSkeleton } from "./components/HydratedSection";
import { useScrollRestoration } from "./lib/useScrollRestoration";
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
import type { StringKey } from "@/strings";
import { RemoteMessage, useRemoteReceiver } from "./remote/RemoteReceiver";

// The session spine has to settle within this bound; past it the viewer sees
// an actionable "taking too long" state instead of an indefinite skeleton.
export const SESSION_PENDING_TIMEOUT_MS = 20000;
// The unauthenticated setup probe (enroll vs. first-run wizard) is one small
// read; past this bound it is aborted and the viewer is offered a retry.
export const SETUP_PROBE_TIMEOUT_MS = 10000;
// Sentinel `error` for a session that never settled (not a server message).
const SESSION_TIMED_OUT = "viewer-session-timed-out";

// Each failure family converges on its own message and recovery action: a
// stale client reloads, an incompatible server retries without auto-retrying,
// a timeout retries on request, and a transient failure also retries itself
// with backoff. Auth loss never lands here: it routes to /enroll.
function sessionErrorView(error: string): {
  message: StringKey;
  retry: "auto" | "manual" | "reload";
} {
  if (error === "compat-client-too-old")
    return { message: "viewerClientOutdated", retry: "reload" };
  if (error.startsWith("compat-")) return { message: "viewerServerIncompatible", retry: "manual" };
  if (error === SESSION_TIMED_OUT) return { message: "viewerSessionTimedOut", retry: "manual" };
  return { message: "couldNotReachServer", retry: "auto" };
}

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
  const { message, retry } = sessionErrorView(error);
  const transient = retry === "auto";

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

  return (
    <AppShell>
      <div className="mx-auto max-w-xl space-y-3 py-12">
        <ErrorState
          key={message}
          message={message}
          onRetry={retry === "reload" ? undefined : () => void onRetry()}
          focusOnMount
        />
        {transient && (
          <p role="status" aria-live="polite" className="text-sm text-[var(--text-secondary)]">
            {t("reconnecting")}
          </p>
        )}
      </div>
    </AppShell>
  );
}

// The unauthenticated setup probe's wait: a neutral, announced placeholder
// rather than the chrome, whose enroll banner is the flash this wait avoids.
function SetupProbePending() {
  const t = useT();
  return (
    <div aria-busy="true" className="flex min-h-screen items-center justify-center">
      <span className="sr-only">{t("loading")}</span>
      <Skeleton className="h-12 w-12 rounded-full" />
    </div>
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
  const [setupRequired, setSetupRequired] = useState<boolean | "timeout" | null>(null);
  const [probeAttempt, setProbeAttempt] = useState(0);
  const sessionRetryDelayRef = useRef(2000);
  // A session read that never settles escalates to an actionable state after
  // SESSION_PENDING_TIMEOUT_MS; each manual retry restarts the bound.
  const [pendingTimedOut, setPendingTimedOut] = useState(false);
  const [pendingAttempt, setPendingAttempt] = useState(0);
  const sessionPending = !needsEnroll && !session && !accessEnded && !error;
  useScrollRestoration();

  useEffect(() => {
    if (session) sessionRetryDelayRef.current = 2000;
  }, [session]);

  useEffect(() => setRegister("viewer"), [setRegister]);

  useEffect(() => {
    setPendingTimedOut(false);
    if (!sessionPending) return;
    const timer = window.setTimeout(() => setPendingTimedOut(true), SESSION_PENDING_TIMEOUT_MS);
    return () => window.clearTimeout(timer);
  }, [sessionPending, pendingAttempt]);

  const retryPendingSession = useCallback(async () => {
    setPendingAttempt((n) => n + 1);
    await refresh();
  }, [refresh]);

  useEffect(() => {
    if (!needsEnroll) return;
    // The probe is aborted on unmount, on an identity change, and when it
    // outlives SETUP_PROBE_TIMEOUT_MS; only a live probe may decide the hand-off.
    const controller = new AbortController();
    setSetupRequired(null);
    const timer = window.setTimeout(() => {
      controller.abort();
      setSetupRequired("timeout");
    }, SETUP_PROBE_TIMEOUT_MS);
    void fetchSetupRequired(controller.signal).then((required) => {
      if (controller.signal.aborted) return;
      window.clearTimeout(timer);
      setSetupRequired(required);
    });
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [needsEnroll, probeAttempt]);

  // An unenrolled browser cannot browse; decide between the first-run wizard
  // (fresh server) and the enroll gate. Wait for the probe before deciding so
  // a fresh server doesn't briefly flash the enroll form.
  // The pending probe shows a neutral placeholder, not the chrome: the chrome's
  // enroll banner is exactly the flash this wait avoids.
  if (needsEnroll) {
    if (setupRequired === null) {
      return <SetupProbePending />;
    }
    if (setupRequired === "timeout") {
      return (
        <div className="flex min-h-screen items-center justify-center px-4">
          <div className="w-full max-w-md">
            <ErrorState
              message="viewerSetupProbeTimedOut"
              onRetry={() => setProbeAttempt((n) => n + 1)}
              focusOnMount
            />
          </div>
        </div>
      );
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
    if (!error && !pendingTimedOut) return <ViewerSessionPending />;
    if (!error) {
      return (
        <ViewerSessionError
          error={SESSION_TIMED_OUT}
          onRetry={retryPendingSession}
          retryDelayRef={sessionRetryDelayRef}
        />
      );
    }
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
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
        <LaunchLensOverlay />
        <RemoteMessage message={remote.message} onDismiss={remote.dismissMessage} />
        <HiddenUndoNotice profileID={profileID} />
      </ExperienceLensProvider>
    </PlayerHost>
  );
}
