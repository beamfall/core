import {
  type ReactNode,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import {
  ApiError,
  clientTimeZone,
  isAccessScheduleEnded,
  isAuthRejection,
  setAccessEndedHandler,
  setExpectedIdentity,
  setExpectedProfile,
  setIdentityEpochReset,
  setIdentityEpochSignal,
  setProfileMismatchHandler,
} from "@/lib/api";
import { takeBeamfallHostInitialMessages } from "@/lib/beamfallHost";
import {
  advanceCompatibilityEpoch,
  type CompatHandshakeResponse,
  isBlocked,
  isCompatibilityRefusal,
  performHandshake,
  rebindCompatibility,
  subscribeCompatibilityBlock,
} from "@/lib/compat";
import {
  fetchCurrentSession,
  fetchManifest,
  fetchProfiles,
  promote as promoteMutation,
  relock as relockMutation,
  renewSession,
  reveal as revealMutation,
  switchProfile as switchProfileMutation,
} from "@/lib/graphql";
import type {
  HomeMediaView,
  NavigationManifest,
  ProfileSummary,
  SessionInfo,
} from "@/lib/graphql/types";
import {
  requestManifestRefresh,
  setManifestRefresher,
  setSessionRefresher,
} from "@/lib/manifestRefresh";
import { notePhotoCullIdentity } from "@/lib/photoCullStore";

// A lapsed session renews once from the device-secret cookies before the
// browser is shown the enroll screen (CORE-1106). Any other failure, or a
// refused renewal, keeps the original error.
async function fetchSessionRenewingOnce(signal: AbortSignal): Promise<SessionInfo> {
  try {
    return await fetchCurrentSession(signal);
  } catch (err) {
    if (!isUnauthorized(err)) throw err;
    if (!(await renewSession(signal))) throw err;
    return fetchCurrentSession(signal);
  }
}

// The compatibility handshake answers a session outside its access schedule
// with the generic 401, so before a refused load sends the browser to enroll,
// the session read tells the ended schedule (a 403 with its reason) from a
// credential that is really gone (CORE-3794).
async function accessScheduleEndedProbe(signal: AbortSignal): Promise<boolean> {
  try {
    await fetchCurrentSession(signal);
    return false;
  } catch (err) {
    return isAccessScheduleEnded(err);
  }
}

function isUnauthorized(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401;
}

// The handshake is the first request a load makes, so a lapsed session cookie
// is refused there before the session read is reached. It gets the same
// one-time renewal and one retry; `renewed` tells the caller the renewal is
// spent, so the session read that follows does not renew again.
async function handshakeRenewingOnce(
  signal: AbortSignal,
): Promise<{ compatibility: CompatHandshakeResponse; renewed: boolean }> {
  try {
    return { compatibility: await performHandshake(), renewed: false };
  } catch (err) {
    if (!isUnauthorized(err)) throw err;
    if (!(await renewSession(signal))) throw err;
    return { compatibility: await performHandshake(), renewed: true };
  }
}

import { SessionContext } from "@/lib/sessionContext";
import { clearViewerCache, viewerIdentityKey } from "@/lib/viewerCache";

type BootstrapOutcome =
  | {
      kind: "ok";
      session: SessionInfo;
      manifest: PromiseSettledResult<NavigationManifest>;
      profiles: PromiseSettledResult<ProfileSummary[]>;
    }
  | {
      kind: "blocked";
      messageClass: string;
    }
  | {
      kind: "auth-rejected";
      ended: boolean;
    }
  | {
      kind: "error";
      message: string;
    };

async function fetchSessionBootstrap(signal: AbortSignal): Promise<BootstrapOutcome> {
  const current = () => !signal.aborted;
  // The reads of a new epoch name no Profile until the session is read, so a
  // reload after another tab's switch is never refused. A mutation that opens
  // the epoch (Reveal, relock, a Profile switch) runs before this and still
  // names the Profile this tab shows, so a stale tab's PIN or switch is
  // refused instead of acting on the Profile the session moved to.
  setExpectedProfile();
  setExpectedIdentity();
  let sessionRead = false;
  try {
    const { compatibility, renewed } = await handshakeRenewingOnce(signal);
    if (!current()) return { kind: "error", message: "aborted" };
    if (isBlocked()) {
      return { kind: "blocked", messageClass: compatibility.messageClass };
    }
    const readSession = renewed ? fetchCurrentSession : fetchSessionRenewingOnce;
    sessionRead = true;
    let s: SessionInfo;
    try {
      s = await readSession(signal);
    } catch (err) {
      if (!isCompatibilityRefusal(err)) throw err;
      await rebindCompatibility();
      if (!current()) return { kind: "error", message: "aborted" };
      s = await readSession(signal);
    }
    if (!current()) return { kind: "error", message: "aborted" };
    // From here on every request names this Profile, and the server refuses
    // one after another tab switched the shared session (CORE-2923).
    setExpectedProfile(s.profileID);
    setExpectedIdentity({
      profileID: s.profileID,
      revealed: s.revealed,
      deviceRole: s.deviceRole,
      profile: s.profile,
    });
    // Manifest + profiles are best-effort; a failure here is not fatal to
    // having a session unless either response says this identity is no
    // longer authorized. Hold every scoped value locally until both settle
    // so a late 401/403 cannot expose a partially refreshed identity.
    const [m, p] = await Promise.allSettled([fetchManifest(signal), fetchProfiles(signal)]);
    if (!current()) return { kind: "error", message: "aborted" };
    if (
      (m.status === "rejected" && isAuthRejection(m.reason)) ||
      (p.status === "rejected" && isAuthRejection(p.reason))
    ) {
      const ended =
        (m.status === "rejected" && isAccessScheduleEnded(m.reason)) ||
        (p.status === "rejected" && isAccessScheduleEnded(p.reason));
      setExpectedProfile();
      setExpectedIdentity();
      return { kind: "auth-rejected", ended };
    }
    return { kind: "ok", session: s, manifest: m, profiles: p };
  } catch (err) {
    if (!current()) return { kind: "error", message: "aborted" };
    if (isCompatibilityRefusal(err)) {
      const messageClass = Reflect.get(err.payload as object, "messageClass");
      return {
        kind: "error",
        message: typeof messageClass === "string" ? messageClass : "compat-client-too-old",
      };
    }
    if (isAuthRejection(err)) {
      // The session read already carries the reason; only a refused
      // handshake needs the probe.
      const ended =
        isAccessScheduleEnded(err) || (!sessionRead && (await accessScheduleEndedProbe(signal)));
      if (!current()) return { kind: "error", message: "aborted" };
      return { kind: "auth-rejected", ended };
    }
    return {
      kind: "error",
      message: err instanceof Error ? err.message : "Failed to load session",
    };
  }
}

interface PreloadedSession {
  controller: AbortController;
  outcome: Promise<BootstrapOutcome>;
  done: Promise<void>;
}

let preloadedSession: PreloadedSession | null = null;

/**
 * Starts the initial compatibility handshake + session + manifest/profiles
 * bootstrap in parallel with chunk loading, before React renders. Deduplicated
 * to a single in-flight probe and consumed once by SessionProvider on mount.
 */
export function preloadSession(): Promise<void> {
  if (preloadedSession && !preloadedSession.controller.signal.aborted) {
    return preloadedSession.done;
  }
  advanceCompatibilityEpoch();
  const controller = new AbortController();
  setIdentityEpochSignal(controller.signal);
  clearViewerCache();
  const outcome = fetchSessionBootstrap(controller.signal).catch(
    (err: unknown): BootstrapOutcome => ({
      kind: "error",
      message: err instanceof Error ? err.message : "Failed to load session",
    }),
  );
  const done = outcome.then(() => undefined);
  preloadedSession = { controller, outcome, done };
  return done;
}

/** Test-only reset for any unconsumed preloaded session bootstrap. */
export function resetSessionPreloadForTest(): void {
  preloadedSession?.controller.abort();
  preloadedSession = null;
}

// The app-wide session spine every area consumes. Bootstraps the bound
// device session, the Navigation Manifest, and the Profile picker, and owns
// the Reveal contract (ADR-0004). The browser cannot read its own Device Role
// from the cookie (HttpOnly) — it asks the server here.
//
// Device Role and Reveal state are visible STATE, never hidden modes: the
// header renders them. An unenrolled browser surfaces `needsEnroll` so the
// router can route to /enroll.

export interface SessionState {
  session: SessionInfo | null;
  manifest: NavigationManifest | null;
  profiles: ProfileSummary[];
  loading: boolean;
  needsEnroll: boolean;
  /**
   * The session is valid but its managed Profile is outside its access
   * schedule: the viewer shows the ended state, from which it may ask for
   * more time (CORE-3794).
   */
  accessEnded: boolean;
  error: string | null;
  /** Convenience: deviceRole is the manager role (store.DeviceRoleManager). */
  isManager: boolean;
  revealed: boolean;
  refresh: () => Promise<void>;
  promote: (code: string) => Promise<void>;
  reveal: (pin: string) => Promise<boolean>;
  relock: () => Promise<void>;
  /** Rebinds the session; `pin` is the target adult Profile's entry PIN. */
  switchProfile: (profileID: string, pin?: string) => Promise<void>;
  /** Re-reads the roster in place, applying any confirmed entry PIN before the read. */
  refreshProfiles: (profileIDWithSavedEntryPin?: string) => Promise<void>;
  /**
   * Re-reads currentSession in place inside the current identity epoch,
   * applying any confirmed subtitle preferences before the read.
   */
  refreshSession: (confirmed?: { profileID: string; subtitleLanguages: string[] }) => Promise<void>;
}

export function SessionProvider({ children }: { children: ReactNode }) {
  const [session, setSession] = useState<SessionInfo | null>(null);
  const sessionRef = useRef<SessionInfo | null>(null);
  sessionRef.current = session;
  const [manifest, setManifest] = useState<NavigationManifest | null>(null);
  const [profiles, setProfiles] = useState<ProfileSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [needsEnroll, setNeedsEnroll] = useState(false);
  const [accessEnded, setAccessEnded] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // One identity epoch per load(): a device-role promotion, Profile switch,
  // Reveal, relock, or manual refresh aborts the in-flight epoch's fetches and
  // clears every scoped field (session/manifest/profiles) and the in-memory
  // viewer data cache (viewerCache.ts) before issuing the next epoch's fetches.
  // This is the stale-callback guard ADR-0082 §50/§58 requires — a slow
  // session/manifest/profiles fetch issued for the *previous* epoch can never
  // overwrite the new epoch's state (its AbortSignal has already fired), and
  // no previous-epoch data is left on screen while the next epoch loads.
  const controllerRef = useRef<AbortController | null>(null);
  const refreshSeqRef = useRef(0);
  const profileRefreshSeq = useRef(0);
  const sessionRefreshSeq = useRef(0);

  const beginEpoch = useCallback(() => {
    if (preloadedSession) {
      preloadedSession.controller.abort();
      preloadedSession = null;
    }
    controllerRef.current?.abort();
    advanceCompatibilityEpoch();
    const controller = new AbortController();
    controllerRef.current = controller;
    setIdentityEpochSignal(controller.signal);
    clearViewerCache();
    setSession(null);
    setManifest(null);
    setProfiles([]);
    setNeedsEnroll(false);
    setAccessEnded(false);
    setError(null);
    setLoading(true);
    return controller.signal;
  }, []);

  const applyBootstrap = useCallback((signal: AbortSignal, outcome: BootstrapOutcome) => {
    if (signal.aborted) return;
    if (outcome.kind === "ok") {
      setSession(outcome.session);
      setNeedsEnroll(false);
      if (outcome.manifest.status === "fulfilled") setManifest(outcome.manifest.value);
      if (outcome.profiles.status === "fulfilled") setProfiles(outcome.profiles.value);
    } else if (outcome.kind === "blocked") {
      clearViewerCache();
      setSession(null);
      setManifest(null);
      setProfiles([]);
      setError(outcome.messageClass);
    } else if (outcome.kind === "auth-rejected") {
      clearViewerCache();
      setNeedsEnroll(!outcome.ended);
      setAccessEnded(outcome.ended);
      setSession(null);
      setManifest(null);
      setProfiles([]);
      setError(null);
    } else {
      setError(outcome.message);
    }
    setLoading(false);
  }, []);

  const loadEpoch = useCallback(
    async (signal: AbortSignal) => {
      const outcome = await fetchSessionBootstrap(signal);
      applyBootstrap(signal, outcome);
    },
    [applyBootstrap],
  );

  const load = useCallback(async () => loadEpoch(beginEpoch()), [beginEpoch, loadEpoch]);

  // Read by the epoch reset below, which must stay referentially stable (it is
  // registered once per mount) while still seeing the live Reveal state.
  const revealedRef = useRef(false);
  revealedRef.current = session?.revealed ?? false;
  const hasSessionRef = useRef(false);
  hasSessionRef.current = Boolean(session);

  // Photo culling flags held in memory belong to one signed-in identity. A reload that ends on
  // the same Profile and Reveal state keeps them; a new identity or an ended session drops them.
  const cullProfileID = session?.profileID;
  const cullRevealed = session?.revealed ?? false;
  const sessionEnded = !loading && (needsEnroll || accessEnded);
  useEffect(() => {
    if (cullProfileID !== undefined) {
      notePhotoCullIdentity({ profileID: cullProfileID, revealed: cullRevealed });
    } else if (sessionEnded) {
      notePhotoCullIdentity(null);
    }
  }, [cullProfileID, cullRevealed, sessionEnded]);

  useEffect(
    () =>
      subscribeCompatibilityBlock((result) => {
        controllerRef.current?.abort();
        setIdentityEpochSignal();
        setExpectedProfile();
        setExpectedIdentity();
        clearViewerCache();
        setSession(null);
        setManifest(null);
        setProfiles([]);
        setNeedsEnroll(false);
        setError(result.messageClass);
        setLoading(false);
      }),
    [],
  );

  useEffect(() => {
    takeBeamfallHostInitialMessages();
    // A Reveal-terminal response (401/403/410 on a revealed resource) is an
    // identity-epoch transition, not a player-local error: the server has
    // already ended the revealed identity, so the revealed session/manifest/
    // profiles must not stay reusable after the viewer backs out. Registering
    // here makes every such observer route through the same reset.
    //
    // Gated on a reveal actually being in force. That is both the honest
    // precondition (there is no revealed state to clear otherwise) and what
    // makes the reset self-terminating: the new epoch reads back revealed=false,
    // so a player that remounts and observes the same terminal status cannot
    // drive a reload loop.
    setIdentityEpochReset(() => {
      if (!revealedRef.current) return;
      void load();
    });
    // A request refused because another tab switched the shared session to
    // another Profile (CORE-2923): read the identity again, so this tab shows
    // the Profile the session is bound to instead of acting as the old one.
    // api.ts calls this only for the Profile this tab still shows, and the new
    // epoch's loadEpoch names none until it has read the session, so it cannot loop.
    setProfileMismatchHandler(() => {
      void load();
    });
    // A request refused because this Profile's access schedule ended while
    // the tab was open: read the identity again, which lands on the ended
    // state. api.ts calls this only for the Profile this tab still shows, and
    // the reload names none, so it cannot loop.
    setAccessEndedHandler(() => {
      void load();
    });
    const preloaded = preloadedSession;
    if (preloaded && !preloaded.controller.signal.aborted) {
      preloadedSession = null;
      controllerRef.current = preloaded.controller;
      setIdentityEpochSignal(preloaded.controller.signal);
      void preloaded.outcome.then((outcome) => {
        applyBootstrap(preloaded.controller.signal, outcome);
      });
    } else {
      void load();
    }
    return () => {
      controllerRef.current?.abort();
      clearViewerCache();
      advanceCompatibilityEpoch();
      setIdentityEpochSignal();
      setExpectedProfile();
      setExpectedIdentity();
      setIdentityEpochReset();
      setProfileMismatchHandler();
      setAccessEndedHandler();
    };
  }, [applyBootstrap, load]);

  // A manifest re-read inside the current identity epoch (see
  // lib/manifestRefresh): no scoped state is cleared, a failure keeps the
  // manifest already on screen, and a result that arrives after the epoch
  // ended, or while a load has the manifest cleared, is dropped.
  useEffect(() => {
    setManifestRefresher(() => {
      const signal = controllerRef.current?.signal;
      if (!signal || signal.aborted) return;
      // Only the latest request may apply: a slow earlier read must not
      // overwrite the manifest a later write (delete, then Undo) refreshed.
      refreshSeqRef.current += 1;
      const seq = refreshSeqRef.current;
      fetchManifest(signal).then(
        (next) => {
          if (!signal.aborted && seq === refreshSeqRef.current) {
            setManifest((current) => (hasSessionRef.current ? next : current));
          }
        },
        () => {},
      );
    });
    setSessionRefresher((origin) => {
      if (
        origin?.epoch &&
        (origin.epoch.aborted || origin.epoch !== controllerRef.current?.signal)
      ) {
        return;
      }
      if (origin?.profileID !== undefined && sessionRef.current?.profileID !== origin.profileID) {
        return;
      }
      void load();
    });
    return () => {
      setManifestRefresher();
      setSessionRefresher();
    };
  }, [load]);

  useEffect(() => {
    const focus = manifest?.layouts?.find((layout) => layout.focus)?.focus;
    if (!manifest || !focus) return;
    const zone = clientTimeZone();
    // Anchor the countdown to server time. A fast device clock must not
    // trigger repeated reads while the server still considers the mode active.
    const delay = Date.parse(focus.nextChangeAt ?? "") - Date.parse(manifest.generatedAt);
    const boundary = Date.now() + Math.max(0, delay);
    let timer: number | undefined;
    function refreshAtBoundary() {
      const remaining = boundary - Date.now();
      if (remaining <= 0) requestManifestRefresh();
      if (Number.isFinite(remaining)) {
        // Retry a missed boundary if a refresh fails while the device is offline.
        timer = window.setTimeout(refreshAtBoundary, remaining > 0 ? remaining : 30_000);
      }
    }
    function onResume() {
      if (
        document.visibilityState !== "hidden" &&
        (Date.now() >= boundary || clientTimeZone() !== zone)
      ) {
        requestManifestRefresh();
      }
    }
    refreshAtBoundary();
    document.addEventListener("visibilitychange", onResume);
    window.addEventListener("focus", onResume);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onResume);
      window.removeEventListener("focus", onResume);
    };
  }, [manifest]);

  const reveal = useCallback(
    async (pin: string) => {
      const signal = beginEpoch();
      try {
        return (await revealMutation(pin, signal)).revealed;
      } finally {
        if (!signal.aborted) await loadEpoch(signal);
      }
    },
    [beginEpoch, loadEpoch],
  );

  const promote = useCallback(
    async (code: string) => {
      const signal = beginEpoch();
      try {
        await promoteMutation(code, signal);
      } finally {
        if (!signal.aborted) await loadEpoch(signal);
      }
    },
    [beginEpoch, loadEpoch],
  );

  const relock = useCallback(async () => {
    const signal = beginEpoch();
    try {
      await relockMutation(signal);
    } finally {
      if (!signal.aborted) await loadEpoch(signal);
    }
  }, [beginEpoch, loadEpoch]);

  const switchProfile = useCallback(
    async (profileID: string, pin?: string) => {
      const signal = beginEpoch();
      try {
        await switchProfileMutation(profileID, signal, pin);
      } finally {
        if (!signal.aborted) await loadEpoch(signal);
      }
    },
    [beginEpoch, loadEpoch],
  );

  const refreshProfiles = useCallback(async (profileIDWithSavedEntryPin?: string) => {
    const signal = controllerRef.current?.signal;
    if (!signal || signal.aborted) return;
    const seq = ++profileRefreshSeq.current;
    if (profileIDWithSavedEntryPin !== undefined) {
      setProfiles((current) =>
        current.map((profile) =>
          profile.id === profileIDWithSavedEntryPin ? { ...profile, entryPinSet: true } : profile,
        ),
      );
    }
    const next = await fetchProfiles(signal);
    if (!signal.aborted && seq === profileRefreshSeq.current) setProfiles(next);
  }, []);

  const refreshSession = useCallback<SessionState["refreshSession"]>(
    async (confirmed) => {
      const signal = controllerRef.current?.signal;
      if (!signal || signal.aborted) return;
      const seq = ++sessionRefreshSeq.current;
      if (confirmed) {
        setSession((current) =>
          current?.profileID === confirmed.profileID
            ? { ...current, subtitleLanguages: confirmed.subtitleLanguages }
            : current,
        );
      }
      const next = await fetchCurrentSession(signal);
      // A load that cleared the session owns the next value; never resurrect it.
      if (signal.aborted || seq !== sessionRefreshSeq.current || !sessionRef.current) return;
      // Another tab switched Profiles meanwhile: the manifest and viewer cache
      // belong to the old Profile, so take the full identity reload instead.
      if (next.profileID !== sessionRef.current.profileID) {
        await load();
        return;
      }
      setExpectedIdentity({
        profileID: next.profileID,
        revealed: next.revealed,
        deviceRole: next.deviceRole,
        profile: next.profile,
      });
      setSession(next);
    },
    [load],
  );

  const value = useMemo<SessionState>(
    () => ({
      session,
      manifest,
      profiles,
      loading,
      needsEnroll,
      accessEnded,
      error,
      // The server's canonical value is lowercase "manager"
      // (store.DeviceRoleManager); matching "MANAGER" left the Console
      // unreachable and the MANAGER affordances hidden.
      isManager: session?.deviceRole === "manager",
      revealed: session?.revealed ?? false,
      refresh: load,
      promote,
      reveal,
      relock,
      switchProfile,
      refreshProfiles,
      refreshSession,
    }),
    [
      session,
      manifest,
      profiles,
      loading,
      needsEnroll,
      accessEnded,
      error,
      load,
      promote,
      reveal,
      relock,
      switchProfile,
      refreshProfiles,
      refreshSession,
    ],
  );

  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}

/**
 * The viewer data cache scope for the bound identity (see viewerCache.ts), or
 * null when no session is bound or no SessionProvider is mounted — callers
 * then fetch uncached, exactly as before the cache existed.
 */
export function useViewerIdentity(): string | null {
  return viewerIdentityKey(useContext(SessionContext)?.session ?? null);
}

export function useHomeMediaView(): HomeMediaView {
  const manifest = useContext(SessionContext)?.manifest;
  return manifest?.layouts?.find((layout) => layout.focus)?.focus?.mediaView ?? "all";
}

export function useSession(): SessionState {
  const ctx = useContext(SessionContext);
  if (!ctx) throw new Error("useSession must be used within <SessionProvider>");
  return ctx;
}
