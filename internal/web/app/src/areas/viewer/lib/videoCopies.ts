import type { SourceItem } from "@/lib/graphql/types";

type Video = Pick<
  SourceItem,
  | "title"
  | "year"
  | "mediaClass"
  | "summary"
  | "container"
  | "sequence"
  | "index"
  | "locked"
  | "audienceScore"
  | "certification"
>;
function normalize(value: string) {
  return value.normalize("NFC").trim().replace(/\s+/g, " ").toLowerCase();
}

// Presentation only. Different encodes never share a grant, track selection or clock.
export function videoKey(item: Video) {
  if (
    item.mediaClass !== "video" ||
    item.locked ||
    !item.year ||
    !item.title.trim() ||
    item.container ||
    item.sequence ||
    item.index
  )
    return;
  const title = normalize(item.title);
  const summary = normalize(item.summary ?? "");
  if (summary && !/^\d+ (sec|min)$/.test(summary))
    return JSON.stringify([title, item.year, summary]);
  // Library browse often supplies a runtime in place of a synopsis.
  if (item.certification && item.audienceScore)
    return JSON.stringify([title, item.year, item.certification, item.audienceScore]);
}

export function longestFirst(a: { durationSeconds?: number }, b: { durationSeconds?: number }) {
  return (b.durationSeconds ?? 0) - (a.durationSeconds ?? 0);
}

// The server still pages by file. Compact only known duplicates, keeping unloaded
// ranges sparse and translating virtual rows back to the original server offsets.
export function videoGrid(
  pages: Map<number, SourceItem[]>,
  size: number,
  previous: ReadonlySet<number> = new Set(),
) {
  const first = new Map<string, number>();
  const cards = new Map<number, SourceItem>();
  // Keep only duplicate offsets across page eviction. If the original card
  // was evicted too, its duplicate must still occupy no virtual row.
  const removedOffsets = new Set(previous);
  for (const page of [...pages.keys()].sort((a, b) => a - b)) {
    pages.get(page)?.forEach((item, i) => {
      const offset = page * size + i;
      const key = videoKey(item);
      const slot = key ? first.get(key) : undefined;
      if (slot === undefined) {
        if (previous.has(offset)) return;
        if (key) first.set(key, offset);
        cards.set(offset, item);
      } else {
        removedOffsets.add(offset);
        if (longestFirst(item, cards.get(slot)!) < 0) cards.set(slot, item);
      }
    });
  }
  const hidden = [...removedOffsets].sort((a, b) => a - b);
  function countBefore(index: number, compact = false) {
    let low = 0,
      high = hidden.length;
    while (low < high) {
      const mid = (low + high) >>> 1;
      if (compact ? hidden[mid] - mid <= index : hidden[mid] < index) low = mid + 1;
      else high = mid;
    }
    return low;
  }
  const raw = (index: number) => index + countBefore(index, true);
  function rail<T extends { offset: number; count: number }>(entries: T[]) {
    if (!hidden.length) return entries;
    return entries.map((entry) => {
      const before = countBefore(entry.offset);
      return {
        ...entry,
        offset: entry.offset - before,
        count: entry.count + before - countBefore(entry.offset + entry.count),
      };
    });
  }
  return {
    removedOffsets,
    removed: hidden.length,
    raw,
    rail,
    at: (index: number) => cards.get(raw(index)),
    cards,
  };
}
