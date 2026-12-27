import { Ban, Pin, PinOff, X } from "lucide-react";
import { memo, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useT } from "@/lib/i18n";
import { formatDuration } from "../lib/trackList";
import type { PlayQueueItem } from "../lib/watchQueue";

// Measure `row` relative to the `.bf-queue-drawer-tracklist` scroll content origin.
// Each row button sits inside a `position: relative` `<li>`, so `row.offsetTop`
// alone is `0` rather than its offset within the tracklist.
function measureRowInTracklist(
  list: HTMLElement,
  row: HTMLElement,
): { top: number; height: number } {
  const rowRect = row.getBoundingClientRect();
  if (rowRect.height > 0) {
    const listRect = list.getBoundingClientRect();
    return {
      top: rowRect.top - listRect.top + list.scrollTop,
      height: rowRect.height,
    };
  }
  let top = 0;
  let el: HTMLElement | null = row;
  while (el && el !== list) {
    top += el.offsetTop;
    const parent: Element | null = el.offsetParent;
    if (!(parent instanceof HTMLElement)) break;
    if (parent !== list && !list.contains(parent)) break;
    el = parent;
  }
  return { top, height: row.offsetHeight };
}

// The audio Playlist drawer (CORE-3216): a fixed-order tracklist along the
// stage's right edge with a gliding highlight pill for the current track and
// optional pinning. A row plays that item; queue edits happen elsewhere.
export const UpNextDrawer = memo(function UpNextDrawer({
  items,
  upcoming: playOrder,
  currentID,
  pinned = false,
  skippedIDs,
  onToggleSkip,
  onPinToggle,
  onPick,
  onClose,
}: {
  items: readonly PlayQueueItem[];
  /** The items in the order they will play, wrapped under repeat all; the queue order when absent. */
  upcoming?: readonly PlayQueueItem[];
  currentID: string;
  pinned?: boolean;
  skippedIDs?: ReadonlySet<string>;
  onToggleSkip?: (item: PlayQueueItem) => void;
  onPinToggle?: () => void;
  onPick: (item: PlayQueueItem) => void;
  onClose: () => void;
}) {
  const t = useT();
  const listID = useId();
  const rows = useMemo(() => {
    const at = items.findIndex((item) => item.id === currentID);
    const nowItem = at >= 0 ? items[at] : undefined;
    const nextItems = playOrder ?? (at >= 0 ? items.slice(at + 1) : items);
    const nextIDs = new Set(nextItems.map((item) => item.id));
    const beforeItems = at > 0 ? items.slice(0, at).filter((item) => !nextIDs.has(item.id)) : [];
    const indexByID = new Map(items.map((item, idx) => [item.id, idx + 1]));

    const result: Array<{
      item: PlayQueueItem;
      state: "before" | "now" | "next";
      number: number;
    }> = [];
    for (const item of beforeItems) {
      result.push({ item, state: "before", number: indexByID.get(item.id) ?? result.length + 1 });
    }
    if (nowItem) {
      result.push({
        item: nowItem,
        state: "now",
        number: indexByID.get(nowItem.id) ?? result.length + 1,
      });
    }
    for (const item of nextItems) {
      result.push({ item, state: "next", number: indexByID.get(item.id) ?? result.length + 1 });
    }
    return result;
  }, [items, playOrder, currentID]);

  const closeRef = useRef<HTMLButtonElement>(null);
  const initialPinnedRef = useRef(pinned);
  const listRef = useRef<HTMLDivElement>(null);
  const activeRowRef = useRef<HTMLButtonElement>(null);
  const [pill, setPill] = useState<{ top: number; height: number } | null>(null);

  useEffect(() => {
    if (!initialPinnedRef.current) {
      closeRef.current?.focus({ preventScroll: true });
    }
  }, []);

  useLayoutEffect(() => {
    const updatePill = () => {
      const list = listRef.current;
      const row = activeRowRef.current;
      if (!list || !row) {
        setPill(null);
        return;
      }
      const next = measureRowInTracklist(list, row);
      setPill((prev) =>
        prev && prev.top === next.top && prev.height === next.height ? prev : next,
      );
    };
    updatePill();
    const container = listRef.current;
    if (!container || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(updatePill);
    observer.observe(container);
    return () => observer.disconnect();
  }, [rows, currentID]);

  useEffect(() => {
    const list = listRef.current;
    const row = activeRowRef.current;
    if (!list || !row) return;
    const { top: rowTop, height: rowHeight } = measureRowInTracklist(list, row);
    const rowBottom = rowTop + rowHeight;
    const viewTop = list.scrollTop;
    const viewBottom = viewTop + list.clientHeight;
    let targetTop: number | null = null;
    if (rowTop < viewTop) {
      targetTop = rowTop;
    } else if (rowBottom > viewBottom) {
      targetTop = rowBottom - list.clientHeight;
    }
    if (targetTop === null) return;
    const reduced = window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches;
    if (typeof list.scrollTo === "function") {
      list.scrollTo({ top: targetTop, behavior: reduced ? "auto" : "smooth" });
    } else {
      list.scrollTop = targetTop;
    }
  }, [currentID]);

  const pinLabel = pinned ? t("unpinPlaylist") : t("pinPlaylist");

  return (
    <aside
      className="bf-queue-drawer"
      data-pinned={pinned ? "true" : undefined}
      aria-label={t("playlist")}
      onKeyDown={(event) => {
        if (event.key === "Escape" && !pinned) {
          event.stopPropagation();
          onClose();
        }
      }}
    >
      <header className="bf-queue-drawer-head">
        <h2 className="bf-queue-drawer-heading">{t("playlist")}</h2>
        <div className="bf-queue-drawer-actions">
          {onPinToggle && (
            <button
              type="button"
              className="bf-control is-icon bf-queue-drawer-pin"
              aria-pressed={!!pinned}
              aria-label={pinLabel}
              title={pinLabel}
              onClick={onPinToggle}
            >
              {pinned ? <PinOff aria-hidden="true" /> : <Pin aria-hidden="true" />}
            </button>
          )}
          <button
            ref={closeRef}
            type="button"
            className="bf-control is-icon"
            aria-label={t("dismiss")}
            onClick={onClose}
          >
            <X aria-hidden="true" />
          </button>
        </div>
      </header>
      <div className="bf-queue-drawer-tracklist" ref={listRef}>
        {pill && (
          <div
            aria-hidden="true"
            className="bf-queue-drawer-active-pill"
            style={{
              transform: `translateY(${pill.top}px)`,
              height: `${pill.height}px`,
            }}
          />
        )}
        <ol className="bf-queue-drawer-list">
          {rows.map(({ item, state, number }, index) => {
            const duration = Number.isFinite(item.durationSeconds)
              ? formatDuration(item.durationSeconds)
              : "";
            const durationID = duration ? `${listID}-time-${index}` : undefined;
            const skipped = skippedIDs?.has(item.id) ?? false;
            const skipTitle = skipped ? t("stopSkipping") : t("alwaysSkip");
            const skipLabel = skipped
              ? t("stopSkippingTrack", { title: item.title })
              : t("alwaysSkipTrack", { title: item.title });
            return (
              <li
                key={item.id}
                className="bf-queue-drawer-item"
                data-skipped={skipped ? "true" : undefined}
              >
                <button
                  ref={state === "now" ? activeRowRef : undefined}
                  type="button"
                  className="bf-queue-drawer-row"
                  data-state={state}
                  aria-label={item.title}
                  aria-describedby={durationID}
                  aria-current={state === "now" ? "true" : undefined}
                  disabled={state === "now"}
                  onClick={() => onPick(item)}
                >
                  <span className="bf-queue-drawer-num" aria-hidden="true">
                    {number}
                  </span>
                  <span className="bf-queue-drawer-title" title={item.title}>
                    {item.title}
                  </span>
                  {duration && (
                    <span id={durationID} className="bf-queue-drawer-duration" dir="ltr">
                      {duration}
                    </span>
                  )}
                </button>
                {onToggleSkip && (
                  <button
                    type="button"
                    className="bf-queue-drawer-skip"
                    aria-pressed={skipped}
                    aria-label={skipLabel}
                    title={skipTitle}
                    onClick={() => onToggleSkip(item)}
                  >
                    <Ban aria-hidden="true" />
                  </button>
                )}
              </li>
            );
          })}
        </ol>
      </div>
    </aside>
  );
});
