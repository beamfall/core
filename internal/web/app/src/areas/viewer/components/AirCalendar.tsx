import {
  CalendarDays,
  Check,
  ChevronLeft,
  ChevronRight,
  Columns3,
  ExternalLink,
  List,
  Loader2,
  Play,
  Search,
  Sparkles,
} from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { displayString } from "@/lib/display";
import { fetchSourceItems } from "@/lib/graphql";
import type { LibrarySummary, SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { onViewerCacheClear } from "@/lib/viewerCache";
import { artworkBucketURL, artworkSlotURL } from "../lib/artwork";
import { PosterGlyph } from "./PosterGlyph";
import "./AirCalendar.css";

interface CalendarCacheEntry {
  identityKey: string;
  from: string;
  to: string;
  items: SourceItem[];
}

const CALENDAR_CACHE_MAX_ENTRIES = 24;
const CALENDAR_PREFETCH_DELAY_MS = 150;
const CALENDAR_FETCH_LIMIT = 500;
const calendarCache = new Map<string, CalendarCacheEntry>();

export function clearCalendarCache(): void {
  calendarCache.clear();
}

onViewerCacheClear(clearCalendarCache);

function findCachedCalendarWindow(
  identityKey: string,
  from: string,
  to: string,
): SourceItem[] | null {
  const exactKey = `${identityKey}\0${from}..${to}`;
  const exact = calendarCache.get(exactKey);
  if (exact) return exact.items;
  for (const entry of calendarCache.values()) {
    if (
      entry.identityKey === identityKey &&
      entry.from <= from &&
      entry.to >= to &&
      entry.items.length < CALENDAR_FETCH_LIMIT
    ) {
      return entry.items;
    }
  }
  return null;
}

function writeCalendarCache(
  identityKey: string,
  from: string,
  to: string,
  items: SourceItem[],
): void {
  const key = `${identityKey}\0${from}..${to}`;
  calendarCache.delete(key);
  calendarCache.set(key, { identityKey, from, to, items });
  while (calendarCache.size > CALENDAR_CACHE_MAX_ENTRIES) {
    const oldest = calendarCache.keys().next().value;
    if (oldest === undefined) break;
    calendarCache.delete(oldest);
  }
}

export type CalendarViewMode = "agenda" | "horizontal" | "week" | "month";
export type CalendarStatusFilter = "all" | "coming-soon" | "aired" | "unwatched";
export type CalendarEntryStatus = "aired" | "today" | "upcoming" | "expected";

export type CalendarArtworkSlot = "poster" | "square" | "thumb";
export type CalendarCardStyle = "episode" | "release" | "event";

export interface CalendarEntry {
  key: string;
  dateKey: string;
  status: CalendarEntryStatus;
  watched: boolean;
  showTitle: string;
  episodeTitle: string;
  poster: string;
  artworkSlot: CalendarArtworkSlot;
  cardStyle: CalendarCardStyle;
  expectedLabel?: string;
  playable: boolean;
  openHref: string;
  playHref?: string;
  item: SourceItem;
}

const WEEKDAY_NAMES = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"] as const;

export function toUTCDateKey(d: Date): string {
  const y = d.getUTCFullYear();
  const m = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

export function parseUTCDateKey(key: string): Date {
  const [y, m, d] = key.split("-").map(Number);
  return new Date(Date.UTC(y || 1970, (m || 1) - 1, d || 1));
}

function addDaysUTC(d: Date, days: number): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate() + days));
}

function startOfMonthUTC(d: Date): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1));
}

function endOfMonthUTC(d: Date): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 0));
}

function startOfWeekUTC(d: Date): Date {
  return addDaysUTC(d, -d.getUTCDay());
}

function monthGridRange(d: Date): { from: string; to: string; days: Date[] } {
  const mStart = startOfMonthUTC(d);
  const mEnd = endOfMonthUTC(d);
  const gridStart = startOfWeekUTC(mStart);
  const gridEnd = addDaysUTC(startOfWeekUTC(mEnd), 6);
  const days: Date[] = [];
  for (let day = gridStart; day <= gridEnd; day = addDaysUTC(day, 1)) {
    days.push(day);
  }
  return {
    from: toUTCDateKey(gridStart),
    to: toUTCDateKey(gridEnd),
    days,
  };
}

function normalizeArtworkSlot(
  slot: string | undefined,
  mediaClass: string | undefined,
): CalendarArtworkSlot {
  if (slot === "square" || slot === "thumb" || slot === "poster") {
    return slot;
  }
  return mediaClass === "audio" ? "square" : "poster";
}

function normalizeCardStyle(style: string | undefined): CalendarCardStyle {
  if (style === "release" || style === "event" || style === "episode") {
    return style;
  }
  return "episode";
}

function posterClassName(slot: CalendarArtworkSlot, baseClass = "bf-cal-poster"): string {
  if (slot === "square") return `${baseClass} is-square`;
  if (slot === "thumb") return `${baseClass} is-thumb`;
  return baseClass;
}

/**
 * Parses `"YYYY-MM-DD|aired|upcoming|expected"` (or plain `"Jan 2, 2006"`) from
 * `SourceItem.subtitle` into a typed calendar entry.
 */
export function parseCalendarEntry(
  item: SourceItem,
  locale: string,
  todayKey: string,
  library?: LibrarySummary,
): CalendarEntry | null {
  const raw = displayString(item.subtitle, locale).trim();
  if (!raw) return null;

  let dateKey = "";
  let rawStatus = "";
  if (raw.includes("|")) {
    const [d, s] = raw.split("|", 2);
    if (/^\d{4}-\d{2}-\d{2}$/.test(d)) {
      dateKey = d;
      rawStatus = (s ?? "").trim();
    }
  } else if (/^\d{4}-\d{2}-\d{2}$/.test(raw)) {
    dateKey = raw;
  } else {
    const parsed = Date.parse(`${raw} UTC`);
    if (!Number.isNaN(parsed)) {
      dateKey = toUTCDateKey(new Date(parsed));
    }
  }
  if (!dateKey) return null;

  let status: CalendarEntryStatus;
  if (rawStatus === "expected") {
    status = "expected";
  } else if (rawStatus === "upcoming" || dateKey > todayKey) {
    status = "upcoming";
  } else if (dateKey === todayKey) {
    status = "today";
  } else {
    status = "aired";
  }

  const cal = library?.calendar;
  const artworkSlot = normalizeArtworkSlot(cal?.artworkSlot, item.mediaClass);
  const cardStyle = normalizeCardStyle(cal?.cardStyle);
  const groupByContainer = cal?.groupByContainer !== false;
  const expectedLabelRaw = cal?.expectedLabel
    ? displayString(cal.expectedLabel, locale).trim()
    : "";

  const isMedia = item.kind === "media";
  const watched = isMedia
    ? Boolean(item.engagement?.completed)
    : Boolean(
        item.engagement &&
          (item.engagement.totalCount ?? 0) > 0 &&
          (item.engagement.remainingCount ?? 0) === 0,
      );
  const hasContainer = groupByContainer && Boolean(item.container?.title?.trim());
  const showTitle = hasContainer ? (item.container?.title.trim() ?? item.title) : item.title;
  const episodeTitle = hasContainer ? item.title : "";
  const poster =
    artworkSlot === "thumb"
      ? artworkSlotURL(item, "thumb") ||
        item.container?.artwork?.poster ||
        artworkSlotURL(item, "poster")
      : artworkSlot === "square"
        ? artworkSlotURL(item, "square") ||
          item.container?.artwork?.poster ||
          artworkSlotURL(item, "poster") ||
          artworkSlotURL(item, "thumb")
        : item.container?.artwork?.poster ||
          artworkSlotURL(item, "poster") ||
          artworkSlotURL(item, "thumb");
  const playable = isMedia && (status === "aired" || status === "today") && !item.locked;
  const openHref =
    groupByContainer && item.container?.id
      ? `/entity/${encodeURIComponent(item.container.id)}`
      : isMedia
        ? `/media/${encodeURIComponent(item.id)}`
        : `/entity/${encodeURIComponent(item.id)}`;
  const playHref = playable ? `/watch/${encodeURIComponent(item.id)}` : undefined;

  return {
    key: `${item.kind}:${item.id}:${dateKey}:${status}`,
    dateKey,
    status,
    watched,
    showTitle,
    episodeTitle,
    poster,
    artworkSlot,
    cardStyle,
    expectedLabel: expectedLabelRaw || undefined,
    playable,
    openHref,
    playHref,
    item,
  };
}

export function selectableCalendarLibraries(
  libraries: readonly LibrarySummary[],
): readonly LibrarySummary[] {
  const hasMetadata = libraries.some((lib) => lib.calendar !== undefined);
  return hasMetadata ? libraries.filter((lib) => lib.calendar?.enabled) : libraries;
}

export function defaultCalendarLibraryID(
  libraries: readonly LibrarySummary[],
  locale: string,
): string {
  const hasMetadata = libraries.some((lib) => lib.calendar !== undefined);
  const selectable = selectableCalendarLibraries(libraries);
  if (hasMetadata) {
    const preferred = selectable.filter((lib) => lib.calendar?.defaultSelected);
    if (preferred.length === 0) return "";
    if (preferred.length === 1) return preferred[0].id;
    const tv = preferred.find(
      (lib) =>
        lib.id === "library-tv" ||
        lib.icon === "tv" ||
        /\btv\b/i.test(displayString(lib.title, locale)),
    );
    return tv?.id ?? preferred[0].id;
  }
  const tv = selectable.find(
    (lib) =>
      lib.id === "library-tv" ||
      lib.icon === "tv" ||
      /\btv\b/i.test(displayString(lib.title, locale)),
  );
  return tv?.id ?? "";
}

function formatMonthYear(d: Date, locale: string): string {
  return new Intl.DateTimeFormat(locale || "en", {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  }).format(d);
}

function formatWeekRange(start: Date, locale: string): string {
  const end = addDaysUTC(start, 6);
  const fmt = new Intl.DateTimeFormat(locale || "en", {
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  });
  return `${fmt.format(start)} – ${fmt.format(end)}, ${end.getUTCFullYear()}`;
}

function formatFullDay(dateKey: string, locale: string): string {
  return new Intl.DateTimeFormat(locale || "en", {
    weekday: "long",
    month: "long",
    day: "numeric",
    year: "numeric",
    timeZone: "UTC",
  }).format(parseUTCDateKey(dateKey));
}

function formatShortDay(dateKey: string, locale: string): string {
  return new Intl.DateTimeFormat(locale || "en", {
    weekday: "short",
    month: "short",
    day: "numeric",
    timeZone: "UTC",
  }).format(parseUTCDateKey(dateKey));
}

export interface AirCalendarProps {
  /** Pre-supplied items (for Storybook / tests). When omitted, fetches `kind: "calendar"` live. */
  items?: readonly SourceItem[];
  /** Initial library ID filter. Defaults to TV library when present, else All Libraries. */
  defaultLibraryID?: string;
  /** Override manifest libraries (used in Storybook / tests). */
  libraries?: readonly LibrarySummary[];
  initialView?: CalendarViewMode;
  initialStatus?: CalendarStatusFilter;
  /** Deterministic "today" override for Storybook / tests. */
  today?: Date;
}

export function AirCalendar({
  items: providedItems,
  defaultLibraryID,
  libraries: providedLibraries,
  initialView = "agenda",
  initialStatus = "all",
  today: providedToday,
}: AirCalendarProps) {
  const t = useT();
  const locale = useDisplayLocale();
  const { session, manifest, revealed } = useSession();
  const allLibraries = providedLibraries ?? manifest?.libraries ?? [];
  const libraries = useMemo(() => selectableCalendarLibraries(allLibraries), [allLibraries]);
  const libraryByID = useMemo(
    () => new Map(allLibraries.map((lib) => [lib.id, lib])),
    [allLibraries],
  );
  const waitingForManifest =
    providedItems === undefined && providedLibraries === undefined && !manifest;

  const todayDate = useMemo(() => {
    const base = providedToday ?? new Date();
    return new Date(Date.UTC(base.getUTCFullYear(), base.getUTCMonth(), base.getUTCDate()));
  }, [providedToday]);
  const todayKey = useMemo(() => toUTCDateKey(todayDate), [todayDate]);
  const yesterdayKey = useMemo(() => toUTCDateKey(addDaysUTC(todayDate, -1)), [todayDate]);
  const tomorrowKey = useMemo(() => toUTCDateKey(addDaysUTC(todayDate, 1)), [todayDate]);

  const [view, setView] = useState<CalendarViewMode>(initialView);
  const [scrollTrigger, setScrollTrigger] = useState(0);
  const stripRef = useRef<HTMLDivElement | null>(null);
  const anchorColRef = useRef<HTMLElement | null>(null);
  const [statusFilter, setStatusFilter] = useState<CalendarStatusFilter>(initialStatus);
  const [search, setSearch] = useState("");
  const [selectedLibraryID, setSelectedLibraryID] = useState<string | null>(() =>
    defaultLibraryID !== undefined
      ? defaultLibraryID
      : providedLibraries !== undefined
        ? defaultCalendarLibraryID(providedLibraries, locale)
        : manifest
          ? defaultCalendarLibraryID(manifest.libraries, locale)
          : null,
  );
  const libraryID =
    selectedLibraryID ?? defaultLibraryID ?? defaultCalendarLibraryID(libraries, locale);

  const [cursor, setCursor] = useState<Date>(() => todayDate);
  const [selectedDay, setSelectedDay] = useState<string>(todayKey);
  const [attempt, setAttempt] = useState(0);

  const [fetched, setFetched] = useState<{
    items: SourceItem[];
    loading: boolean;
    failed: boolean;
    hasLoaded: boolean;
  }>({ items: [], loading: false, failed: false, hasLoaded: false });

  // Active grid window bounds
  const { rangeFrom, rangeTo, monthGridDays, weekDays, stripDays } = useMemo(() => {
    if (view === "month") {
      const grid = monthGridRange(cursor);
      return {
        rangeFrom: grid.from,
        rangeTo: grid.to,
        monthGridDays: grid.days,
        weekDays: [] as Date[],
        stripDays: [] as Date[],
      };
    }
    if (view === "week") {
      const wStart = startOfWeekUTC(cursor);
      const days = Array.from({ length: 7 }, (_, i) => addDaysUTC(wStart, i));
      return {
        rangeFrom: toUTCDateKey(days[0]),
        rangeTo: toUTCDateKey(days[6]),
        monthGridDays: [] as Date[],
        weekDays: days,
        stripDays: [] as Date[],
      };
    }
    // Agenda & Horizontal span cursor - 21d .. cursor + 35d
    const aFrom = addDaysUTC(cursor, -21);
    const aTo = addDaysUTC(cursor, 35);
    return {
      rangeFrom: toUTCDateKey(aFrom),
      rangeTo: toUTCDateKey(aTo),
      monthGridDays: [] as Date[],
      weekDays: [] as Date[],
      stripDays:
        view === "horizontal"
          ? Array.from({ length: 57 }, (_, i) => addDaysUTC(aFrom, i))
          : ([] as Date[]),
    };
  }, [view, cursor]);
  const anchorDateKey = useMemo(() => toUTCDateKey(addDaysUTC(cursor, -1)), [cursor]);

  const profileID = session?.profileID || manifest?.profileID;
  const identity = profileID ? `${profileID}:${revealed ? "1" : "0"}` : "anon";
  const cacheScope = `${identity}:${libraryID}`;

  const cachedItems =
    providedItems === undefined && !waitingForManifest
      ? findCachedCalendarWindow(cacheScope, rangeFrom, rangeTo)
      : null;

  useEffect(() => {
    if (providedItems !== undefined || waitingForManifest) return;
    if (cachedItems !== null) {
      setFetched((prev) =>
        prev.loading || prev.failed || !prev.hasLoaded
          ? { items: cachedItems, loading: false, failed: false, hasLoaded: true }
          : prev,
      );
      return;
    }
    const controller = new AbortController();
    setFetched((prev) => ({ ...prev, loading: true, failed: false }));
    fetchSourceItems(
      {
        kind: "calendar",
        value: `${rangeFrom}..${rangeTo}`,
        libraryID: libraryID || "",
        entityID: "",
        fieldFilters: null,
        limit: CALENDAR_FETCH_LIMIT,
        offset: 0,
      },
      controller.signal,
    )
      .then((res) => {
        if (!controller.signal.aborted) {
          writeCalendarCache(cacheScope, rangeFrom, rangeTo, res);
          setFetched({ items: res, loading: false, failed: false, hasLoaded: true });
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setFetched((prev) => ({ ...prev, loading: false, failed: true }));
        }
      });
    return () => controller.abort();
  }, [
    providedItems,
    waitingForManifest,
    cachedItems,
    cacheScope,
    rangeFrom,
    rangeTo,
    libraryID,
    attempt,
  ]);

  const rawItems = providedItems ?? cachedItems ?? fetched.items;
  const loading =
    providedItems === undefined &&
    (waitingForManifest || (cachedItems === null && fetched.loading));
  const failed =
    providedItems === undefined && !waitingForManifest && cachedItems === null && fetched.failed;
  const hasLoaded = providedItems !== undefined || cachedItems !== null || fetched.hasLoaded;

  // Silently prefetch immediately adjacent months after the active Month settles.
  useEffect(() => {
    if (
      providedItems !== undefined ||
      waitingForManifest ||
      view !== "month" ||
      loading ||
      failed ||
      !hasLoaded
    ) {
      return;
    }
    const prevCursor = new Date(Date.UTC(cursor.getUTCFullYear(), cursor.getUTCMonth() - 1, 1));
    const nextCursor = new Date(Date.UTC(cursor.getUTCFullYear(), cursor.getUTCMonth() + 1, 1));
    const windows = [monthGridRange(prevCursor), monthGridRange(nextCursor)];
    const missing = windows.filter(
      (w) => findCachedCalendarWindow(cacheScope, w.from, w.to) === null,
    );
    if (missing.length === 0) return;

    const controller = new AbortController();
    const timer = setTimeout(() => {
      for (const w of missing) {
        if (controller.signal.aborted) break;
        if (findCachedCalendarWindow(cacheScope, w.from, w.to) !== null) continue;
        fetchSourceItems(
          {
            kind: "calendar",
            value: `${w.from}..${w.to}`,
            libraryID: libraryID || "",
            entityID: "",
            fieldFilters: null,
            limit: CALENDAR_FETCH_LIMIT,
            offset: 0,
          },
          controller.signal,
        )
          .then((res) => {
            if (!controller.signal.aborted) {
              writeCalendarCache(cacheScope, w.from, w.to, res);
            }
          })
          .catch(() => {
            // Silent background prefetch
          });
      }
    }, CALENDAR_PREFETCH_DELAY_MS);

    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [
    providedItems,
    waitingForManifest,
    view,
    loading,
    failed,
    hasLoaded,
    cursor,
    cacheScope,
    libraryID,
  ]);

  const allEntries = useMemo(() => {
    const out: CalendarEntry[] = [];
    for (const item of rawItems) {
      if (
        providedItems !== undefined &&
        libraryID &&
        item.libraryID &&
        item.libraryID !== libraryID
      ) {
        continue;
      }
      const lib = item.libraryID ? libraryByID.get(item.libraryID) : undefined;
      const parsed = parseCalendarEntry(item, locale, todayKey, lib);
      if (parsed) out.push(parsed);
    }
    return out;
  }, [rawItems, providedItems, libraryID, libraryByID, locale, todayKey]);

  const stats = useMemo(() => {
    let todayCount = 0;
    let comingSoonCount = 0;
    let airedCount = 0;
    let unwatchedCount = 0;
    for (const entry of allEntries) {
      if (entry.dateKey < rangeFrom || entry.dateKey > rangeTo) continue;
      if (entry.status === "today") todayCount++;
      if (entry.status === "upcoming" || entry.status === "expected" || entry.status === "today") {
        comingSoonCount++;
      }
      if (entry.status === "aired" || entry.status === "today") {
        airedCount++;
        if (!entry.watched) unwatchedCount++;
      }
    }
    return { todayCount, comingSoonCount, airedCount, unwatchedCount };
  }, [allEntries, rangeFrom, rangeTo]);

  const filteredEntries = useMemo(() => {
    const q = search.trim().toLowerCase();
    return allEntries.filter((entry) => {
      if (entry.dateKey < rangeFrom || entry.dateKey > rangeTo) return false;
      if (statusFilter === "coming-soon") {
        if (
          entry.status !== "upcoming" &&
          entry.status !== "expected" &&
          entry.status !== "today"
        ) {
          return false;
        }
      } else if (statusFilter === "aired") {
        if (entry.status !== "aired" && entry.status !== "today") return false;
      } else if (statusFilter === "unwatched") {
        if ((entry.status !== "aired" && entry.status !== "today") || entry.watched) return false;
      }
      if (q) {
        const hay = `${entry.showTitle} ${entry.episodeTitle}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [allEntries, rangeFrom, rangeTo, statusFilter, search]);

  const byDay = useMemo(() => {
    const map = new Map<string, CalendarEntry[]>();
    for (const entry of filteredEntries) {
      const list = map.get(entry.dateKey);
      if (list) list.push(entry);
      else map.set(entry.dateKey, [entry]);
    }
    return map;
  }, [filteredEntries]);

  const agendaDays = useMemo(() => {
    const keys = [...byDay.keys()].sort();
    // Place today and upcoming near top if viewing default range? Keep chronological ASC as specified.
    return keys.map((key) => ({
      dateKey: key,
      entries: byDay.get(key) ?? [],
    }));
  }, [byDay]);

  const stepPeriod = useCallback(
    (dir: -1 | 1) => {
      setCursor((prev) => {
        if (view === "month") {
          return new Date(Date.UTC(prev.getUTCFullYear(), prev.getUTCMonth() + dir, 1));
        }
        return addDaysUTC(prev, dir * 7);
      });
    },
    [view],
  );

  const goToday = useCallback(() => {
    setCursor(todayDate);
    setSelectedDay(todayKey);
    setScrollTrigger((n) => n + 1);
  }, [todayDate, todayKey]);

  useLayoutEffect(() => {
    if (view !== "horizontal" || !hasLoaded || failed) return;
    const container = stripRef.current;
    const anchorEl = anchorColRef.current;
    if (!container || !anchorEl) return;
    const style = window.getComputedStyle(container);
    const padLeft = Number.parseFloat(style.paddingLeft) || 0;
    container.scrollLeft = Math.max(0, anchorEl.offsetLeft - padLeft);
  }, [view, hasLoaded, failed, anchorDateKey, scrollTrigger]);

  const scrollStrip = useCallback((dir: -1 | 1) => {
    const container = stripRef.current;
    if (!container) return;
    const step = Math.max(260, Math.round((container.clientWidth || 640) * 0.75));
    if (typeof container.scrollBy === "function") {
      container.scrollBy({ left: dir * step, behavior: "smooth" });
    } else {
      container.scrollLeft = Math.max(0, container.scrollLeft + dir * step);
    }
  }, []);

  const periodLabel =
    view === "month"
      ? formatMonthYear(cursor, locale)
      : view === "week"
        ? formatWeekRange(startOfWeekUTC(cursor), locale)
        : formatMonthYear(cursor, locale);

  const selectedEntries = byDay.get(selectedDay) ?? [];
  const showInspector = view !== "agenda";

  function statusBadge(entry: CalendarEntry): { label: string; tone: string } {
    switch (entry.status) {
      case "today":
        return { label: t("calendarBadgeToday"), tone: "accent" };
      case "upcoming":
        return { label: t("calendarBadgeUpcoming"), tone: "remote" };
      case "expected":
        return { label: entry.expectedLabel ?? t("calendarBadgeExpected"), tone: "warning" };
      default:
        return { label: t("calendarBadgeAired"), tone: "neutral" };
    }
  }

  function agendaDayContext(dateKey: string): string {
    if (dateKey === todayKey) return t("calendarBadgeToday");
    if (dateKey === tomorrowKey) return t("calendarTomorrow");
    if (dateKey > todayKey) return t("calendarBadgeUpcoming");
    return t("calendarEarlier");
  }

  function renderEntryCard(entry: CalendarEntry) {
    const badge = statusBadge(entry);
    const showWatchState =
      entry.cardStyle !== "event" && (entry.status === "aired" || entry.status === "today");
    return (
      <article
        key={entry.key}
        className="bf-cal-entry"
        data-artwork-slot={entry.artworkSlot}
        data-card-style={entry.cardStyle}
      >
        <div className={posterClassName(entry.artworkSlot)}>
          {entry.poster ? (
            <img
              src={artworkBucketURL(entry.poster, "w320")}
              alt=""
              loading="lazy"
              decoding="async"
            />
          ) : (
            <PosterGlyph mediaClass={entry.item.mediaClass} icon={entry.item.placeholderIcon} />
          )}
        </div>
        <div className="bf-cal-entry-body">
          <div className="bf-cal-entry-title" title={entry.showTitle}>
            {entry.showTitle}
          </div>
          {entry.episodeTitle && (
            <div className="bf-cal-entry-sub" title={entry.episodeTitle}>
              {entry.episodeTitle}
            </div>
          )}
          <div className="bf-cal-badges">
            <span className="bf-cal-badge" data-tone={badge.tone}>
              {entry.status === "expected" && <Sparkles className="size-3" aria-hidden />}
              {badge.label}
            </span>
            {showWatchState && (
              <span className="bf-cal-badge" data-tone={entry.watched ? "neutral" : "direct"}>
                {entry.watched && <Check className="size-3" aria-hidden />}
                {entry.watched ? t("calendarBadgeWatched") : t("calendarBadgeUnwatched")}
              </span>
            )}
            {entry.item.summary && <span className="bf-cal-badge">{entry.item.summary}</span>}
          </div>
          <div className="bf-cal-entry-actions">
            {entry.playHref && (
              <Link
                to={entry.playHref}
                className="inline-flex items-center gap-1 rounded-md bg-[var(--action-fill)] px-2.5 py-1 text-xs font-medium text-[var(--action-ink)] no-underline transition-opacity hover:opacity-90"
              >
                <Play className="size-3 fill-current" aria-hidden />
                {t("calendarPlayEpisode")}
              </Link>
            )}
            <Link
              to={entry.openHref}
              className="inline-flex items-center gap-1 rounded-md border border-[var(--border-control-quiet)] bg-[var(--control-bg)] px-2.5 py-1 text-xs font-medium text-[var(--text-primary)] no-underline transition-colors hover:bg-[var(--control-bg-hover)]"
            >
              <ExternalLink className="size-3" aria-hidden />
              {entry.cardStyle === "episode" && entry.item.container
                ? t("calendarOpenShow")
                : t("calendarOpenDetails")}
            </Link>
          </div>
        </div>
      </article>
    );
  }

  return (
    <div className="bf-cal-root">
      {/* Toolbar */}
      <div className="bf-cal-toolbar">
        <div className="bf-cal-nav-group">
          <Button
            type="button"
            variant="outline"
            size="icon-sm"
            aria-label={t("calendarPrev")}
            onClick={() => stepPeriod(-1)}
          >
            <ChevronLeft className="size-4" aria-hidden />
          </Button>
          <Button type="button" variant="outline" size="sm" onClick={goToday}>
            {t("calendarToday")}
          </Button>
          <Button
            type="button"
            variant="outline"
            size="icon-sm"
            aria-label={t("calendarNext")}
            onClick={() => stepPeriod(1)}
          >
            <ChevronRight className="size-4" aria-hidden />
          </Button>
          <h2 className="bf-cal-period">{periodLabel}</h2>
          {loading && hasLoaded && (
            <span className="bf-cal-loading-pill" role="status" aria-label={t("loading")}>
              <Loader2 className="size-3.5 animate-spin" aria-hidden />
            </span>
          )}
        </div>

        <div className="bf-cal-controls">
          <div className="bf-cal-segmented" role="tablist" aria-label="Calendar view">
            {(
              [
                { id: "agenda", label: t("calendarViewAgenda"), icon: List },
                { id: "horizontal", label: t("calendarViewHorizontal"), icon: Columns3 },
                { id: "week", label: t("calendarViewWeek"), icon: CalendarDays },
                { id: "month", label: t("calendarViewMonth"), icon: CalendarDays },
              ] as const
            ).map((opt) => {
              const Icon = opt.icon;
              return (
                <button
                  key={opt.id}
                  type="button"
                  role="tab"
                  aria-selected={view === opt.id}
                  className="bf-cal-seg-btn"
                  onClick={() => {
                    setView(opt.id);
                    if (opt.id === "horizontal") {
                      setScrollTrigger((n) => n + 1);
                    }
                  }}
                >
                  <Icon className="size-3.5" aria-hidden />
                  {opt.label}
                </button>
              );
            })}
          </div>

          {libraries.length > 0 && (
            <NativeSelect
              aria-label={t("homeShelfLibraries")}
              size="sm"
              value={libraryID}
              onChange={(e) => setSelectedLibraryID(e.target.value)}
            >
              <option value="">{t("calendarAllLibraries")}</option>
              {libraries.map((lib) => (
                <option key={lib.id} value={lib.id}>
                  {displayString(lib.title, locale)}
                </option>
              ))}
            </NativeSelect>
          )}
        </div>
      </div>

      {/* Status filter pills + search */}
      <div className="bf-cal-filter-row">
        <div className="bf-cal-pills" role="group" aria-label="Status filter">
          {(
            [
              { id: "all", label: t("calendarFilterAll") },
              { id: "coming-soon", label: t("calendarFilterComingSoon") },
              { id: "aired", label: t("calendarFilterAired") },
              { id: "unwatched", label: t("calendarFilterUnwatched") },
            ] as const
          ).map((pill) => (
            <button
              key={pill.id}
              type="button"
              className="bf-cal-pill"
              aria-pressed={statusFilter === pill.id}
              onClick={() => setStatusFilter(pill.id)}
            >
              {pill.label}
            </button>
          ))}
        </div>

        <div className="bf-cal-search-wrap">
          <Search
            className="pointer-events-none absolute left-2.5 size-3.5 text-[var(--text-muted)]"
            aria-hidden
          />
          <Input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("calendarSearchPlaceholder")}
            aria-label={t("calendarSearchLabel")}
            className="h-8 pl-8 text-xs"
          />
        </div>
      </div>

      {/* Summary Strip */}
      <div className="bf-cal-stats">
        <button
          type="button"
          className="bf-cal-stat"
          onClick={() => {
            goToday();
            setStatusFilter("all");
          }}
        >
          <span className="bf-cal-dot" data-status="today" />
          <span>{t("calendarStatToday")}</span>
          <span className="bf-cal-stat-count">{stats.todayCount}</span>
        </button>
        <button
          type="button"
          className="bf-cal-stat"
          onClick={() => setStatusFilter((s) => (s === "coming-soon" ? "all" : "coming-soon"))}
        >
          <span className="bf-cal-dot" data-status="upcoming" />
          <span>{t("calendarStatComingSoon")}</span>
          <span className="bf-cal-stat-count">{stats.comingSoonCount}</span>
        </button>
        <button
          type="button"
          className="bf-cal-stat"
          onClick={() => setStatusFilter((s) => (s === "aired" ? "all" : "aired"))}
        >
          <span className="bf-cal-dot" data-status="aired" data-watched="true" />
          <span>{t("calendarStatAired")}</span>
          <span className="bf-cal-stat-count">{stats.airedCount}</span>
        </button>
        <button
          type="button"
          className="bf-cal-stat"
          onClick={() => setStatusFilter((s) => (s === "unwatched" ? "all" : "unwatched"))}
        >
          <span className="bf-cal-dot" data-status="aired" data-watched="false" />
          <span>{t("calendarStatUnwatched")}</span>
          <span className="bf-cal-stat-count">{stats.unwatchedCount}</span>
        </button>
      </div>

      {failed && (
        <div role="alert" className="bf-cal-empty flex flex-col items-center gap-3">
          <p className="m-0">{t("calendarLoadFailed")}</p>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setAttempt((a) => a + 1)}
          >
            {t("calendarRetry")}
          </Button>
        </div>
      )}

      {loading && !hasLoaded && !failed && (
        <div aria-busy="true" className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-3">
          {Array.from({ length: 6 }).map((_, i) => (
            <Skeleton key={i} className="bf-shimmer h-28 w-full rounded-xl" />
          ))}
        </div>
      )}

      {!failed && hasLoaded && (
        <div
          className="bf-cal-workspace"
          data-inspector={showInspector ? "true" : "false"}
          data-layout={view === "horizontal" ? "stacked" : undefined}
          data-loading={loading ? "true" : undefined}
          aria-busy={loading || undefined}
        >
          <div className="min-w-0">
            {view === "month" && (
              <div className="bf-cal-month-wrap" role="grid" aria-label={periodLabel}>
                <div className="bf-cal-weekdays" role="row">
                  {WEEKDAY_NAMES.map((day) => (
                    <div key={day} className="bf-cal-weekday" role="columnheader">
                      {day}
                    </div>
                  ))}
                </div>
                <div className="bf-cal-month-grid">
                  {monthGridDays.map((day) => {
                    const key = toUTCDateKey(day);
                    const outside = day.getUTCMonth() !== cursor.getUTCMonth();
                    const isToday = key === todayKey;
                    const isSelected = key === selectedDay;
                    const dayItems = byDay.get(key) ?? [];
                    const shown = dayItems.slice(0, 3);
                    const overflow = dayItems.length - shown.length;
                    return (
                      <button
                        key={key}
                        type="button"
                        data-date={key}
                        aria-label={`${formatFullDay(key, locale)}${dayItems.length ? `, ${dayItems.length}` : ""}`}
                        aria-pressed={isSelected}
                        className={[
                          "bf-cal-day",
                          outside ? "is-outside" : "",
                          isToday ? "is-today" : "",
                          isSelected ? "is-selected" : "",
                        ]
                          .filter(Boolean)
                          .join(" ")}
                        onClick={() => setSelectedDay(key)}
                      >
                        <div className="bf-cal-day-head">
                          <span className="bf-cal-day-num">{day.getUTCDate()}</span>
                          {dayItems.length > 0 && (
                            <span className="bf-cal-day-count">{dayItems.length}</span>
                          )}
                        </div>
                        <div className="bf-cal-chips">
                          {shown.map((entry) => (
                            <span key={entry.key} className={`bf-cal-chip is-${entry.status}`}>
                              <span
                                className="bf-cal-dot"
                                data-status={entry.status}
                                data-watched={String(entry.watched)}
                              />
                              <span className="bf-cal-chip-label">{entry.showTitle}</span>
                            </span>
                          ))}
                          {overflow > 0 && (
                            <span className="bf-cal-more">
                              {t("calendarMoreCount", { count: overflow })}
                            </span>
                          )}
                        </div>
                      </button>
                    );
                  })}
                </div>
              </div>
            )}

            {view === "week" && (
              <div className="bf-cal-week">
                {weekDays.map((day) => {
                  const key = toUTCDateKey(day);
                  const isToday = key === todayKey;
                  const isSelected = key === selectedDay;
                  const dayItems = byDay.get(key) ?? [];
                  return (
                    <section
                      key={key}
                      data-date={key}
                      className={[
                        "bf-cal-week-col",
                        isToday ? "is-today" : "",
                        isSelected ? "is-selected" : "",
                      ]
                        .filter(Boolean)
                        .join(" ")}
                    >
                      <button
                        type="button"
                        className="bf-cal-week-head cursor-pointer border-0 bg-transparent text-left"
                        onClick={() => setSelectedDay(key)}
                      >
                        <span className="text-xs font-semibold text-[var(--text-primary)]">
                          {formatShortDay(key, locale)}
                        </span>
                        <span className="bf-cal-day-count">{dayItems.length}</span>
                      </button>
                      {dayItems.length === 0 ? (
                        <p className="m-0 py-2 text-xs text-[var(--text-muted)]">
                          {t("calendarEmptyDay")}
                        </p>
                      ) : (
                        <div className="flex flex-col gap-2">
                          {dayItems.map((entry) => {
                            const badge = statusBadge(entry);
                            return (
                              <div key={entry.key} className="bf-cal-week-card">
                                <button
                                  type="button"
                                  className="flex cursor-pointer items-center gap-2 border-0 bg-transparent p-0 text-left"
                                  onClick={() => setSelectedDay(key)}
                                >
                                  <div
                                    className={posterClassName(entry.artworkSlot)}
                                    style={{ width: entry.artworkSlot === "thumb" ? 48 : 34 }}
                                  >
                                    {entry.poster ? (
                                      <img
                                        src={artworkBucketURL(entry.poster, "w320")}
                                        alt=""
                                        loading="lazy"
                                        decoding="async"
                                      />
                                    ) : (
                                      <PosterGlyph
                                        mediaClass={entry.item.mediaClass}
                                        icon={entry.item.placeholderIcon}
                                      />
                                    )}
                                  </div>
                                  <div className="min-w-0 flex-1">
                                    <div className="truncate text-xs font-semibold text-[var(--text-primary)]">
                                      {entry.showTitle}
                                    </div>
                                    {entry.episodeTitle && (
                                      <div className="truncate text-[11px] text-[var(--text-secondary)]">
                                        {entry.episodeTitle}
                                      </div>
                                    )}
                                    <span className="bf-cal-badge mt-1" data-tone={badge.tone}>
                                      {badge.label}
                                    </span>
                                  </div>
                                </button>
                              </div>
                            );
                          })}
                        </div>
                      )}
                    </section>
                  );
                })}
              </div>
            )}

            {view === "horizontal" && (
              <div className="bf-cal-strip-wrap">
                <div className="bf-cal-strip-bar">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => scrollStrip(-1)}
                    aria-label={t("calendarScrollEarlier")}
                  >
                    <ChevronLeft className="size-3.5" aria-hidden />
                    {t("calendarScrollEarlier")}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    onClick={() => scrollStrip(1)}
                    aria-label={t("calendarScrollLater")}
                  >
                    {t("calendarScrollLater")}
                    <ChevronRight className="size-3.5" aria-hidden />
                  </Button>
                </div>
                <div
                  ref={stripRef}
                  className="bf-cal-strip"
                  role="region"
                  aria-label={t("calendarViewHorizontal")}
                >
                  {stripDays.map((day) => {
                    const key = toUTCDateKey(day);
                    const isToday = key === todayKey;
                    const isYesterday = key === yesterdayKey;
                    const isTomorrow = key === tomorrowKey;
                    const isSelected = key === selectedDay;
                    const dayItems = byDay.get(key) ?? [];
                    const density =
                      dayItems.length >= 3
                        ? "compact"
                        : dayItems.length > 0
                          ? "featured"
                          : undefined;
                    const relLabel = isToday
                      ? t("calendarBadgeToday")
                      : isYesterday
                        ? t("calendarYesterday")
                        : isTomorrow
                          ? t("calendarTomorrow")
                          : null;
                    return (
                      <section
                        key={key}
                        ref={key === anchorDateKey ? anchorColRef : undefined}
                        data-date={key}
                        data-anchor={isYesterday ? "yesterday" : undefined}
                        data-density={density}
                        className={[
                          "bf-cal-strip-col",
                          isToday ? "is-today" : "",
                          isYesterday ? "is-yesterday" : "",
                          isSelected ? "is-selected" : "",
                          dayItems.length === 0 ? "is-empty" : "",
                        ]
                          .filter(Boolean)
                          .join(" ")}
                      >
                        <button
                          type="button"
                          className="bf-cal-strip-head"
                          aria-pressed={isSelected}
                          onClick={() => setSelectedDay(key)}
                        >
                          <span className="bf-cal-strip-head-title">
                            <span className="bf-cal-strip-date">{formatShortDay(key, locale)}</span>
                            {relLabel && (
                              <>
                                <span className="bf-cal-strip-sep" aria-hidden>
                                  ·
                                </span>
                                <span
                                  className="bf-cal-strip-rel"
                                  data-tone={isToday ? "accent" : undefined}
                                >
                                  {relLabel}
                                </span>
                              </>
                            )}
                          </span>
                          <span className="bf-cal-strip-count">{dayItems.length}</span>
                        </button>
                        {dayItems.length === 0 ? (
                          <p className="m-0 py-3 text-[11px] leading-snug text-[var(--text-muted)]">
                            {t("calendarEmptyDay")}
                          </p>
                        ) : (
                          <div className="bf-cal-strip-cards">
                            {dayItems.map((entry) => {
                              const badge = statusBadge(entry);
                              const showWatchState =
                                entry.cardStyle !== "event" &&
                                (entry.status === "aired" || entry.status === "today");
                              return (
                                <article
                                  key={entry.key}
                                  className="bf-cal-strip-card"
                                  data-artwork-slot={entry.artworkSlot}
                                  data-card-style={entry.cardStyle}
                                >
                                  <Link
                                    to={entry.openHref}
                                    className="bf-cal-strip-link"
                                    onClick={() => setSelectedDay(key)}
                                  >
                                    <div
                                      className={posterClassName(
                                        entry.artworkSlot,
                                        "bf-cal-poster bf-cal-strip-poster",
                                      )}
                                    >
                                      {entry.poster ? (
                                        <img
                                          src={artworkBucketURL(entry.poster, "w320")}
                                          alt=""
                                          loading="lazy"
                                          decoding="async"
                                        />
                                      ) : (
                                        <PosterGlyph
                                          mediaClass={entry.item.mediaClass}
                                          icon={entry.item.placeholderIcon}
                                        />
                                      )}
                                    </div>
                                    <div className="bf-cal-strip-body">
                                      <div className="bf-cal-strip-title" title={entry.showTitle}>
                                        {entry.showTitle}
                                      </div>
                                      {entry.episodeTitle && (
                                        <div
                                          className="bf-cal-strip-sub"
                                          title={entry.episodeTitle}
                                        >
                                          {entry.episodeTitle}
                                        </div>
                                      )}
                                      <div className="bf-cal-strip-meta">
                                        <span className="bf-cal-strip-tag" data-tone={badge.tone}>
                                          <span
                                            className="bf-cal-dot"
                                            data-status={entry.status}
                                            data-watched={String(entry.watched)}
                                          />
                                          {badge.label}
                                        </span>
                                        {showWatchState && (
                                          <span
                                            className="bf-cal-strip-watch"
                                            data-watched={String(entry.watched)}
                                          >
                                            {entry.watched && (
                                              <Check className="size-2.5" aria-hidden />
                                            )}
                                            {entry.watched
                                              ? t("calendarBadgeWatched")
                                              : t("calendarBadgeUnwatched")}
                                          </span>
                                        )}
                                      </div>
                                    </div>
                                  </Link>
                                  {entry.playHref && (
                                    <Link
                                      to={entry.playHref}
                                      className="bf-cal-strip-play"
                                      aria-label={`${t("calendarPlayEpisode")} ${entry.showTitle}${entry.episodeTitle ? ` — ${entry.episodeTitle}` : ""}`}
                                      title={t("calendarPlayEpisode")}
                                      onClick={() => setSelectedDay(key)}
                                    >
                                      <Play className="size-3.5 fill-current" aria-hidden />
                                    </Link>
                                  )}
                                </article>
                              );
                            })}
                          </div>
                        )}
                      </section>
                    );
                  })}
                </div>
              </div>
            )}

            {view === "agenda" &&
              (agendaDays.length === 0 ? (
                <div className="bf-cal-empty">{t("calendarEmptyRange")}</div>
              ) : (
                <div className="bf-cal-agenda">
                  {agendaDays.map((group) => (
                    <section key={group.dateKey} className="bf-cal-agenda-group">
                      <header
                        className={
                          group.dateKey === todayKey
                            ? "bf-cal-agenda-head is-today"
                            : "bf-cal-agenda-head"
                        }
                      >
                        <span>{formatFullDay(group.dateKey, locale)}</span>
                        <span
                          className="bf-cal-badge"
                          data-tone={group.dateKey === todayKey ? "accent" : "neutral"}
                        >
                          {agendaDayContext(group.dateKey)}
                        </span>
                      </header>
                      <div className="bf-cal-agenda-list">
                        {group.entries.map((entry) => renderEntryCard(entry))}
                      </div>
                    </section>
                  ))}
                </div>
              ))}
          </div>

          {showInspector && (
            <aside
              className="bf-cal-inspector"
              aria-label={t("calendarDayDetails", { date: formatFullDay(selectedDay, locale) })}
            >
              <div className="bf-cal-inspector-head">
                <div>
                  <h3 className="m-0 text-sm font-semibold text-[var(--text-primary)]">
                    {formatFullDay(selectedDay, locale)}
                  </h3>
                  <p className="m-0 mt-0.5 text-xs text-[var(--text-muted)]">
                    {selectedDay === todayKey
                      ? t("calendarBadgeToday")
                      : selectedDay > todayKey
                        ? t("calendarBadgeUpcoming")
                        : t("calendarBadgeAired")}
                  </p>
                </div>
                {selectedDay === todayKey && (
                  <span className="bf-cal-badge" data-tone="accent">
                    {t("calendarBadgeToday")}
                  </span>
                )}
              </div>
              {selectedEntries.length === 0 ? (
                <p className="m-0 py-6 text-center text-xs text-[var(--text-muted)]">
                  {t("calendarEmptyDay")}
                </p>
              ) : (
                <div className="bf-cal-inspector-list">
                  {selectedEntries.map((entry) => renderEntryCard(entry))}
                </div>
              )}
            </aside>
          )}
        </div>
      )}
    </div>
  );
}
