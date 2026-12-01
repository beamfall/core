import { fetchSourceItems } from "@/lib/graphql";
import { useSession } from "@/lib/session";
import { onViewerCacheClear } from "@/lib/viewerCache";
import { artworkSlotURL } from "./artwork";
import { fetchLibraryEntities, type LibraryEntityItem } from "./libraryViews";

// The Places pivot of a Photos Library (CORE-2993, design photos.md W5): the
// Library's place Entities as a list grouped by country, then city, each with
// a cover and a count. The places are the photos plugin's existing `location`
// kind, whose titles its offline geocoder writes as "City, Country". The
// server counts only the Media the caller can see, so a place with none is
// left out: it would name a place this viewer has no photo of.

/** The plugin whose Libraries offer Places. */
export const PLACES_PLUGIN_ID = "photos";
/** The photos plugin's place Entity kind. */
export const PLACE_KIND = "location";

/** One page of places; core caps a libraryEntities page at 200. */
const PLACES_PAGE = 200;
/** Places read at most, so a huge table cannot stall the page. */
export const PLACES_MAX = 2000;

export interface Place {
  id: string;
  title: string;
  city: string;
  count: number;
}

export interface PlaceCountry {
  /** The country name; "" holds places the geocoder named without one. */
  country: string;
  count: number;
  places: Place[];
}

/** Whether a Library offers the Places pivot: its plugin is the photos plugin. */
export function isPlacesLibrary(
  manifest: { libraries?: { id: string; pluginID: string | null }[] | null } | null | undefined,
  libraryID: string,
): boolean {
  if (!libraryID) return false;
  return (manifest?.libraries ?? []).some(
    (library) => library.id === libraryID && library.pluginID === PLACES_PLUGIN_ID,
  );
}

/** {@link isPlacesLibrary} for the signed-in viewer's manifest. */
export function useIsPlacesLibrary(libraryID: string): boolean {
  return isPlacesLibrary(useSession().manifest, libraryID);
}

/** Splits "City, Country" at its last comma; a title without one is all city. */
export function splitPlace(title: string): { city: string; country: string } {
  const text = title.trim();
  const at = text.lastIndexOf(",");
  if (at <= 0) return { city: text, country: "" };
  const city = text.slice(0, at).trim();
  const country = text.slice(at + 1).trim();
  return city && country ? { city, country } : { city: text, country: "" };
}

/**
 * Groups places by country, then city. A place with no visible photo, or no
 * name, is dropped. Countries sort by name in the display locale, with the
 * unnamed group last; cities sort by name inside their country.
 */
export function groupPlaces(
  items: readonly Pick<LibraryEntityItem, "id" | "title" | "mediaCount">[],
  locale?: string,
): PlaceCountry[] {
  const compare = new Intl.Collator(locale, { sensitivity: "base", numeric: true }).compare;
  const byCountry = new Map<string, PlaceCountry>();
  for (const item of items) {
    const count = Number.isFinite(item.mediaCount) ? item.mediaCount : 0;
    const title = (item.title ?? "").trim();
    if (count <= 0 || !title || !item.id) continue;
    const { city, country } = splitPlace(title);
    let group = byCountry.get(country);
    if (!group) {
      group = { country, count: 0, places: [] };
      byCountry.set(country, group);
    }
    group.count += count;
    group.places.push({ id: item.id, title, city, count });
  }
  const countries = [...byCountry.values()];
  for (const group of countries) {
    group.places.sort((a, b) => compare(a.city, b.city) || compare(a.title, b.title));
  }
  return countries.sort((a, b) => {
    if (!a.country || !b.country) return a.country ? -1 : b.country ? 1 : 0;
    return compare(a.country, b.country);
  });
}

/**
 * Reads every place of a Library, a page at a time, up to PLACES_MAX. A
 * Library whose plugin declares no place kind answers with another kind: it
 * has no places then.
 */
export async function fetchPlaces(
  libraryID: string,
  signal?: AbortSignal,
): Promise<LibraryEntityItem[]> {
  const items: LibraryEntityItem[] = [];
  for (let offset = 0; offset < PLACES_MAX; offset += PLACES_PAGE) {
    const page = await fetchLibraryEntities(
      { libraryID, kind: PLACE_KIND, limit: PLACES_PAGE, offset },
      signal,
    );
    if (page.kind !== PLACE_KIND) return [];
    items.push(...page.items);
    if (page.items.length < PLACES_PAGE || items.length >= page.total) break;
  }
  return items;
}

// Covers: each place's first photo, read only when its row scrolls into view,
// at most COVER_READS at once so a long list never floods the server. The
// reads are kept per place until the viewer changes, then dropped with the
// rest of the viewer's cache, so one profile's covers never reach another.
const COVER_READS = 4;
const covers = new Map<string, Promise<string>>();
const waiting: Array<() => void> = [];
let running = 0;

onViewerCacheClear(() => {
  covers.clear();
});

async function withCoverSlot<T>(work: () => Promise<T>): Promise<T> {
  if (running >= COVER_READS) {
    await new Promise<void>((resolve) => waiting.push(resolve));
  } else {
    running += 1;
  }
  try {
    return await work();
  } finally {
    const next = waiting.shift();
    if (next) next();
    else running -= 1;
  }
}

/**
 * A place's cover: the artwork of its first photo the viewer can see, or ""
 * when it has none. A failed read is forgotten so the next view tries again.
 */
export function placeCover(libraryID: string, placeID: string): Promise<string> {
  const key = `${libraryID}\u0000${placeID}`;
  const held = covers.get(key);
  if (held) return held;
  const read = withCoverSlot(() =>
    fetchSourceItems({
      kind: "entity-media",
      libraryID,
      entityID: placeID,
      fieldFilters: null,
      limit: 1,
      offset: 0,
    }),
  ).then(
    (items) => {
      const first = items[0];
      if (!first) return "";
      return artworkSlotURL(first, "thumb") || artworkSlotURL(first, "poster");
    },
    () => {
      if (covers.get(key) === read) covers.delete(key);
      return "";
    },
  );
  covers.set(key, read);
  return read;
}
