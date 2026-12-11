import {
  type KeyboardEvent,
  type PointerEvent,
  useId,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { useDisplayLocale, useT } from "@/lib/i18n";
import type { LibraryItemsDate } from "../lib/libraryBrowse";
import { timelineMonthAt, timelineMonthLabel, timelineYear, timelineYears } from "../lib/timeline";

// Below 360px wide, or on a viewport too short to space the years out, the
// rail is too cramped to scrub, so a "Dates" control opens a sheet of years.
const NARROW_QUERY = "(max-width: 359px)";
const RAIL_MAX_HEIGHT = 560;
const RAIL_VIEWPORT_CLEARANCE = 84;
const RAIL_PADDING = 12;
const RAIL_MIN_HEIGHT = 200;
// Year labels closer than this (in pixels) to the one above are left out, so
// a burst of recent years never stacks its labels.
const YEAR_LABEL_GAP = 18;

function subscribeViewport(onChange: () => void): () => void {
  window.addEventListener("resize", onChange);
  const query = typeof window.matchMedia === "function" ? window.matchMedia(NARROW_QUERY) : null;
  query?.addEventListener("change", onChange);
  return () => {
    window.removeEventListener("resize", onChange);
    query?.removeEventListener("change", onChange);
  };
}

function isNarrow(): boolean {
  return typeof window.matchMedia === "function" && window.matchMedia(NARROW_QUERY).matches;
}

function viewportHeight(): number {
  return window.innerHeight;
}

// The date index rail beside a Timeline (CORE-2985, photos design §3.1 W1):
// year ticks and month density marks laid out by where each month starts in
// the whole result, so the rail reads as the scroll's own map. The server
// reports each month's offset and size (CORE-2984), so a jump loads only the
// page it lands on. The rail is one slider: Up and Down move a month, Page Up
// and Page Down a year, Home and End to either end, each jumping the grid;
// Enter also focuses the month's first item. Dragging shows the month under
// the pointer in a bubble and jumps there on release.
export function LibraryDateRail({
  dates,
  current,
  onJump,
}: {
  /** The result's months in browse order (newest first on a descending timeline). */
  dates: LibraryItemsDate[];
  /** The index of the month at the top of the grid. */
  current: number;
  onJump: (offset: number, focusItem: boolean) => void;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const hintID = useId();
  const narrow = useSyncExternalStore(subscribeViewport, isNarrow, () => false);
  const height = useSyncExternalStore(subscribeViewport, viewportHeight, () => 0);
  const [selected, setSelected] = useState<number | null>(null);
  const [bubble, setBubble] = useState<{ month: number; top: number } | null>(null);
  const [sheetOpen, setSheetOpen] = useState(false);
  const trackRef = useRef<HTMLDivElement>(null);
  const draggingRef = useRef(false);
  const pickedRef = useRef(false);
  // The grid reports where it is; a keyboard move holds its own month until
  // the grid catches up with it.
  const [followed, setFollowed] = useState(current);
  if (followed !== current) {
    setFollowed(current);
    setSelected(null);
  }

  if (dates.length === 0) return null;
  const last = dates[dates.length - 1];
  const dated = last.offset + last.count;
  const years = timelineYears(dates);
  const railHeight = Math.min(height - RAIL_VIEWPORT_CLEARANCE, RAIL_MAX_HEIGHT);
  const cramped = narrow || (height > 0 && railHeight < RAIL_MIN_HEIGHT);
  const active = Math.min(selected ?? current, dates.length - 1);
  const fraction = (offset: number) => (dated > 0 ? offset / dated : 0);
  const peak = Math.max(...dates.map((date) => date.count));
  const trackHeight = Math.max(railHeight - RAIL_PADDING, 1);

  const monthName = (index: number) => timelineMonthLabel(dates[index].key, locale);
  const valueText = (index: number) =>
    t("libraryDateRailValue", { date: monthName(index), count: dates[index].count });

  function jump(index: number, focusItem: boolean) {
    const date = dates[index];
    if (!date) return;
    setSelected(index);
    onJump(date.offset, focusItem);
  }

  // The year label rows: each year where its first month starts, leaving out
  // one that would crowd the label above it.
  const labels: { year: string; top: number }[] = [];
  for (const year of years) {
    const top = fraction(year.offset);
    const previous = labels[labels.length - 1];
    if (previous && (top - previous.top) * trackHeight < YEAR_LABEL_GAP) continue;
    labels.push({ year: year.year, top });
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    const year = years.findLastIndex((entry) => entry.first <= active);
    let target: number | undefined;
    if (event.key === "ArrowDown" || event.key === "ArrowRight") target = active + 1;
    else if (event.key === "ArrowUp" || event.key === "ArrowLeft") target = active - 1;
    else if (event.key === "PageDown") target = years[year + 1]?.first ?? dates.length - 1;
    else if (event.key === "PageUp")
      target = active > years[year].first ? years[year].first : (years[year - 1]?.first ?? 0);
    else if (event.key === "Home") target = 0;
    else if (event.key === "End") target = dates.length - 1;
    else if (event.key === "Enter") {
      event.preventDefault();
      jump(active, true);
      return;
    } else return;
    event.preventDefault();
    jump(Math.max(0, Math.min(dates.length - 1, target)), false);
  }

  function monthAt(clientY: number): { month: number; top: number } | null {
    const rect = trackRef.current?.getBoundingClientRect();
    if (!rect || rect.height <= 0) return null;
    const top = Math.max(0, Math.min(rect.height, clientY - rect.top));
    return { month: timelineMonthAt(dates, Math.floor((top / rect.height) * dated)), top };
  }

  function onPointerDown(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0) return;
    draggingRef.current = true;
    event.currentTarget.setPointerCapture?.(event.pointerId);
    setBubble(monthAt(event.clientY));
  }

  function onPointerMove(event: PointerEvent<HTMLDivElement>) {
    if (!draggingRef.current) return;
    setBubble(monthAt(event.clientY));
  }

  function endDrag(commit: boolean) {
    if (!draggingRef.current) return;
    draggingRef.current = false;
    if (commit && bubble) jump(bubble.month, false);
    setBubble(null);
  }

  if (cramped) {
    return (
      <>
        <button
          type="button"
          className="bf-letter-rail-trigger"
          aria-haspopup="dialog"
          onClick={() => {
            pickedRef.current = false;
            setSheetOpen(true);
          }}
        >
          {t("libraryDateRailTrigger")}
        </button>
        <Dialog open={sheetOpen} onOpenChange={setSheetOpen}>
          <DialogContent
            className="flex max-h-[calc(100dvh-1rem)] flex-col"
            finalFocus={() => !pickedRef.current}
          >
            <DialogHeader>
              <DialogTitle>{t("libraryDateRailLabel")}</DialogTitle>
            </DialogHeader>
            <ul className="bf-date-sheet">
              {years.map((year) => (
                <li key={year.year}>
                  <button
                    type="button"
                    aria-current={
                      timelineYear(dates[active].key) === year.year ? "true" : undefined
                    }
                    onClick={() => {
                      pickedRef.current = true;
                      setSheetOpen(false);
                      jump(year.first, true);
                    }}
                  >
                    {year.year}
                    <small>{t("libraryDateRailCount", { count: year.count })}</small>
                  </button>
                </li>
              ))}
            </ul>
          </DialogContent>
        </Dialog>
      </>
    );
  }

  return (
    <div
      role="slider"
      tabIndex={0}
      className="bf-date-rail"
      aria-label={t("libraryDateRailLabel")}
      aria-orientation="vertical"
      aria-valuemin={0}
      aria-valuemax={dates.length - 1}
      aria-valuenow={active}
      aria-valuetext={valueText(active)}
      aria-describedby={hintID}
      onKeyDown={onKeyDown}
      onPointerDown={onPointerDown}
      onPointerMove={onPointerMove}
      onPointerUp={() => endDrag(true)}
      onPointerCancel={() => endDrag(false)}
    >
      <div ref={trackRef} className="bf-date-rail-track" aria-hidden="true">
        {dates.map((date) => (
          <span
            key={date.key}
            className="bf-date-rail-mark"
            style={{
              top: `${fraction(date.offset) * 100}%`,
              width: `${4 + Math.round(10 * Math.sqrt(date.count / peak))}px`,
            }}
          />
        ))}
        {labels.map((label) => (
          <span
            key={label.year}
            className="bf-date-rail-year"
            style={{ top: `${label.top * 100}%` }}
          >
            {label.year}
          </span>
        ))}
        <span
          className="bf-date-rail-current"
          style={{ top: `${fraction(dates[active].offset) * 100}%` }}
        />
      </div>
      {bubble && (
        <div
          className="bf-date-bubble"
          style={{ top: Math.max(0, bubble.top - 18) }}
          aria-hidden="true"
        >
          {monthName(bubble.month)}
          <small>{t("libraryDateRailCount", { count: dates[bubble.month].count })}</small>
        </div>
      )}
      <span id={hintID} className="sr-only">
        {t("libraryDateRailHint")}
      </span>
    </div>
  );
}
