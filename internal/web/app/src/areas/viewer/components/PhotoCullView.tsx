import { Lock, LockOpen, ZoomIn, ZoomOut } from "lucide-react";
import {
  type PointerEvent as ReactPointerEvent,
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { ConfirmButton } from "@/components/ui/confirm-button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Segmented } from "@/components/ui/segmented";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import {
  type CullFlag,
  clearPhotoCullScope,
  PhotoCullFlagStore,
  type PhotoCullScope,
} from "@/lib/photoCullStore";
import { onViewerCacheClear } from "@/lib/viewerCache";
import type { StringKey } from "@/strings";
import { artworkBucketURL, artworkSlotURL } from "../lib/artwork";
import {
  type CompareState,
  CULL_FILTERS,
  type CullAction,
  type CullContext,
  type CullFilter,
  type CullKeyInput,
  compareRefusal,
  cullKey,
  cullShortcuts,
  endLoupe,
  filterCullSet,
  fittedDelta,
  fittedPoint,
  focusAfterHide,
  focusPane,
  openCompare,
  optionKeyName,
  type PaneTransform,
  type PhotoCullRatingApi,
  PhotoCullRatings,
  panBy,
  paneMediaID,
  paneTransform,
  ratingStars,
  startLoupe,
  toggleLock,
  transformPane,
  zoomAt,
} from "../lib/photoCull";

// The culling mode of a Photos Library's gallery (CORE-4759): keyboard flags and ratings over
// the loaded photos, instant filters, a contextual shortcut sheet, and a 2-4 photo compare
// with locked zoom and pan and a hold-Option A/B loupe. The parent keys this view by identity
// and scope, so nothing in it survives a Profile, Reveal or Library change.

const FILTER_LABELS: Record<CullFilter, StringKey> = {
  all: "photoCullFilterAll",
  picks: "photoCullFilterPicks",
  rejects: "photoCullFilterRejects",
  rated: "photoCullFilterRated",
  unrated: "photoCullFilterUnrated",
};

const PANE_LETTERS = ["A", "B", "C", "D"];
const ZOOM_STEP = 1.5;

// The filter is per tab: it survives navigation within one culling scope and resets for another,
// and is forgotten with the viewer cache (sign-in changes, privacy switches).
let rememberedFilter: { scope: string; filter: CullFilter } | null = null;

/** Forgets the remembered culling filter so the next culling session starts on All. */
export function forgetPhotoCullFilter(): void {
  rememberedFilter = null;
}

onViewerCacheClear(forgetPhotoCullFilter);

function scopeKey(scope: PhotoCullScope): string {
  return JSON.stringify([scope.server, scope.profileID, scope.libraryID, scope.revealed]);
}

export interface PhotoCullViewProps {
  /** The culling set: photos the session's own libraryItems read returned. */
  items: readonly SourceItem[];
  /** The gallery held more photos than the culling cap. */
  capped?: boolean;
  scope: PhotoCullScope;
  ratingApi: PhotoCullRatingApi;
  /** The full-size image for a compare pane; a thumbnail shows until it resolves. */
  imageURL?: (mediaID: string) => Promise<string>;
  /** Moves on engagement-changed; cached ratings are dropped and re-read. */
  engagementEpoch: number;
  onExit: () => void;
  /** Test seam: the browser storage the flags use. */
  storage?: Storage | null;
  /** Test seam: the platform the modifier name is chosen for. */
  platform?: string;
}

function browserPlatform(): string {
  if (typeof navigator === "undefined") return "";
  const data = (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData;
  return data?.platform || navigator.platform || "";
}

function thumbURL(item: SourceItem): string {
  const url = artworkSlotURL(item, "thumb") || artworkSlotURL(item, "poster");
  return artworkBucketURL(url, "w320");
}

function toInput(kb: KeyboardEvent): CullKeyInput {
  return {
    type: kb.type === "keyup" ? "keyup" : "keydown",
    key: kb.key,
    code: kb.code,
    altKey: kb.altKey,
    ctrlKey: kb.ctrlKey,
    metaKey: kb.metaKey,
    shiftKey: kb.shiftKey,
    repeat: kb.repeat,
    isComposing: kb.isComposing,
    target: kb.target,
  };
}

const CONTROLS =
  'button, a[href], input, select, textarea, summary, [role="button"], [role="radio"], [role="checkbox"], [role="tab"], [role="menuitem"], [role="switch"], [role="option"]';

/** True for a focusable control other than a culling card. */
function isOtherControl(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) return false;
  const control = target.closest(CONTROLS);
  return control !== null && !control.hasAttribute("data-media-id");
}

/** Columns in the rendered grid: the cards sharing the first card's row. */
function gridColumns(cards: (HTMLElement | undefined)[]): number {
  const first = cards[0];
  if (!first) return 1;
  const top = first.getBoundingClientRect().top;
  let columns = 0;
  for (const card of cards) {
    if (!card || card.getBoundingClientRect().top !== top) break;
    columns += 1;
  }
  return Math.max(1, columns);
}

export function PhotoCullView({
  items,
  capped = false,
  scope,
  ratingApi,
  imageURL,
  engagementEpoch,
  onExit,
  storage,
  platform = browserPlatform(),
}: PhotoCullViewProps) {
  const t = useT();
  const option = optionKeyName(platform);
  const key = scopeKey(scope);

  const [storeEpoch, setStoreEpoch] = useState(0);
  // A reset (storeEpoch) reopens the store.
  const store = useMemo(
    () =>
      storage === undefined
        ? new PhotoCullFlagStore(scope)
        : new PhotoCullFlagStore(scope, storage),
    [key, storage, storeEpoch],
  );
  const [, setFlagTick] = useState(0);
  // Another tab culling the same Library, or a reset there, shows here at once.
  useEffect(() => store.subscribe(() => setFlagTick((tick) => tick + 1)), [store]);

  // The reader belongs to the mounted effect, not to a memo: StrictMode (main.tsx) runs the
  // cleanup once on mount, so a reader found disposed is replaced, never reused, and the
  // ratings-reading effects below re-run against the replacement. A new API or scope also gets
  // a new reader, so no cached rating crosses scopes even without the parent's remount.
  const [ratings, setRatings] = useState(() => new PhotoCullRatings(ratingApi));
  const [ratingsApi, setRatingsApi] = useState(ratingApi);
  const [ratingsScope, setRatingsScope] = useState(key);
  if (ratingsApi !== ratingApi || ratingsScope !== key) {
    setRatingsApi(ratingApi);
    setRatingsScope(key);
    setRatings(new PhotoCullRatings(ratingApi));
  }
  useEffect(() => {
    if (ratings.isDisposed) {
      setRatings(new PhotoCullRatings(ratingsApi));
      return;
    }
    return () => ratings.dispose();
  }, [ratings, ratingsApi]);
  useSyncExternalStore(ratings.subscribe, ratings.getVersion, ratings.getVersion);

  const [filter, setFilterState] = useState<CullFilter>(() =>
    rememberedFilter?.scope === key ? rememberedFilter.filter : "all",
  );
  const setFilter = (next: CullFilter) => {
    rememberedFilter = { scope: key, filter: next };
    setFilterState(next);
  };

  const [focusedID, setFocusedID] = useState<string | null>(items[0]?.id ?? null);
  const [selection, setSelection] = useState<string[]>([]);
  const [compare, setCompare] = useState<CompareState | null>(null);
  const [hoverPane, setHoverPane] = useState<number | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);
  const [notice, setNotice] = useState<StringKey | null>(null);
  const [announcement, setAnnouncement] = useState("");
  const sheetOpener = useRef<HTMLElement | null>(null);
  const cardRefs = useRef(new Map<string, HTMLElement>());
  const paneRefs = useRef<(HTMLElement | null)[]>([]);
  const gridRef = useRef<HTMLUListElement | null>(null);

  const itemByID = useMemo(() => new Map(items.map((item) => [item.id, item])), [items]);
  const flagOf = useCallback((id: string) => store.get(id), [store]);
  const ratingOf = useCallback((id: string) => ratings.rating(id), [ratings]);
  // The control answers at once; the grid of up to a thousand cards follows as a non-urgent
  // render, keeping the previous cards until the new set is ready.
  const shownFilter = useDeferredValue(filter);
  const filterPending = shownFilter !== filter;
  const result = filterCullSet(items, shownFilter, flagOf, ratingOf);
  const visible = result.items;

  // Declared before the reads below so a changed epoch drops the cache before they re-ask.
  const seenEpoch = useRef(engagementEpoch);
  useEffect(() => {
    if (seenEpoch.current === engagementEpoch) return;
    seenEpoch.current = engagementEpoch;
    ratings.invalidate();
  }, [engagementEpoch, ratings]);

  // Rated and Unrated need every rating; the other filters read the cards in or near view.
  const needsAll = shownFilter === "rated" || shownFilter === "unrated";
  // Compare replaces the grid, so closing it mounts new cards to observe; so does a filter that
  // shows other photos, even as many. The joined IDs change only when the cards do.
  const comparing = compare !== null;
  const visibleIDs = visible.map((item) => item.id).join("\n");
  // engagementEpoch re-runs this after an invalidation.
  useEffect(() => {
    if (needsAll || typeof IntersectionObserver === "undefined") {
      ratings.want(items.map((item) => item.id));
      return;
    }
    const observer = new IntersectionObserver(
      (entries) => {
        const ids = entries
          .filter((entry) => entry.isIntersecting)
          .map((entry) => (entry.target as HTMLElement).dataset.mediaId ?? "")
          .filter(Boolean);
        if (ids.length) ratings.want(ids);
      },
      { rootMargin: "600px 0px" },
    );
    for (const card of cardRefs.current.values()) observer.observe(card);
    return () => observer.disconnect();
  }, [ratings, items, needsAll, visibleIDs, engagementEpoch, comparing]);

  // engagementEpoch re-asks for the panes' ratings after an invalidation; no card is observed then.
  // Keyed on the panes' photos, so a zoom, pan or loupe does not ask again.
  const compareIDs = compare?.ids.join("\n") ?? "";
  useEffect(() => {
    if (compareIDs) ratings.want(compareIDs.split("\n"));
  }, [compareIDs, ratings, engagementEpoch]);

  // The session can reload a smaller set when the gallery's membership changes. A photo that
  // left it leaves the selection, and a compare showing one closes.
  useEffect(() => {
    setSelection((current) => {
      const kept = current.filter((id) => itemByID.has(id));
      return kept.length === current.length ? current : kept;
    });
    setCompare((current) =>
      current && current.ids.some((id) => !itemByID.has(id)) ? null : current,
    );
  }, [itemByID]);

  // Whether keyboard focus is on a card. Removing the focused card fires no blur, so this
  // stays true until focus moves to something outside the grid.
  const gridFocused = useRef(false);

  // Focus follows the filter: a photo the filter hides gives focus to the next shown photo, or
  // the previous one at the end. Browser focus moves with it only when it was on the hidden
  // card, never away from another control.
  const focusedIndex = useRef(-1);
  useEffect(() => {
    if (focusedID && visible.some((item) => item.id === focusedID)) {
      focusedIndex.current = items.findIndex((item) => item.id === focusedID);
      return;
    }
    const next = focusAfterHide(items, visible, focusedID, focusedIndex.current);
    setFocusedID(next);
    const active = document.activeElement;
    const lost =
      !active || active === document.body || (gridRef.current?.contains(active) ?? false);
    if (next && gridFocused.current && lost) cardRefs.current.get(next)?.focus();
  }, [items, visible, focusedID]);

  const describe = useCallback(
    (id: string) => {
      const item = itemByID.get(id);
      const flag = store.get(id);
      const rating = ratings.rating(id);
      const parts = [item?.title || t("photoCullUntitled")];
      parts.push(
        t(
          flag === "pick"
            ? "photoCullFlagPicked"
            : flag === "reject"
              ? "photoCullFlagRejected"
              : "photoCullFlagNone",
        ),
      );
      parts.push(
        rating === undefined
          ? t("photoCullRatingUnknown")
          : t("photoCullStars", { count: ratingStars(rating) }),
      );
      if (ratings.failed(id)) parts.push(t("photoCullRatingFailed"));
      return parts.join(", ");
    },
    [itemByID, store, ratings, t],
  );

  function applyFlag(id: string, flag: CullFlag | null) {
    if (store.set(id, flag) === "limit") {
      setNotice("photoCullFlagLimit");
      return;
    }
    setFlagTick((tick) => tick + 1);
    setAnnouncement(describe(id));
  }

  function applyRating(id: string, stars: number) {
    // The optimistic stars live in the ratings cache, not `useOptimistic` (DESIGN-SYSTEM §3.6):
    // the Rated and Unrated filters, the echo ledger and "Rating not saved" read that cache
    // outside render, and React keeps every overlapping transition's optimistic value until the
    // last write settles, so a refused rating would stay shown while a later photo's write runs.
    // A refused write is reverted; announce the photo's restored state and the failure.
    const refused = () => setAnnouncement(describe(id));
    if (ratings.rate(id, stars, refused) === "dropped") return;
    setAnnouncement(
      stars === 0 ? t("photoCullRatingCleared") : t("photoCullStars", { count: stars }),
    );
  }

  function moveGridFocus(dx: number, dy: number, extend: boolean) {
    if (!visible.length) return;
    const index = Math.max(
      0,
      visible.findIndex((item) => item.id === focusedID),
    );
    const columns = dy ? gridColumns(visible.map((item) => cardRefs.current.get(item.id))) : 1;
    const next = Math.max(0, Math.min(visible.length - 1, index + dx + dy * columns));
    const id = visible[next].id;
    if (extend) {
      const from = visible[index].id;
      setSelection((current) => {
        const out = current.includes(from) ? [...current] : [...current, from];
        return out.includes(id) ? out : [...out, id];
      });
    }
    setFocusedID(id);
    cardRefs.current.get(id)?.focus();
  }

  function toggleSelected(id: string) {
    setSelection((current) =>
      current.includes(id) ? current.filter((other) => other !== id) : [...current, id],
    );
  }

  // A compare refusal stops applying once the selection is back within 2-4.
  const selectionFits = compareRefusal(selection.length) === null;
  useEffect(() => {
    if (!selectionFits) return;
    setNotice((current) =>
      current === "photoCullCompareTooMany" || current === "photoCullCompareTooFew"
        ? null
        : current,
    );
  }, [selectionFits]);

  function tryCompare() {
    const refusal = compareRefusal(selection.length);
    if (refusal === "many") {
      setNotice("photoCullCompareTooMany");
      return;
    }
    if (refusal === "few") {
      setNotice("photoCullCompareTooFew");
      return;
    }
    setNotice(null);
    setCompare(openCompare(selection));
    setAnnouncement(t("photoCullCompareOpened", { count: selection.length }));
  }

  const closeCompare = useCallback(() => {
    setCompare(null);
    setHoverPane(null);
    setAnnouncement(t("photoCullCompareClosed"));
  }, [t]);

  // Move focus to the focused pane (A) once compare opens, since the card that had it is gone,
  // and return it to the grid's focused card once compare closes.
  const hadCompare = useRef(false);
  const compareFocus = compare?.focus;
  useEffect(() => {
    if (compareFocus !== undefined) {
      if (!hadCompare.current) paneRefs.current[compareFocus]?.focus();
      hadCompare.current = true;
      return;
    }
    if (!hadCompare.current) return;
    hadCompare.current = false;
    if (focusedID) cardRefs.current.get(focusedID)?.focus();
  }, [compareFocus, focusedID]);

  const context: CullContext = compare ? (compare.loupe !== null ? "loupe" : "compare") : "grid";

  function openSheet() {
    sheetOpener.current =
      document.activeElement instanceof HTMLElement ? document.activeElement : null;
    setSheetOpen(true);
  }

  function runAction(action: CullAction, kb: KeyboardEvent) {
    if (compare) {
      const own = compare.ids[compare.focus];
      switch (action.type) {
        case "flag":
          applyFlag(own, action.flag);
          return;
        case "rate":
          applyRating(own, action.stars);
          return;
        case "move": {
          const next = focusPane(compare, compare.focus + action.dx + action.dy);
          setCompare(next);
          paneRefs.current[next.focus]?.focus();
          return;
        }
        case "lock": {
          const next = toggleLock(compare);
          setCompare(next);
          setAnnouncement(t(next.lock ? "photoCullLockOn" : "photoCullLockOff"));
          return;
        }
        case "zoom":
          setCompare(
            transformPane(compare, compare.focus, (tr) =>
              zoomAt(tr, action.direction > 0 ? ZOOM_STEP : 1 / ZOOM_STEP),
            ),
          );
          return;
        case "loupe-start": {
          kb.preventDefault();
          // Pane A cannot show itself, so a pointer resting on it defers to the focused pane.
          const pane = hoverPane !== null && hoverPane > 0 ? hoverPane : compare.focus;
          const next = startLoupe(compare, pane);
          if (next !== compare) {
            setCompare(next);
            setAnnouncement(t("photoCullLoupeOn"));
          }
          return;
        }
        case "loupe-end":
          kb.preventDefault();
          setCompare(endLoupe(compare));
          return;
        case "sheet":
          openSheet();
          return;
        case "escape":
          closeCompare();
          return;
        default:
          return;
      }
    }
    const id = focusedID;
    switch (action.type) {
      case "flag":
        if (id) applyFlag(id, action.flag);
        return;
      case "rate":
        if (id) applyRating(id, action.stars);
        return;
      case "move":
        moveGridFocus(action.dx, action.dy, false);
        return;
      case "extend":
        moveGridFocus(action.dx, action.dy, true);
        return;
      case "toggle-select":
        if (id) toggleSelected(id);
        return;
      case "compare":
        tryCompare();
        return;
      case "sheet":
        openSheet();
        return;
      case "escape":
        if (selection.length) {
          setSelection([]);
          setAnnouncement(t("photoCullSelectionCleared"));
        }
        return;
      default:
        return;
    }
  }

  // The keys are bound only while culling mode is mounted, so ordinary gallery keys are unchanged.
  const runRef = useRef(runAction);
  runRef.current = runAction;
  const contextRef = useRef(context);
  contextRef.current = context;
  const sheetRef = useRef(sheetOpen);
  sheetRef.current = sheetOpen;
  useEffect(() => {
    function onKey(kb: KeyboardEvent) {
      // Releasing Alt ends the loupe even when the sheet or another dialog has the keys.
      const endsLoupe = contextRef.current === "loupe" && kb.type === "keyup" && kb.key === "Alt";
      if (!endsLoupe && (sheetRef.current || kb.defaultPrevented)) return;
      // A dialog (the sheet, a reset confirmation) owns its keys.
      if (
        !endsLoupe &&
        kb.target instanceof Element &&
        kb.target.closest('[role="dialog"], [role="alertdialog"]')
      ) {
        return;
      }
      const action = cullKey(contextRef.current, toInput(kb));
      if (!action) return;
      // Space selects the focused photo only from a card or from no control at all; on a
      // toolbar button or other control it keeps its own activation.
      if (action.type === "toggle-select" && isOtherControl(kb.target)) return;
      // Space and arrows would otherwise press the focused card or scroll the page.
      if (action.type !== "loupe-start" && action.type !== "loupe-end") kb.preventDefault();
      runRef.current(action, kb);
    }
    window.addEventListener("keydown", onKey);
    window.addEventListener("keyup", onKey);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("keyup", onKey);
    };
  }, []);

  // A lost keyup cannot strand the loupe: blur and a hidden page end it.
  useEffect(() => {
    if (compare?.loupe == null) return;
    const end = () => setCompare((current) => (current ? endLoupe(current) : current));
    const onVisibility = () => {
      if (document.visibilityState === "hidden") end();
    };
    window.addEventListener("blur", end);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.removeEventListener("blur", end);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [compare?.loupe]);

  const notKept = store.notKept;
  // Once only failed reads are left, stop "Checking" and offer a retry of just those. A failed
  // re-read of a rating already shown counts too: that rating may be out of date.
  const readsFailed = !ratings.readsPending && items.some((item) => ratings.readFailed(item.id));
  const shortcuts = cullShortcuts(compare ? "compare" : "grid", option);

  return (
    <section
      aria-label={t("photoCullHeading")}
      data-cull-context={context}
      className="flex flex-col gap-3"
    >
      <div className="flex flex-wrap items-center gap-2">
        <Segmented
          label={t("photoCullFilterLabel")}
          value={filter}
          options={CULL_FILTERS.map((value) => ({ value, label: t(FILTER_LABELS[value]) }))}
          onChange={setFilter}
        />
        <p className="text-sm text-[var(--text-muted)]" data-testid="photo-cull-count">
          {result.partial && !readsFailed
            ? t("photoCullCheckingRatings", {
                known: result.known,
                total: result.total,
              })
            : t("photoCullCount", { count: visible.length, total: items.length })}
        </p>
        <div className="flex flex-wrap items-center gap-2 sm:ml-auto">
          <Button
            variant="outline"
            size="sm"
            disabled={!!compare || compareRefusal(selection.length) === "few"}
            onClick={tryCompare}
          >
            {t("photoCullCompareAction", { count: selection.length })}
          </Button>
          <Button variant="outline" size="sm" onClick={openSheet} aria-keyshortcuts="?">
            {t("photoCullShortcutsAction")}
          </Button>
          <ConfirmButton
            label={t("photoCullClearLibrary")}
            confirm="photoCullClearLibraryConfirm"
            variant="destructive"
            size="sm"
            onConfirm={() => {
              // Only this view's scope: a Revealed session never clears the kept record.
              const cleared = clearPhotoCullScope(scope, storage);
              setStoreEpoch((epoch) => epoch + 1);
              setAnnouncement(t("photoCullCleared", { count: cleared }));
            }}
          />
          <Button variant="secondary" size="sm" onClick={onExit}>
            {t("photoCullExit")}
          </Button>
        </div>
      </div>

      {notKept === "revealed" && (
        <InlineAlert tone="info">{t("photoCullNotKeptRevealed")}</InlineAlert>
      )}
      {notKept === "unavailable" && (
        <InlineAlert tone="warning">{t("photoCullNotKeptStorage")}</InlineAlert>
      )}
      {store.discarded && <InlineAlert tone="info">{t("photoCullDiscarded")}</InlineAlert>}
      {capped && <InlineAlert tone="info">{t("photoCullCapped")}</InlineAlert>}
      {notice && <InlineAlert tone="warning">{t(notice)}</InlineAlert>}
      {readsFailed && (
        <div className="flex flex-wrap items-center gap-2">
          <InlineAlert tone="danger">{t("photoCullRatingsReadFailed")}</InlineAlert>
          <Button variant="outline" size="sm" onClick={() => ratings.retryFailedReads()}>
            {t("jobRetryAction")}
          </Button>
        </div>
      )}

      <p role="status" aria-live="polite" className="sr-only" data-testid="photo-cull-live">
        {announcement}
      </p>

      {compare ? (
        <CompareView
          state={compare}
          itemByID={itemByID}
          option={option}
          imageURL={imageURL}
          flagOf={flagOf}
          ratingOf={ratingOf}
          failedOf={(id) => ratings.failed(id)}
          paneRefs={paneRefs}
          onChange={setCompare}
          onUpdate={(update) => setCompare((current) => (current ? update(current) : current))}
          onHover={setHoverPane}
          onClose={closeCompare}
        />
      ) : (
        <ul
          ref={gridRef}
          aria-label={t("photoCullGridLabel")}
          aria-busy={filterPending || undefined}
          onFocus={() => {
            gridFocused.current = true;
          }}
          onBlur={(blur) => {
            if (!blur.currentTarget.contains(blur.relatedTarget as Node | null)) {
              gridFocused.current = false;
            }
          }}
          className="m-0 grid list-none grid-cols-[repeat(auto-fill,minmax(10rem,1fr))] gap-3 p-0"
        >
          {visible.map((item) => (
            <CullCard
              key={item.id}
              item={item}
              flag={store.get(item.id)}
              rating={ratings.rating(item.id)}
              failed={ratings.failed(item.id)}
              selected={selection.includes(item.id)}
              selectionIndex={selection.indexOf(item.id)}
              label={describe(item.id)}
              refFor={(element) => {
                if (element) cardRefs.current.set(item.id, element);
                else cardRefs.current.delete(item.id);
              }}
              onFocus={() => setFocusedID(item.id)}
              onToggle={() => toggleSelected(item.id)}
            />
          ))}
        </ul>
      )}

      <Dialog open={sheetOpen} onOpenChange={setSheetOpen}>
        <DialogContent finalFocus={sheetOpener}>
          <DialogHeader>
            <DialogTitle>{t("photoCullSheetTitle")}</DialogTitle>
            <DialogDescription>
              {t(compare ? "photoCullSheetCompareLead" : "photoCullSheetGridLead")}
            </DialogDescription>
          </DialogHeader>
          <dl
            className="m-0 grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm"
            data-testid="photo-cull-sheet"
          >
            {shortcuts.map((shortcut) => (
              <div key={shortcut.label} className="contents">
                <dt className="flex gap-1">
                  {shortcut.keys.map((key) => {
                    const name = typeof key === "string" ? key : t(key.name);
                    return (
                      <kbd
                        key={name}
                        className="rounded-[var(--radius-control)] border border-[var(--border-control)] px-1.5 font-mono text-xs"
                      >
                        {name}
                      </kbd>
                    );
                  })}
                </dt>
                <dd className="m-0 text-[var(--text-secondary)]">
                  {t(shortcut.label, { option })}
                </dd>
              </div>
            ))}
          </dl>
        </DialogContent>
      </Dialog>
    </section>
  );
}

function FlagText({ flag }: { flag: CullFlag | undefined }) {
  const t = useT();
  if (!flag) return null;
  return (
    <span
      className={`rounded-[var(--radius-control)] px-1.5 text-xs font-medium ${
        flag === "pick"
          ? "bg-[var(--state-direct)] text-[var(--direct-ink)]"
          : "bg-[var(--state-danger)] text-[var(--danger-ink)]"
      }`}
    >
      {t(flag === "pick" ? "photoCullFlagPicked" : "photoCullFlagRejected")}
    </span>
  );
}

function StarsText({ rating, failed }: { rating: number | undefined; failed: boolean }) {
  const t = useT();
  if (failed) {
    return <span className="text-xs text-[var(--state-danger)]">{t("photoCullRatingFailed")}</span>;
  }
  if (rating === undefined) return null;
  const stars = ratingStars(rating);
  return (
    <span className="text-xs text-[var(--text-secondary)]" aria-hidden="true">
      {stars === 0 ? t("photoCullUnrated") : `${"★".repeat(stars)}${"☆".repeat(5 - stars)}`}
    </span>
  );
}

function CullCard({
  item,
  flag,
  rating,
  failed,
  selected,
  selectionIndex,
  label,
  refFor,
  onFocus,
  onToggle,
}: {
  item: SourceItem;
  flag: CullFlag | undefined;
  rating: number | undefined;
  failed: boolean;
  selected: boolean;
  selectionIndex: number;
  label: string;
  refFor: (element: HTMLButtonElement | null) => void;
  onFocus: () => void;
  onToggle: () => void;
}) {
  const src = thumbURL(item);
  const [loaded, setLoaded] = useState(false);
  return (
    <li className="m-0 list-none">
      <Button
        ref={refFor}
        variant="ghost"
        data-media-id={item.id}
        data-flag={flag ?? ""}
        aria-pressed={selected}
        aria-label={label}
        onFocus={onFocus}
        onClick={onToggle}
        className={`relative flex h-auto w-full flex-col items-stretch gap-1 rounded-[var(--radius-control)] p-1 whitespace-normal ${
          selected ? "outline-2 outline-[var(--accent-fg)] outline-solid" : ""
        } ${flag === "reject" ? "opacity-60" : ""}`}
      >
        <span
          className="block aspect-[3/2] w-full overflow-hidden rounded-[var(--radius-control)]"
          style={{ backgroundColor: item.artwork?.dominantColor || undefined }}
        >
          {src && (
            <img
              src={src}
              alt=""
              loading="lazy"
              decoding="async"
              data-loaded={loaded || undefined}
              ref={(img) => {
                if (img?.complete && img.naturalWidth > 0) setLoaded(true);
              }}
              onLoad={() => setLoaded(true)}
              className="size-full object-cover opacity-0 transition-opacity data-[loaded]:opacity-100 motion-reduce:transition-none"
            />
          )}
        </span>
        <span className="flex min-h-5 flex-wrap items-center gap-1 text-start" aria-hidden="true">
          {selectionIndex >= 0 && (
            <span className="rounded-[var(--radius-control)] bg-[var(--accent-fill)] px-1.5 text-xs font-medium text-[var(--accent-ink)]">
              {PANE_LETTERS[selectionIndex] ?? String(selectionIndex + 1)}
            </span>
          )}
          <FlagText flag={flag} />
          <StarsText rating={rating} failed={failed} />
        </span>
      </Button>
    </li>
  );
}

function CompareView({
  state,
  itemByID,
  option,
  imageURL,
  flagOf,
  ratingOf,
  failedOf,
  paneRefs,
  onChange,
  onUpdate,
  onHover,
  onClose,
}: {
  state: CompareState;
  itemByID: Map<string, SourceItem>;
  option: string;
  imageURL?: (mediaID: string) => Promise<string>;
  flagOf: (id: string) => CullFlag | undefined;
  ratingOf: (id: string) => number | undefined;
  failedOf: (id: string) => boolean;
  paneRefs: React.RefObject<(HTMLElement | null)[]>;
  onChange: (next: CompareState) => void;
  /** Applies a change to the latest state, so fast wheel and drag input never lose a step. */
  onUpdate: (update: (current: CompareState) => CompareState) => void;
  onHover: (pane: number | null) => void;
  onClose: () => void;
}) {
  const t = useT();
  const [sources, setSources] = useState<Record<string, string>>({});
  // Full-size images resolve lazily; a result for a closed compare is ignored.
  useEffect(() => {
    if (!imageURL) return;
    let active = true;
    for (const id of state.ids) {
      imageURL(id).then(
        (url) => {
          if (active && url) setSources((current) => ({ ...current, [id]: url }));
        },
        () => {},
      );
    }
    return () => {
      active = false;
    };
  }, [imageURL, state.ids]);

  const focused = paneTransform(state, state.focus);
  const zoom = (direction: 1 | -1) =>
    state.loupe === null &&
    onChange(
      transformPane(state, state.focus, (tr) =>
        zoomAt(tr, direction > 0 ? ZOOM_STEP : 1 / ZOOM_STEP),
      ),
    );

  return (
    <div className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="secondary" size="sm" onClick={onClose} aria-keyshortcuts="Escape">
          {t("photoCullCompareBack")}
        </Button>
        <Button
          variant="outline"
          size="sm"
          aria-pressed={state.lock}
          aria-keyshortcuts="L"
          onClick={() => onChange(toggleLock(state))}
        >
          {state.lock ? <Lock aria-hidden /> : <LockOpen aria-hidden />}
          {t("photoCullLock")}
        </Button>
        <Button
          variant="outline"
          size="icon-sm"
          aria-label={t("photoCullZoomOut")}
          disabled={focused.scale <= 1}
          onClick={() => zoom(-1)}
        >
          <ZoomOut aria-hidden />
        </Button>
        <Button
          variant="outline"
          size="icon-sm"
          aria-label={t("photoCullZoomIn")}
          onClick={() => zoom(1)}
        >
          <ZoomIn aria-hidden />
        </Button>
        <span className="text-sm text-[var(--text-muted)]" data-testid="photo-cull-zoom">
          {t("photoCullZoomLevel", { scale: focused.scale.toFixed(1) })}
        </span>
        <span className="text-sm text-[var(--text-muted)] sm:ml-auto">
          {t("photoCullLoupeHint", { option })}
        </span>
      </div>
      <div
        className={`grid gap-2 ${state.ids.length > 2 ? "grid-cols-2" : "grid-cols-1 sm:grid-cols-2"}`}
      >
        {state.ids.map((ownID, pane) => {
          const shownID = paneMediaID(state, pane);
          const own = itemByID.get(ownID);
          const shown = itemByID.get(shownID);
          return (
            <ComparePane
              key={ownID}
              pane={pane}
              letter={PANE_LETTERS[pane]}
              ownTitle={own?.title || t("photoCullUntitled")}
              shownID={shownID}
              shownSrc={
                sources[shownID] ||
                (shown
                  ? artworkBucketURL(
                      artworkSlotURL(shown, "thumb") || artworkSlotURL(shown, "poster"),
                      "w1280",
                    )
                  : "")
              }
              shownColor={shown?.artwork?.dominantColor || undefined}
              looping={state.loupe === pane}
              transform={paneTransform(state, pane)}
              focused={state.focus === pane}
              flag={flagOf(ownID)}
              rating={ratingOf(ownID)}
              failed={failedOf(ownID)}
              refFor={(element) => {
                paneRefs.current[pane] = element;
              }}
              onFocus={() => onChange(focusPane(state, pane))}
              onHover={(inside) => onHover(inside ? pane : null)}
              onTransform={(change) =>
                onUpdate((current) =>
                  // The loupe is a temporary look: it never changes a pane's saved framing.
                  current.loupe !== null
                    ? current
                    : transformPane(focusPane(current, pane), pane, change),
                )
              }
            />
          );
        })}
      </div>
    </div>
  );
}

function ComparePane({
  pane,
  letter,
  ownTitle,
  shownID,
  shownSrc,
  shownColor,
  looping,
  transform,
  focused,
  flag,
  rating,
  failed,
  refFor,
  onFocus,
  onHover,
  onTransform,
}: {
  pane: number;
  letter: string;
  ownTitle: string;
  shownID: string;
  shownSrc: string;
  /** The shown photo's dominant colour, the backdrop until its image loads. */
  shownColor?: string;
  looping: boolean;
  transform: PaneTransform;
  focused: boolean;
  flag: CullFlag | undefined;
  rating: number | undefined;
  failed: boolean;
  refFor: (element: HTMLButtonElement | null) => void;
  onFocus: () => void;
  onHover: (inside: boolean) => void;
  onTransform: (change: (t: PaneTransform) => PaneTransform) => void;
}) {
  const t = useT();
  const viewport = useRef<HTMLButtonElement | null>(null);
  const drag = useRef<{ x: number; y: number } | null>(null);
  const [aspect, setAspect] = useState(3 / 2);
  // The source whose image has loaded; the loupe swaps the source, which fades in afresh.
  const [loadedSrc, setLoadedSrc] = useState("");
  const loaded = shownSrc !== "" && loadedSrc === shownSrc;
  const transformRef = useRef(onTransform);
  transformRef.current = onTransform;
  const aspectRef = useRef(aspect);
  aspectRef.current = aspect;

  // Wheel zoom must cancel page scroll, which React's passive wheel listener cannot. Pointer
  // positions and distances are fractions of the fitted photo, not of the pane around it.
  useEffect(() => {
    const element = viewport.current;
    if (!element) return;
    const onWheel = (wheel: WheelEvent) => {
      wheel.preventDefault();
      const [px, py] = fittedPoint(
        element.getBoundingClientRect(),
        aspectRef.current,
        wheel.clientX,
        wheel.clientY,
      );
      const factor = wheel.deltaY < 0 ? 1.15 : 1 / 1.15;
      transformRef.current((tr) => zoomAt(tr, factor, px, py));
    };
    element.addEventListener("wheel", onWheel, { passive: false });
    return () => element.removeEventListener("wheel", onWheel);
  }, []);

  function onPointerDown(pointer: ReactPointerEvent<HTMLButtonElement>) {
    drag.current = { x: pointer.clientX, y: pointer.clientY };
    pointer.currentTarget.setPointerCapture?.(pointer.pointerId);
  }
  function onPointerMove(pointer: ReactPointerEvent<HTMLButtonElement>) {
    const start = drag.current;
    if (!start) return;
    const rect = pointer.currentTarget.getBoundingClientRect();
    if (!rect.width || !rect.height) return;
    const [dx, dy] = fittedDelta(
      rect,
      aspect,
      pointer.clientX - start.x,
      pointer.clientY - start.y,
    );
    drag.current = { x: pointer.clientX, y: pointer.clientY };
    onTransform((tr) => panBy(tr, dx, dy));
  }
  function endDrag() {
    drag.current = null;
  }

  const stars = rating === undefined ? undefined : ratingStars(rating);
  const status = [
    t(
      flag === "pick"
        ? "photoCullFlagPicked"
        : flag === "reject"
          ? "photoCullFlagRejected"
          : "photoCullFlagNone",
    ),
    stars === undefined ? t("photoCullRatingUnknown") : t("photoCullStars", { count: stars }),
    ...(failed ? [t("photoCullRatingFailed")] : []),
  ].join(", ");

  return (
    <figure
      className={`m-0 flex flex-col gap-1 rounded-[var(--radius-control)] p-1 ${
        focused ? "outline-2 outline-[var(--accent-fg)] outline-solid" : ""
      }`}
      data-pane={letter}
      data-shown={shownID}
      onPointerEnter={() => onHover(true)}
      onPointerLeave={() => onHover(false)}
    >
      <Button
        ref={(element) => {
          viewport.current = element;
          refFor(element);
        }}
        variant="ghost"
        aria-label={t("photoCullPaneLabel", { letter, title: ownTitle, status })}
        aria-current={focused || undefined}
        onFocus={onFocus}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={endDrag}
        onPointerCancel={endDrag}
        className="relative flex aspect-[4/3] h-auto w-full touch-none items-center justify-center overflow-hidden bg-[var(--bg-raised)] p-0"
        style={{ containerType: "size" }}
      >
        <span
          className="block"
          data-testid={`photo-cull-transform-${letter}`}
          data-scale={transform.scale}
          data-cx={transform.cx}
          data-cy={transform.cy}
          style={{
            aspectRatio: aspect,
            width: `min(100cqw, calc(100cqh * ${aspect}))`,
            transform: `scale(${transform.scale}) translate(${(0.5 - transform.cx) * 100}%, ${(0.5 - transform.cy) * 100}%)`,
            backgroundColor: shownColor,
          }}
        >
          {shownSrc && (
            <img
              src={shownSrc}
              alt=""
              draggable={false}
              data-loaded={loaded || undefined}
              ref={(img) => {
                if (img?.complete && img.naturalWidth > 0) setLoadedSrc(shownSrc);
              }}
              onLoad={(load) => {
                const img = load.currentTarget;
                if (img.naturalWidth && img.naturalHeight)
                  setAspect(img.naturalWidth / img.naturalHeight);
                setLoadedSrc(shownSrc);
              }}
              className="size-full object-fill opacity-0 transition-opacity select-none data-[loaded]:opacity-100 motion-reduce:transition-none"
            />
          )}
        </span>
      </Button>
      <figcaption className="flex flex-wrap items-center gap-1 text-xs">
        <span className="font-medium text-[var(--text-primary)]">
          {looping ? t("photoCullPaneShowingA", { letter }) : letter}
        </span>
        <span className="truncate text-[var(--text-secondary)]">{ownTitle}</span>
        <FlagText flag={flag} />
        <StarsText rating={rating} failed={failed} />
        {pane === 0 && (
          <span className="text-[var(--text-muted)]">{t("photoCullPaneReference")}</span>
        )}
      </figcaption>
    </figure>
  );
}
