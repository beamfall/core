import { local, type Member } from "@/lib/circleDirectory";
import { alternateKey, sampleKey } from "./catalogMatch";
import { type CatalogPage, type Copy, copyAllowed, mergePage } from "./sourceCatalog";

export function entryKey({ source, item }: Pick<Copy, "source" | "item">) {
  return JSON.stringify([source, item.libraryID, item.id]);
}

export type QueueFeed = (signal: AbortSignal) => Promise<{ items: Copy[]; more?: QueueFeed }>;
type Options = {
  members: Member[];
  read: (owner: number, offset: number, signal: AbortSignal) => Promise<CatalogPage>;
  compare?: (a: Copy, b: Copy) => number;
  limit: number;
  shuffle: boolean;
  seeded?: boolean;
  from?: Copy;
  select: (copies: Copy[], signal: AbortSignal) => Promise<Copy[]>;
};

export function compareParts(a: Copy, b: Copy) {
  return (
    (a.item.sequence ?? 0) - (b.item.sequence ?? 0) || (a.item.index ?? 0) - (b.item.index ?? 0)
  );
}

// A continuation owns its cursors rather than depending on the mounted
// library's scrolling window. Reissuing it after cancellation is safe.
export function playbackPages(options: Options): QueueFeed {
  const { members, read, compare, limit, shuffle, select } = options;
  // Equivalence only groups rows. Playback and history keep the selected Copy.
  const identity = ({ source, item }: Copy) =>
    sampleKey(item) ??
    (/^media-sha256-[a-f0-9]{16,64}$/.test(item.id)
      ? item.id
      : JSON.stringify([source, item.libraryID, item.id]));
  const next =
    (
      starts: number[],
      seen: Set<string>,
      from?: Copy,
      previousTotals: (number | undefined)[] = [],
    ): QueueFeed =>
    async (signal) => {
      let offsets = starts.slice();
      const totals = previousTotals.slice();
      const emitted = new Set(seen);
      const copies = new Map<string, Copy>();
      const aliases = new Map<string, string>();
      let waitingFor = from;
      while (offsets.some((n) => n >= 0)) {
        signal.throwIfAborted();
        const pages: CatalogPage[] = await Promise.all(
          offsets.map(async (n, i) => {
            if (n < 0) return { items: [], more: false };
            // Completion removes tracks from live watch filters. Rewind
            // only the owner whose count fell, retaining emitted identities.
            for (let retries = 8; ; retries--) {
              const page = await read(i, n, signal);
              signal.throwIfAborted();
              const before = totals[i];
              totals[i] = page.total;
              if (
                !retries ||
                !n ||
                before === undefined ||
                page.total === undefined ||
                before <= page.total
              )
                return page;
              n = Math.max(0, n - (before - page.total));
              offsets[i] = n;
            }
          }),
        );
        signal.throwIfAborted();
        const batch = compare ? mergePage(pages, offsets, limit, 0, compare) : undefined;
        const rows = (batch?.pages ?? pages).flatMap((page) => page.items);
        if (batch) rows.sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0));
        offsets = pages.map((page, i) => {
          if (offsets[i] < 0) return -1;
          const end = batch?.next[i] ?? offsets[i] + (page.span ?? limit);
          const consumed = batch?.pages[i].items.length ?? page.items.length;
          return !page.more && consumed === page.items.length ? -1 : end;
        });
        const chosen = await select(
          rows.filter(
            (c) => copyAllowed(c, members) && c.item.mediaClass === "audio" && !c.item.playsAlone,
          ),
          signal,
        );
        signal.throwIfAborted();
        for (const entry of chosen) {
          const id = identity(entry);
          const alternate = alternateKey(entry.item);
          const key = aliases.get(id) ?? (alternate && aliases.get(alternate)) ?? alternate ?? id;
          if (waitingFor) {
            if (
              id !== identity(waitingFor) &&
              (!alternate || alternate !== alternateKey(waitingFor.item))
            )
              continue;
            if (!copyAllowed(waitingFor, members) || waitingFor.item.playsAlone)
              return { items: [] };
            aliases.set(id, key);
            aliases.set(identity(waitingFor), key);
            if (alternate) aliases.set(alternate, key);
            copies.set(key, waitingFor);
            emitted.add(key);
            waitingFor = undefined;
            continue;
          }
          aliases.set(id, key);
          if (alternate) aliases.set(alternate, key);
          if (emitted.has(id) || emitted.has(key) || (alternate && emitted.has(alternate)))
            continue;
          if (!copies.has(key) || entry.source === local) copies.set(key, entry);
        }
        // Indexed owners randomize before paging. Sequential feeds must
        // include later pages before choosing the first shuffled track.
        if (shuffle && !options.seeded && offsets.some((n) => n >= 0)) continue;
        if (!copies.size) continue;
        for (const alias of aliases.keys()) emitted.add(alias);
        const items = [...copies.values()];
        if (shuffle)
          for (let i = items.length - 1; i > 0; i--) {
            const j = Math.floor(Math.random() * (i + 1));
            [items[i], items[j]] = [items[j], items[i]];
          }
        return {
          items,
          more: offsets.some((n) => n >= 0) ? next(offsets, emitted, undefined, totals) : undefined,
        };
      }
      return { items: [] };
    };
  return next(
    members.map(() => 0),
    new Set(),
    options.from,
  );
}
