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
export type VideoOffsets = {
  hidden: Set<number>;
  signatures: Map<number, string>;
  winners: Map<number, SourceItem>;
};
export function videoGrid(pages: Map<number, SourceItem[]>, size: number, previous?: VideoOffsets) {
  const first = new Map<string, number>();
  const cards = new Map<number, SourceItem>();
  // Only a longer representative from another page needs to outlive
  // eviction. Validate the original rows of each duplicate pair when a
  // page returns. A rescan can change membership without changing the query.
  const signature = (item: SourceItem) =>
    JSON.stringify([item.id, videoKey(item), item.durationSeconds]);
  const signatures = new Map(previous?.signatures);
  for (const [offset, expected] of signatures) {
    const items = pages.get(Math.floor(offset / size));
    if (!items) continue;
    const item = items[offset % size];
    if (!item || signature(item) !== expected) return videoGrid(pages, size);
  }
  const removedOffsets = new Set(previous?.hidden);
  const winners = new Map(previous?.winners);
  for (const page of [...pages.keys()].sort((a, b) => a - b)) {
    pages.get(page)?.forEach((item, i) => {
      const offset = page * size + i;
      const key = videoKey(item);
      const slot = key ? first.get(key) : undefined;
      if (slot === undefined) {
        if (removedOffsets.has(offset)) return;
        if (key) first.set(key, offset);
        const winner = winners.get(offset);
        if (winner && key && videoKey(winner) === key && longestFirst(winner, item) < 0) {
          cards.set(offset, winner);
        } else {
          winners.delete(offset);
          cards.set(offset, item);
        }
      } else {
        removedOffsets.add(offset);
        signatures.set(offset, signature(item));
        signatures.set(slot, signature(pages.get(Math.floor(slot / size))![slot % size]));
        const current = cards.get(slot)!;
        if (item.id === current.id || longestFirst(item, current) < 0) {
          cards.set(slot, item);
          if (Math.floor(slot / size) !== page) winners.set(slot, item);
          else winners.delete(slot);
        }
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
    offsets: { hidden: removedOffsets, winners, signatures },
    removed: hidden.length,
    raw,
    rail,
    at: (index: number) => cards.get(raw(index)),
    cards,
  };
}
