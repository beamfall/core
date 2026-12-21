import type { SourceItem } from "@/lib/graphql/types";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import { nextUpChild } from "../lib/containerChildren";
import { PREF_KEYS } from "../lib/preferences";
import type { Channel, Entry } from "./libraryChannelGuide";

export function choiceKey(id: string) {
  return PREF_KEYS.channelAny + "." + encodeURIComponent(id);
}

export function orderedContainer(item: SourceItem) {
  if (
    item.mediaClass === "video" &&
    item.container?.id &&
    item.container.title.trim() &&
    (item.sequence != null || item.index != null)
  ) {
    return { id: item.container.id, title: item.container.title };
  }
}

export async function sourcePage(libraryID: string, offset: number, signal: AbortSignal) {
  return fetchSourceItems(
    { kind: "all-items", libraryID, entityID: "", fieldFilters: null, limit: 200, offset },
    signal,
  );
}

// The first page may contain only a later child, and a direct container read
// misses children held under intermediate containers. Read the ordered members
// through the same authorized library source as the guide.
export async function orderedLibrary(libraryID: string, signal: AbortSignal, read = sourcePage) {
  const groups = new Map<string, SourceItem[]>();
  const seen = new Set<string>();
  for (let offset = 0; ; offset += 200) {
    signal.throwIfAborted();
    const page = await read(libraryID, offset, signal);
    const before = seen.size;
    for (const item of page) {
      if (seen.has(item.id)) continue;
      seen.add(item.id);
      const group = orderedContainer(item);
      if (!group || item.kind !== "media" || item.locked || item.libraryID !== libraryID) continue;
      const children = groups.get(group.id) ?? [];
      children.push(item);
      groups.set(group.id, children);
    }
    if (page.length < 200) break;
    if (before === seen.size) throw new Error("Library paging did not advance");
  }
  for (const children of groups.values())
    children.sort(
      (a, b) =>
        (a.sequence ?? 0) - (b.sequence ?? 0) ||
        (a.index ?? 0) - (b.index ?? 0) ||
        a.id.localeCompare(b.id),
    );
  return groups;
}

export function selectProgrammes(
  entries: Entry[],
  channel: Channel,
  any: ReadonlySet<string>,
  groups: Map<string, SourceItem[]>,
  convert: (rows: SourceItem[], library: string) => Entry[],
  day = Math.floor(Date.now() / 86400000),
) {
  const allowed = new Set(entries.map((item) => item.id));
  const seen = new Set<string>();
  const restricted = channel.folder || channel.filter;
  const draws = new Map<string, Entry[]>();
  return entries.flatMap((entry) => {
    if (!entry.group) return [entry];
    const { id } = entry.group;
    const children = groups.get(id) ?? [];
    if (any.has(choiceKey(id))) {
      let options = draws.get(id);
      if (!options) {
        options = convert(
          restricted ? children.filter((item) => allowed.has(item.id)) : children,
          channel.libraryID,
        );
        // Shuffle once per channel, container and day. Every occurrence draws
        // without replacement, and reopening the guide yields the same order.
        let seed = day;
        for (const char of channel.id + id) seed = (Math.imul(seed, 31) + char.charCodeAt(0)) >>> 0;
        for (let i = options.length - 1; i > 0; i--) {
          seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
          const j = Math.floor((seed / 4294967296) * (i + 1));
          [options[i], options[j]] = [options[j], options[i]];
        }
        draws.set(id, options);
      }
      const choice = options.pop();
      return choice ? [choice] : [];
    }
    if (seen.has(id)) return [];
    seen.add(id);
    const next = nextUpChild(children)?.item;
    if (!next || (restricted && !allowed.has(next.id))) return [];
    return convert([next], channel.libraryID);
  });
}

// Owned by one profile's mounted guide. Share concurrent guide and editor reads
// until refresh. Tuning always performs its own fresh authorized read.
export function createProgressIndex() {
  const controller = new AbortController();
  const cache = new Map<string, ReturnType<typeof orderedLibrary>>();
  return {
    close: () => controller.abort(),
    load: (library: string) => {
      let pending = cache.get(library);
      if (!pending) {
        pending = orderedLibrary(library, controller.signal).catch((error) => {
          cache.delete(library);
          throw error;
        });
        cache.set(library, pending);
      }
      return pending;
    },
  };
}
export type ProgressIndex = ReturnType<typeof createProgressIndex>;
