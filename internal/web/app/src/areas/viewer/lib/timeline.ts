import { useSession } from "@/lib/session";
import type { LibraryItemsDate } from "./libraryBrowse";

/**
 * The Sortable date Media field each plugin's Timeline orders by (CORE-2985).
 * The plugin vocabulary has no timeline declaration yet, so the web names the
 * field the way the songbook names the karaoke artist field; core checks the
 * plugin declares it a Sortable date and refuses the sort otherwise.
 */
const TIMELINE_FIELDS: Record<string, string> = { photos: "capture-date" };

/** The date field a Library's Timeline orders by, or "" when it has none. */
export function timelineField(
  manifest: { libraries?: { id: string; pluginID: string | null }[] | null } | null | undefined,
  libraryID: string,
): string {
  const library = (manifest?.libraries ?? []).find((entry) => entry.id === libraryID);
  return (library?.pluginID && TIMELINE_FIELDS[library.pluginID]) || "";
}

/** {@link timelineField} for the signed-in manifest. */
export function useTimelineField(libraryID: string): string {
  return timelineField(useSession().manifest, libraryID);
}

/** The UTC instant a month key ("2019-06") opens at, or NaN for another shape. */
function monthStart(key: string): number {
  const match = /^(\d{4})-(\d{2})$/.exec(key);
  return match ? Date.UTC(Number(match[1]), Number(match[2]) - 1, 1) : Number.NaN;
}

/** A month key's year ("2019"). */
export function timelineYear(key: string): string {
  return key.slice(0, 4);
}

/**
 * A month key as the viewer reads it ("June 2019"). Buckets are UTC calendar
 * months on the server, so the label is formatted in UTC too: a local zone
 * west of UTC would otherwise name the month before.
 */
export function timelineMonthLabel(key: string, locale: string): string {
  const at = monthStart(key);
  if (Number.isNaN(at)) return key;
  return new Intl.DateTimeFormat(locale, {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  }).format(at);
}

/** One year of a timeline: where its first month sits and how many items it holds. */
export interface TimelineYear {
  year: string;
  /** Index of the year's first month in the dates, in browse order. */
  first: number;
  offset: number;
  count: number;
}

/** Groups the months, in browse order, into years in the same order. */
export function timelineYears(dates: readonly LibraryItemsDate[]): TimelineYear[] {
  const years: TimelineYear[] = [];
  dates.forEach((date, index) => {
    const year = timelineYear(date.key);
    const last = years[years.length - 1];
    if (last?.year === year) last.count += date.count;
    else years.push({ year, first: index, offset: date.offset, count: date.count });
  });
  return years;
}

/** The index of the month holding item `offset` in a sorted result. */
export function timelineMonthAt(dates: readonly LibraryItemsDate[], offset: number): number {
  let at = 0;
  for (let i = 0; i < dates.length && dates[i].offset <= offset; i += 1) at = i;
  return at;
}
