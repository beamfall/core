import type { SourceItem } from "@/lib/graphql/types";
import type { CullFlag } from "@/lib/photoCullStore";
import type { StringKey } from "@/strings";
import { isImageClass } from "./imageViewer";

// Photo culling in the web gallery (CORE-4759, openspec web-photo-culling): the keyboard
// reducer, the culling set and its filters, compare transforms and the rating reader. All of
// it is free of React so it is tested on its own.

/** Most photos one culling session loads (the gallery's pages, stopped at the cap). */
export const PHOTO_CULL_MAX_ITEMS = 1_000;
export const COMPARE_MIN = 2;
export const COMPARE_MAX = 4;
/** Rating reads in flight at once. */
export const RATING_READS_IN_FLIGHT = 4;

// --- Culling set --------------------------------------------------------------------------

/**
 * The photos a culling session works on: images the session's own libraryItems read returned,
 * minus anything listed but blocked (`locked`), capped at PHOTO_CULL_MAX_ITEMS.
 */
export function cullingSet(items: readonly SourceItem[]): {
  items: SourceItem[];
  capped: boolean;
} {
  const photos = items.filter(
    (item) => item.kind === "media" && isImageClass(item.mediaClass) && !item.locked,
  );
  return {
    items: photos.slice(0, PHOTO_CULL_MAX_ITEMS),
    capped: photos.length > PHOTO_CULL_MAX_ITEMS,
  };
}

/** Whether a loaded gallery page offers culling: it lists at least one photo. */
export function offersCulling(items: readonly SourceItem[]): boolean {
  return items.some((item) => item.kind === "media" && isImageClass(item.mediaClass));
}

// --- Ratings ------------------------------------------------------------------------------

/** Stars (0-5) shown for a stored 0-10 rating; an odd value from another client rounds up. */
export function ratingStars(rating: number): number {
  if (!Number.isFinite(rating) || rating <= 0) return 0;
  return Math.min(5, Math.ceil(rating / 2));
}

/** The 0-10 rating setRating takes for a star count; 0 clears. */
export function starsRating(stars: number): number {
  return Math.max(0, Math.min(5, Math.trunc(stars))) * 2;
}

// --- Filters ------------------------------------------------------------------------------

export const CULL_FILTERS = ["all", "picks", "rejects", "rated", "unrated"] as const;
export type CullFilter = (typeof CULL_FILTERS)[number];

export interface CullFilterResult {
  items: SourceItem[];
  /** Rated/Unrated while some ratings are still unknown. */
  partial: boolean;
  /** Ratings read so far, out of `total`. */
  known: number;
  total: number;
}

/**
 * Applies a culling filter. Rated and Unrated need each item's rating: an item whose rating is
 * still unknown is neither listed nor counted, and the result is marked partial.
 */
export function filterCullSet(
  items: readonly SourceItem[],
  filter: CullFilter,
  flagOf: (id: string) => CullFlag | undefined,
  ratingOf: (id: string) => number | undefined,
): CullFilterResult {
  const total = items.length;
  let known = 0;
  for (const item of items) if (ratingOf(item.id) !== undefined) known += 1;
  const byRating = filter === "rated" || filter === "unrated";
  const kept = items.filter((item) => {
    switch (filter) {
      case "picks":
        return flagOf(item.id) === "pick";
      case "rejects":
        return flagOf(item.id) === "reject";
      case "rated": {
        const rating = ratingOf(item.id);
        return rating !== undefined && rating > 0;
      }
      case "unrated":
        return ratingOf(item.id) === 0;
      default:
        return true;
    }
  });
  return { items: kept, partial: byRating && known < total, known, total };
}

// --- Keyboard -----------------------------------------------------------------------------

export type CullContext = "grid" | "compare" | "loupe";

export type CullAction =
  | { type: "flag"; flag: CullFlag | null }
  | { type: "rate"; stars: number }
  | { type: "move"; dx: number; dy: number }
  | { type: "extend"; dx: number; dy: number }
  | { type: "toggle-select" }
  | { type: "compare" }
  | { type: "lock" }
  | { type: "zoom"; direction: 1 | -1 }
  | { type: "loupe-start" }
  | { type: "loupe-end" }
  | { type: "sheet" }
  | { type: "escape" };

/** The parts of a KeyboardEvent the reducer reads. */
export interface CullKeyInput {
  type: "keydown" | "keyup";
  key: string;
  code: string;
  altKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
  shiftKey: boolean;
  repeat: boolean;
  isComposing: boolean;
  target: EventTarget | null;
}

/** Whether keys typed at the target are text, not culling commands. */
export function isEditableTarget(target: EventTarget | null): boolean {
  if (!target || typeof (target as Element).closest !== "function") return false;
  const element = target as HTMLElement;
  if (element.isContentEditable) return true;
  return !!element.closest(
    'input, textarea, select, [contenteditable=""], [contenteditable="true"], [role="textbox"], [role="combobox"]',
  );
}

const ARROWS: Record<string, [number, number]> = {
  ArrowLeft: [-1, 0],
  ArrowRight: [1, 0],
  ArrowUp: [0, -1],
  ArrowDown: [0, 1],
};

/** The star count a digit key names (top row or numpad, by physical code), else null. */
function digitStars(code: string): number | null {
  const match = /^(?:Digit|Numpad)([0-5])$/.exec(code);
  return match ? Number(match[1]) : null;
}

/**
 * Maps one key event in a culling context to an action, or null when culling does not handle
 * it. Letters match `key` case-insensitively; digits match the physical `code`, so a layout
 * that needs Shift for digits still rates.
 */
export function cullKey(context: CullContext, k: CullKeyInput): CullAction | null {
  // Releasing Alt ends the loupe wherever focus went: a held key must never strand it.
  if (context === "loupe" && k.key === "Alt" && k.type === "keyup") return { type: "loupe-end" };
  if (k.isComposing || k.ctrlKey || k.metaKey) return null;
  if (isEditableTarget(k.target)) return null;

  if (context === "loupe") {
    if (k.key === "Escape" && k.type === "keydown") return { type: "loupe-end" };
    return null;
  }
  if (k.type !== "keydown") return null;

  if (k.key === "Alt") {
    return context === "compare" && !k.repeat ? { type: "loupe-start" } : null;
  }
  if (k.altKey) return null;
  if (k.key === "Escape") return { type: "escape" };
  if (k.key === "?") return { type: "sheet" };

  const arrow = ARROWS[k.key];
  if (arrow) {
    const [dx, dy] = arrow;
    if (context === "grid" && k.shiftKey) return { type: "extend", dx, dy };
    return { type: "move", dx, dy };
  }

  const stars = digitStars(k.code);
  if (stars !== null) return k.repeat ? null : { type: "rate", stars };

  const letter = k.key.length === 1 ? k.key.toLowerCase() : "";
  if (letter === "p" || letter === "x" || letter === "u") {
    if (k.repeat) return null;
    return { type: "flag", flag: letter === "p" ? "pick" : letter === "x" ? "reject" : null };
  }
  if (context === "grid") {
    if (k.key === " " && !k.repeat) return { type: "toggle-select" };
    if (letter === "c" && !k.repeat) return { type: "compare" };
    return null;
  }
  if (letter === "l" && !k.repeat) return { type: "lock" };
  if (k.key === "+" || k.key === "=") return { type: "zoom", direction: 1 };
  if (k.key === "-") return { type: "zoom", direction: -1 };
  return null;
}

/**
 * The photo to focus when the filter hides (or the set drops) the focused one: the next shown
 * photo in the culling set's order, or the previous one when it was the last. `lastIndex` is the
 * hidden photo's last known place, used when it has left `order` altogether.
 */
export function focusAfterHide(
  order: readonly { id: string }[],
  shown: readonly { id: string }[],
  hiddenID: string | null,
  lastIndex = -1,
): string | null {
  if (shown.length === 0) return null;
  const shownIDs = new Set(shown.map((item) => item.id));
  const found = hiddenID === null ? -1 : order.findIndex((item) => item.id === hiddenID);
  const from = found >= 0 ? found + 1 : lastIndex;
  if (from < 0) return shown[0].id;
  for (let index = from; index < order.length; index += 1) {
    if (shownIDs.has(order[index].id)) return order[index].id;
  }
  for (let index = Math.min(from, order.length) - 1; index >= 0; index -= 1) {
    if (shownIDs.has(order[index].id)) return order[index].id;
  }
  return shown[0].id;
}

/** A key cap: literal text (a letter, digit, arrow or symbol) or a localized key name. */
export type CullKey = string | { name: "keySpace" | "keyShift" | "keyEscape" };

const SPACE: CullKey = { name: "keySpace" };
const SHIFT: CullKey = { name: "keyShift" };
const ESCAPE: CullKey = { name: "keyEscape" };

/** One row of the shortcut sheet: the keys and what they do. */
export interface CullShortcut {
  keys: CullKey[];
  label: StringKey;
}

/** The shortcuts active in a context, and only those. */
export function cullShortcuts(context: CullContext, option: string): CullShortcut[] {
  const common: CullShortcut[] = [
    { keys: ["P"], label: "photoCullKeyPick" },
    { keys: ["X"], label: "photoCullKeyReject" },
    { keys: ["U"], label: "photoCullKeyUnflag" },
    { keys: ["1", "–", "5"], label: "photoCullKeyRate" },
    { keys: ["0"], label: "photoCullKeyClearRating" },
  ];
  if (context === "grid") {
    return [
      ...common,
      { keys: ["←", "→", "↑", "↓"], label: "photoCullKeyMove" },
      { keys: [SPACE], label: "photoCullKeySelect" },
      { keys: [SHIFT, "←", "→"], label: "photoCullKeyExtend" },
      { keys: ["C"], label: "photoCullKeyCompare" },
      { keys: ["?"], label: "photoCullKeySheet" },
      { keys: [ESCAPE], label: "photoCullKeyClearSelection" },
    ];
  }
  if (context === "compare") {
    return [
      ...common,
      { keys: ["←", "→"], label: "photoCullKeyPane" },
      { keys: ["L"], label: "photoCullKeyLock" },
      { keys: ["+", "−"], label: "photoCullKeyZoom" },
      { keys: [option], label: "photoCullKeyLoupe" },
      { keys: ["?"], label: "photoCullKeySheet" },
      { keys: [ESCAPE], label: "photoCullKeyExitCompare" },
    ];
  }
  return [{ keys: [ESCAPE], label: "photoCullKeyEndLoupe" }];
}

/** "Option" on Apple platforms, "Alt" elsewhere. */
export function optionKeyName(platform: string): "Option" | "Alt" {
  return /mac|iphone|ipad|ipod/i.test(platform) ? "Option" : "Alt";
}

// --- Selection and compare ----------------------------------------------------------------

/** Why compare cannot open for a selection size, or null when it can. */
export function compareRefusal(count: number): "few" | "many" | null {
  if (count < COMPARE_MIN) return "few";
  if (count > COMPARE_MAX) return "many";
  return null;
}

/**
 * Pane transform: `scale` is relative to the pane's fit size, and (cx, cy) is the normalised
 * image point (0-1) at the pane centre, so photos of different resolutions and aspect ratios
 * align on the same relative point.
 */
export interface PaneTransform {
  scale: number;
  cx: number;
  cy: number;
}

export const FIT: PaneTransform = { scale: 1, cx: 0.5, cy: 0.5 };
export const MIN_SCALE = 1;
export const MAX_SCALE = 8;

function clampCentre(value: number, scale: number): number {
  const half = 0.5 / scale;
  return Math.min(1 - half, Math.max(half, value));
}

/** Clamps scale to [1, 8] and the centre to the range that keeps the image covering the pane. */
export function clampTransform(t: PaneTransform): PaneTransform {
  const scale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, Number.isFinite(t.scale) ? t.scale : 1));
  return { scale, cx: clampCentre(t.cx, scale), cy: clampCentre(t.cy, scale) };
}

/**
 * Zooms by `factor` keeping the image point under the pane point (px, py) (0-1, pane-relative)
 * where it is.
 */
export function zoomAt(t: PaneTransform, factor: number, px = 0.5, py = 0.5): PaneTransform {
  const imageX = t.cx + (px - 0.5) / t.scale;
  const imageY = t.cy + (py - 0.5) / t.scale;
  const scale = Math.min(MAX_SCALE, Math.max(MIN_SCALE, t.scale * factor));
  return clampTransform({
    scale,
    cx: imageX - (px - 0.5) / scale,
    cy: imageY - (py - 0.5) / scale,
  });
}

/** Pans by a drag of (dx, dy) in pane fractions. */
export function panBy(t: PaneTransform, dx: number, dy: number): PaneTransform {
  return clampTransform({ scale: t.scale, cx: t.cx - dx / t.scale, cy: t.cy - dy / t.scale });
}

/** A client-space rectangle (a DOMRect's fields). */
export interface PaneBox {
  left: number;
  top: number;
  width: number;
  height: number;
}

/**
 * The box a photo of `aspect` (width / height) fills when fitted whole and centred in `pane`,
 * before any zoom: what the transforms' fractions are relative to.
 */
export function fittedBox(pane: PaneBox, aspect: number): PaneBox {
  if (!(aspect > 0) || !Number.isFinite(aspect)) return pane;
  const width = Math.min(pane.width, pane.height * aspect);
  const height = width / aspect;
  return {
    left: pane.left + (pane.width - width) / 2,
    top: pane.top + (pane.height - height) / 2,
    width,
    height,
  };
}

/** A client point as fractions of the fitted photo (0-1 across it), for `zoomAt`. */
export function fittedPoint(pane: PaneBox, aspect: number, x: number, y: number): [number, number] {
  const box = fittedBox(pane, aspect);
  return [
    box.width ? (x - box.left) / box.width : 0.5,
    box.height ? (y - box.top) / box.height : 0.5,
  ];
}

/** A client drag distance as fractions of the fitted photo, for `panBy`. */
export function fittedDelta(
  pane: PaneBox,
  aspect: number,
  dx: number,
  dy: number,
): [number, number] {
  const box = fittedBox(pane, aspect);
  return [box.width ? dx / box.width : 0, box.height ? dy / box.height : 0];
}

/** The pixel point of the source image shown at the pane centre, for a source of w x h. */
export function centrePixel(t: PaneTransform, width: number, height: number): [number, number] {
  return [t.cx * width, t.cy * height];
}

export interface CompareState {
  ids: string[];
  lock: boolean;
  shared: PaneTransform;
  panes: PaneTransform[];
  focus: number;
  /** The B pane showing photo A, or null. */
  loupe: number | null;
}

export function openCompare(ids: readonly string[]): CompareState {
  return {
    ids: [...ids],
    lock: true,
    shared: FIT,
    panes: ids.map(() => FIT),
    focus: 0,
    loupe: null,
  };
}

export function paneTransform(state: CompareState, pane: number): PaneTransform {
  return state.lock ? state.shared : (state.panes[pane] ?? FIT);
}

/** Applies a transform change made in one pane: to every pane when locked, else to that one. */
export function transformPane(
  state: CompareState,
  pane: number,
  change: (t: PaneTransform) => PaneTransform,
): CompareState {
  if (state.lock) return { ...state, shared: change(state.shared) };
  return {
    ...state,
    panes: state.panes.map((t, index) => (index === pane ? change(t) : t)),
  };
}

/**
 * Lock off copies the shared transform into each pane; Lock on adopts the focused pane's
 * transform for every pane.
 */
export function toggleLock(state: CompareState): CompareState {
  if (state.lock) {
    return { ...state, lock: false, panes: state.ids.map(() => state.shared) };
  }
  return { ...state, lock: true, shared: state.panes[state.focus] ?? FIT };
}

export function focusPane(state: CompareState, pane: number): CompareState {
  const focus = Math.max(0, Math.min(state.ids.length - 1, pane));
  return focus === state.focus ? state : { ...state, focus };
}

/** Starts the A/B loupe on a B pane (any pane but the first); a no-op on pane A. */
export function startLoupe(state: CompareState, pane: number): CompareState {
  if (pane <= 0 || pane >= state.ids.length) return state;
  return { ...state, loupe: pane };
}

export function endLoupe(state: CompareState): CompareState {
  return state.loupe === null ? state : { ...state, loupe: null };
}

/** The photo a pane shows: its own, or photo A while the loupe holds it. */
export function paneMediaID(state: CompareState, pane: number): string {
  return state.loupe === pane ? state.ids[0] : state.ids[pane];
}

// --- Ratings reader -----------------------------------------------------------------------

export interface PhotoCullRatingApi {
  /** The acting Profile's 0-10 rating for one Media (itemState). */
  read: (mediaID: string, signal: AbortSignal) => Promise<number>;
  /** Writes the rating (setRating) and returns the stored value. */
  write: (mediaID: string, rating: number) => Promise<number>;
}

/** How long a settled rating write can still claim its engagement-changed echo. */
export const RATING_ECHO_WINDOW_MS = 5_000;

/**
 * Counts this session's own rating writes so their engagement-changed echoes can be told apart
 * from a change made elsewhere. The server's invalidation names no origin and is appended before
 * the write answers, so each write holds one credit from the moment it is sent until
 * RATING_ECHO_WINDOW_MS after it succeeds; a refused write appended nothing and gives its credit
 * back. Each epoch step claims one credit; a step with none to claim came from somewhere else.
 */
export class RatingEchoes {
  private readonly credits: { until: number }[] = [];

  constructor(
    private readonly now: () => number = () => Date.now(),
    private readonly window = RATING_ECHO_WINDOW_MS,
  ) {}

  /** Holds a credit for this write and returns the write unchanged. */
  track<T>(write: Promise<T>): Promise<T> {
    const credit = { until: Number.POSITIVE_INFINITY };
    this.credits.push(credit);
    write.then(
      () => {
        credit.until = this.now() + this.window;
      },
      () => {
        const index = this.credits.indexOf(credit);
        if (index >= 0) this.credits.splice(index, 1);
      },
    );
    return write;
  }

  /** Consumes one live credit; false when no write of this session can explain the change. */
  claim(): boolean {
    const now = this.now();
    for (let index = this.credits.length - 1; index >= 0; index -= 1) {
      if (this.credits[index].until < now) this.credits.splice(index, 1);
    }
    return this.credits.shift() !== undefined;
  }
}

/**
 * Reads ratings lazily with at most RATING_READS_IN_FLIGHT requests in flight, caches them for
 * the culling session, writes them optimistically with one write per photo in flight, and
 * reverts a refused write. `invalidate` (engagement-changed from elsewhere) marks the cache stale
 * and ignores every read already in flight: stale ratings keep showing, and filtering, until
 * their re-read answers, so a filter never empties or flickers. `dispose` stops it for good
 * (identity or scope change).
 */
export class PhotoCullRatings {
  private readonly known = new Map<string, number>();
  /** Known ratings another session may have changed; shown until their re-read answers. */
  private readonly stale = new Set<string>();
  private readonly failedIDs = new Set<string>();
  /** Photos whose read failed; not re-read until retryFailedReads or an invalidation. */
  private readonly readFailedIDs = new Set<string>();
  private readonly queue: string[] = [];
  private readonly queued = new Set<string>();
  private readonly reading = new Set<string>();
  private readonly writing = new Set<string>();
  /** Writes started per photo; a read started before the latest write is stale even once it settles. */
  private readonly writes = new Map<string, number>();
  private controller = new AbortController();
  private generation = 0;
  private disposed = false;
  private version = 0;
  private readonly listeners = new Set<() => void>();

  constructor(
    private readonly api: PhotoCullRatingApi,
    private readonly maxInFlight = RATING_READS_IN_FLIGHT,
  ) {}

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  getVersion = (): number => this.version;

  private changed(): void {
    this.version += 1;
    for (const listener of this.listeners) listener();
  }

  rating(mediaID: string): number | undefined {
    return this.known.get(mediaID);
  }

  failed(mediaID: string): boolean {
    return this.failedIDs.has(mediaID);
  }

  writePending(mediaID: string): boolean {
    return this.writing.has(mediaID);
  }

  /** True when this photo's last read failed and no value has arrived since. */
  readFailed(mediaID: string): boolean {
    return this.readFailedIDs.has(mediaID);
  }

  /** True while any read is queued or in flight. */
  get readsPending(): boolean {
    return this.queue.length > 0 || this.reading.size > 0;
  }

  /** Asks again for only the reads that failed. */
  retryFailedReads(): void {
    if (this.disposed || this.readFailedIDs.size === 0) return;
    const ids = [...this.readFailedIDs];
    this.readFailedIDs.clear();
    this.want(ids);
    this.changed();
  }

  private fresh(id: string): boolean {
    return this.known.has(id) && !this.stale.has(id);
  }

  /**
   * Asks for the ratings of these photos; fresh, queued, in-flight and read-failed ones are
   * skipped, so a failing read is not retried on every scroll or zoom.
   */
  want(ids: Iterable<string>): void {
    if (this.disposed) return;
    for (const id of ids) {
      if (
        this.fresh(id) ||
        this.queued.has(id) ||
        this.reading.has(id) ||
        this.readFailedIDs.has(id)
      ) {
        continue;
      }
      this.queued.add(id);
      this.queue.push(id);
    }
    this.pump();
  }

  private pump(): void {
    while (!this.disposed && this.reading.size < this.maxInFlight && this.queue.length > 0) {
      const id = this.queue.shift() as string;
      this.queued.delete(id);
      if (this.fresh(id)) continue;
      this.reading.add(id);
      const generation = this.generation;
      const writes = this.writes.get(id) ?? 0;
      this.api
        .read(id, this.controller.signal)
        .then(
          (rating) => {
            if (this.disposed || generation !== this.generation) return;
            // Settled before listeners hear of it, so readsPending is already current.
            this.reading.delete(id);
            // A write in flight owns the value until it settles, and a read started before a
            // write never replaces what that write stored.
            if (!this.writing.has(id) && (this.writes.get(id) ?? 0) === writes) {
              this.known.set(id, rating);
              this.stale.delete(id);
            } else if (!this.writing.has(id) && !this.known.has(id)) {
              // A write started after this read was refused with no rating to restore: this
              // answer may predate it, so ask again rather than leave the rating unknown.
              this.queued.add(id);
              this.queue.push(id);
            }
            this.readFailedIDs.delete(id);
            this.changed();
          },
          () => {
            // An aborted or superseded read is not a failure: invalidate re-asks for it. A real
            // failure leaves the rating unknown (never shown as unrated or hidden as rated) and
            // is recorded so the view can stop waiting and offer a retry.
            if (this.disposed || generation !== this.generation) return;
            this.reading.delete(id);
            this.readFailedIDs.add(id);
            this.changed();
          },
        )
        .finally(() => {
          if (generation !== this.generation) return;
          this.reading.delete(id);
          this.pump();
        });
    }
  }

  /**
   * Rates a photo (stars 0-5). Returns "dropped" while a write for it is in flight; the key is
   * not queued. `onRefused` runs after a refused write has been reverted.
   */
  rate(mediaID: string, stars: number, onRefused?: () => void): "sent" | "dropped" {
    if (this.disposed || this.writing.has(mediaID)) return "dropped";
    const previous = this.known.get(mediaID);
    const rating = starsRating(stars);
    this.writing.add(mediaID);
    this.writes.set(mediaID, (this.writes.get(mediaID) ?? 0) + 1);
    this.failedIDs.delete(mediaID);
    this.known.set(mediaID, rating);
    this.changed();
    this.api.write(mediaID, rating).then(
      (stored) => {
        if (this.disposed) return;
        this.writing.delete(mediaID);
        this.known.set(mediaID, stored);
        this.stale.delete(mediaID);
        this.readFailedIDs.delete(mediaID);
        this.changed();
      },
      () => {
        if (this.disposed) return;
        this.writing.delete(mediaID);
        this.failedIDs.add(mediaID);
        if (previous === undefined) {
          // Nothing to restore: read the rating again (a read in flight re-asks when it lands).
          // An earlier failed read no longer holds the photo back: this is a new ask.
          this.known.delete(mediaID);
          this.readFailedIDs.delete(mediaID);
          this.want([mediaID]);
        } else {
          this.known.set(mediaID, previous);
        }
        this.changed();
        onRefused?.();
      },
    );
    return "sent";
  }

  /**
   * Marks cached ratings stale (another session changed them): they keep showing until re-read,
   * and reads already in flight are ignored. A photo with a write in flight keeps its value.
   */
  invalidate(): void {
    if (this.disposed) return;
    this.generation += 1;
    this.controller.abort();
    this.controller = new AbortController();
    for (const id of this.known.keys()) if (!this.writing.has(id)) this.stale.add(id);
    // Another change is a fresh chance for a read that failed.
    this.readFailedIDs.clear();
    this.queue.length = 0;
    this.queued.clear();
    this.reading.clear();
    this.changed();
  }

  /** True once disposed; a disposed reader never reads or writes again. */
  get isDisposed(): boolean {
    return this.disposed;
  }

  dispose(): void {
    this.disposed = true;
    this.controller.abort();
    this.queue.length = 0;
    this.queued.clear();
    this.listeners.clear();
  }
}
