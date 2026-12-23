import { useEffect, useLayoutEffect, useSyncExternalStore } from "react";
import { getIdentityEpochSignal } from "@/lib/api";
import { fetchClientPrefs, setClientPref } from "@/lib/graphql/viewer";

// How large posters draw across the viewer (CORE-2468, CORE-2893), like Plex's
// grid size control. One choice for the whole app. The browser keeps the value
// it draws: localStorage when the browser allows it, and an in-memory value for
// the rest of the session when it does not, the same as the Library display
// mode. The chosen size lands on the root element as `data-poster-size`, and
// chrome.css turns it into every surface's size, scaled separately for phones.
//
// The choice also roams with the signed-in Profile (CORE-2914): a pick is saved
// to the Profile's client preferences, and a Profile's saved size becomes the
// browser's value once its preferences load. A Profile with no saved size keeps
// the browser's value, and nothing is saved to a Profile until a pick is made
// under it.
//
// Each kind of screen keeps its own size (CORE-5010), so Small on a phone leaves
// the desktop alone. A screen without one uses the earlier single value.
export const POSTER_SIZES = ["small", "medium", "large"] as const;
export type PosterSize = (typeof POSTER_SIZES)[number];
/** Large is the size the grids had before the control existed. */
export const DEFAULT_POSTER_SIZE: PosterSize = "large";
export const POSTER_SIZE_KEY = "beamfall.posterSize";
/** The per-Profile client preference that carries the choice between browsers. */
export const POSTER_SIZE_PREF_KEY = "web.poster-size";

export const SCREEN_KINDS = ["phone", "tablet", "desktop"] as const;
export type ScreenKind = (typeof SCREEN_KINDS)[number];
// Where chrome.css switches to the phone sizes, and where AppShell folds the sidebar.
const PHONE_QUERY = "(max-width: 760px)";
const TABLET_QUERY = "(max-width: 1100px)";

/** This browser's key for one screen's size. */
export const posterSizeKey = (screen: ScreenKind) => `${POSTER_SIZE_KEY}.${screen}`;
/** The Profile's client preference for one screen's size. */
export const posterSizePrefKey = (screen: ScreenKind) => `${POSTER_SIZE_PREF_KEY}.${screen}`;

function screenQueries(): MediaQueryList[] {
  if (typeof globalThis.matchMedia !== "function") return [];
  return [PHONE_QUERY, TABLET_QUERY].map((query) => globalThis.matchMedia(query));
}

/** The kind of screen this window is drawing for, by its width. */
export function currentScreenKind(): ScreenKind {
  const [phone, tablet] = screenQueries();
  if (phone?.matches) return "phone";
  return tablet?.matches ? "tablet" : "desktop";
}

// The image `sizes` hint for a card at each size. Small cards stay under 160px,
// so a 2x screen fetches the w320 derivative instead of w640.
const CARD_IMAGE_SIZES: Record<PosterSize, string> = {
  small: "160px",
  medium: "300px",
  large: "300px",
};

const listeners = new Set<() => void>();
// Set only when storage refused a write, so the control still works this session.
let sessionValues: Partial<Record<ScreenKind, PosterSize>> = {};

function parsePosterSize(raw: string | null | undefined): PosterSize | undefined {
  return POSTER_SIZES.find((size) => size === raw);
}

export function readPosterSize(screen: ScreenKind = currentScreenKind()): PosterSize {
  const sessionValue = sessionValues[screen];
  if (sessionValue !== undefined) return sessionValue;
  try {
    const storage = globalThis.localStorage;
    return (
      parsePosterSize(storage?.getItem(posterSizeKey(screen))) ??
      parsePosterSize(storage?.getItem(POSTER_SIZE_KEY)) ??
      DEFAULT_POSTER_SIZE
    );
  } catch {
    return DEFAULT_POSTER_SIZE;
  }
}

function emit() {
  for (const listener of listeners) listener();
}

function onStorage(event: StorageEvent) {
  // A cleared store or the earlier single value reaches every screen.
  const changed =
    event.key === null || event.key === POSTER_SIZE_KEY
      ? SCREEN_KINDS
      : SCREEN_KINDS.filter((screen) => event.key === posterSizeKey(screen));
  if (changed.length === 0) return;
  // Another tab's change is newer than a read still in flight here, even one
  // that ends on the value the read began with.
  if (sync?.state === "loading") for (const screen of changed) sync.picked.add(screen);
  emit();
}

// The queries being listened to while anything is subscribed, so a window that
// crosses a screen width draws that screen's size at once.
let watchedQueries: MediaQueryList[] = [];

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  if (listeners.size === 1) {
    globalThis.addEventListener?.("storage", onStorage);
    watchedQueries = screenQueries();
    for (const query of watchedQueries) query.addEventListener?.("change", emit);
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size > 0) return;
    globalThis.removeEventListener?.("storage", onStorage);
    for (const query of watchedQueries) query.removeEventListener?.("change", emit);
    watchedQueries = [];
  };
}

/** Make `size` this browser's value for `screen`, without saving it to the Profile. */
function setBrowserPosterSize(size: PosterSize, screen: ScreenKind) {
  try {
    globalThis.localStorage.setItem(posterSizeKey(screen), size);
    delete sessionValues[screen];
  } catch {
    sessionValues[screen] = size;
  }
  emit();
}

// The signed-in Profile the choice syncs with, held outside React so it
// survives AppShell remounts (every route mounts its own shell) and a visit
// to the Console. It belongs to one identity epoch: a new session, Profile
// switch, reveal or relock reads the Profile again.
interface ProfileSync {
  profileID: string;
  epoch: AbortSignal | undefined;
  state: "loading" | "loaded" | "failed";
  // A Viewer shell for this Profile is mounted: only then does a pick save.
  active: boolean;
  // The screens picked for since this Profile's read began, here or in another tab.
  picked: Set<ScreenKind>;
  // Saves run one after another, in pick order, so the Profile ends on the
  // last pick.
  writes: Promise<unknown>;
}

let sync: ProfileSync | null = null;

function loadProfile(profileID: string) {
  const epoch = getIdentityEpochSignal();
  const same = sync?.profileID === profileID && sync.epoch === epoch ? sync : null;
  if (same && same.state !== "failed") {
    same.active = true;
    return;
  }
  const current: ProfileSync = {
    profileID,
    epoch,
    state: "loading",
    active: true,
    // A retry after a failed read keeps this Profile's picks and their saves.
    picked: same?.picked ?? new Set(),
    writes: same?.writes ?? Promise.resolve(),
  };
  sync = current;
  // The values the browser held when the read began. A change since then (a
  // pick here, in another tab or in the Console) is newer than the read.
  const before = SCREEN_KINDS.map((screen) => [screen, readPosterSize(screen)] as const);
  fetchClientPrefs()
    .then((prefs) => {
      if (sync !== current) return;
      current.state = "loaded";
      const saved = (key: string) => parsePosterSize(prefs.find((pref) => pref.key === key)?.value);
      const single = saved(POSTER_SIZE_PREF_KEY);
      for (const [screen, held] of before) {
        // An unknown or missing value leaves the browser's value alone.
        const size = saved(posterSizePrefKey(screen)) ?? single;
        if (!size || current.picked.has(screen) || readPosterSize(screen) !== held) continue;
        if (size !== held) setBrowserPosterSize(size, screen);
      }
    })
    .catch(() => {
      // Keep the browser's value; the next shell mount reads again.
      if (sync === current && current.state === "loading") current.state = "failed";
    });
}

/** Test seam: forget the Profile sync. */
export function resetPosterSizeSync() {
  sync = null;
  sessionValues = {};
}

/** Pick `size` for `screen`, the current one unless Profile settings names another. */
export function setPosterSize(size: PosterSize, screen: ScreenKind = currentScreenKind()) {
  setBrowserPosterSize(size, screen);
  const current = sync;
  if (!current) return;
  current.picked.add(screen);
  if (!current.active) return;
  const { profileID } = current;
  // A queued save must not run under a later identity: once a Profile switch,
  // reveal or relock starts a new epoch, the session it would carry belongs
  // to someone else. A retried read or a Console visit for the same Profile
  // keeps the queue.
  const epoch = getIdentityEpochSignal();
  current.writes = current.writes
    .then(() => {
      if (sync?.profileID !== profileID) return;
      if (getIdentityEpochSignal() !== epoch || epoch?.aborted) return;
      return setClientPref(posterSizePrefKey(screen), size);
    })
    // A failed save keeps the browser's value; the next pick saves again.
    .catch(() => {});
}

/** The size for `screen`, or for the current screen when none is named. */
export function usePosterSize(screen?: ScreenKind): [PosterSize, (size: PosterSize) => void] {
  return [
    useSyncExternalStore(
      subscribe,
      () => readPosterSize(screen),
      () => DEFAULT_POSTER_SIZE,
    ),
    (size) => setPosterSize(size, screen),
  ];
}

/** The `sizes` hint a card image gives at the chosen poster size. */
export function useCardImageSizes(): string {
  return CARD_IMAGE_SIZES[usePosterSize()[0]];
}

/**
 * Keeps the root element's `data-poster-size` on the chosen size, and syncs
 * the choice with the signed-in Profile. With no Profile (signed out, enrolling,
 * the Console) the choice stays the browser's own.
 */
export function usePosterSizeRoot(profileID: string | null) {
  const [size] = usePosterSize();
  useLayoutEffect(() => {
    document.documentElement.dataset.posterSize = size;
  }, [size]);
  useEffect(() => {
    if (profileID) loadProfile(profileID);
    // Signed out, enrolling or in the Console: picks stay the browser's own,
    // and saves already queued for the Profile still run.
    else if (sync) sync.active = false;
  }, [profileID]);
}
