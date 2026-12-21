import { graphql } from "@/lib/api";
import type { EntityFilter, SourceItem } from "@/lib/graphql/types";
import type { LibraryItemsGrouping } from "../lib/libraryBrowse";
import { channelArtwork } from "./channelArtwork";
import { folderVideos } from "./channelFolders";
import type { ProgressIndex } from "./channelProgress";
import { orderedContainer, orderedLibrary, selectProgrammes, sourcePage } from "./channelProgress";
import { type Rules, recommendations, type Suggestion } from "./channelRecommendations";
import { programmeTitle } from "./programmeTitle";
export type Channel = {
  folder?: string;
  split?: boolean;
  parent?: Channel;
  id: string;
  name: string;
  libraryID: string;
  filter?: EntityFilter;
  shuffle: boolean;
  custom: boolean;
  seed?: string;
};
type Stored = {
  id: string;
  libraryID: string;
  profileID: string;
  name: string;
  ordering: string;
  repeat: string;
  sourceExpr: string;
};
const fields = "id libraryID profileID name ordering repeat sourceExpr";
export const hour = 3600000;
export type Entry = {
  id: string;
  title: string;
  group?: { id: string; title: string };
  heading?: string;
  subtitle?: string;
  duration: number;
  image?: string;
  tint?: string;
};
export type Slot = { id: string; title: string; start: number; end: number };
type Tune = (
  items: Entry[],
  at: number,
  library: string,
) => { slots: Slot[]; offset: number } | null;
type Runtime = {
  importObject: WebAssembly.Imports;
  run: (module: WebAssembly.Instance) => Promise<void>;
};
let engine: Promise<Tune> | undefined;

async function loadProvider(): Promise<Tune> {
  const base = "/web/.vite/virtual/";
  await import(/* @vite-ignore */ base + "runtime.js");
  const host = globalThis as typeof globalThis & {
    Go: new () => Runtime;
    beamfallVirtualTune: Tune;
  };
  const go = new host.Go();
  const response = await fetch(base + "channels.wasm?v=b488ce5");
  if (!response.ok) throw new Error("Missing preview provider");
  const { instance } = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
  void go.run(instance);
  return (items, at, key) => tuneWindow(host.beamfallVirtualTune, items, at, key);
}

export function channelItems(rows: SourceItem[], library: string): Entry[] {
  return rows.flatMap((row) => {
    const duration = row.durationSeconds ?? 0;
    if (
      row.kind !== "media" ||
      row.locked ||
      !row.id ||
      row.libraryID !== library ||
      !["video", "audio"].includes(row.mediaClass ?? "") ||
      !Number.isSafeInteger(duration) ||
      duration <= 0
    )
      return [];
    return [
      {
        id: row.id,
        ...programmeTitle(row),
        group: orderedContainer(row),
        duration,
        ...channelArtwork(row),
      },
    ];
  });
}

export function provider() {
  return (engine ??= loadProvider().catch((error) => {
    engine = undefined;
    throw error;
  }));
}

// Only edit definitions this page understands. Never reinterpret a richer
// query as an unrestricted channel or overwrite another editor's settings.
export function fromStored(row: Stored, profile: string, libraryID: string): Channel | null {
  if (
    !profile ||
    row.profileID !== profile ||
    row.libraryID !== libraryID ||
    row.repeat !== "all" ||
    !["shuffle", "chronological"].includes(row.ordering)
  )
    return null;
  try {
    const source = JSON.parse(row.sourceExpr);
    if (
      (["folder-tree", "folder-stations"].includes(source.kind)
        ? typeof source.value !== "string" ||
          !source.value.startsWith("/") ||
          source.entityFilter !== undefined
        : source.kind !== "all-items" || source.value !== undefined) ||
      Object.keys(source).some((k) => !["kind", "entityFilter", "seed", "value"].includes(k))
    )
      return null;
    const f = source.entityFilter;
    if (
      f !== undefined &&
      (!f ||
        typeof f.kind !== "string" ||
        !f.kind.trim() ||
        typeof f.name !== "string" ||
        !f.name.trim() ||
        Object.keys(f).length !== 2)
    )
      return null;
    if (source.seed !== undefined && typeof source.seed !== "string") return null;
    return {
      id: row.id,
      libraryID,
      name: row.name,
      shuffle: row.ordering === "shuffle",
      filter: f,
      folder: source.value,
      split: source.kind === "folder-stations",
      seed: source.seed,
      custom: true,
    };
  } catch {
    return null;
  }
}

export async function channels(libraryID: string, profile: string, signal: AbortSignal) {
  const data = await graphql<{ channels: Stored[] }>(
    `query Channels($libraryID: String!) { channels(libraryID: $libraryID) { ${fields} } }`,
    { libraryID },
    signal,
  );
  return (data.channels ?? []).flatMap((row) => fromStored(row, profile, libraryID) ?? []);
}

export async function saveChannel(c: Channel, profile: string, signal: AbortSignal) {
  const op = c.id ? "updateChannel" : "createChannel";
  const key = c.id ? "id" : "libraryID";
  const query = `mutation SaveLibraryChannel($${key}: String!, $name: String!, $sourceExpr: String!, $ordering: String!, $repeat: String!) { ${op}(${key}: $${key}, name: $name, sourceExpr: $sourceExpr, ordering: $ordering, repeat: $repeat) { ${fields} } }`;
  const result = await graphql<Record<string, Stored>>(
    query,
    {
      [key]: c.id || c.libraryID,
      name: c.name.trim(),
      sourceExpr: JSON.stringify(
        c.folder
          ? { kind: c.split ? "folder-stations" : "folder-tree", value: c.folder, seed: c.seed }
          : { kind: "all-items", entityFilter: c.filter, seed: c.seed },
      ),
      ordering: c.shuffle ? "shuffle" : "chronological",
      repeat: "all",
    },
    signal,
  );
  const saved = fromStored(result[op], profile, c.libraryID);
  if (!saved) throw new Error("Unexpected channel response");
  return saved;
}

export async function channelGroups(libraryID: string, signal: AbortSignal) {
  const data = await graphql<{ libraryItems: { facets: { groupings: LibraryItemsGrouping[] } } }>(
    `query ChannelGroups($libraryID: String!) {
      libraryItems(libraryID: $libraryID, limit: 1) { facets { groupings { kind title values } } }
    }`,
    { libraryID },
    signal,
  );
  return data.libraryItems.facets.groupings ?? [];
}

export async function lineup(
  c: Channel,
  signal: AbortSignal,
  rules: Rules = { overrides: new Map(), plugins: new Map() },
  progress?: ProgressIndex,
  discover?: (suggestions: Map<string, Suggestion>) => void,
) {
  const entries = await candidates(c, signal);
  signal.throwIfAborted();

  if (!entries.some((entry) => entry.group)) return c.folder ? entries : entries.slice(0, 200);
  const groups = await (progress?.load(c.libraryID) ?? orderedLibrary(c.libraryID, signal));
  signal.throwIfAborted();
  const { suggestions, independent } = recommendations(
    entries,
    groups,
    rules.plugins.get(c.libraryID) ?? "",
    rules.overrides,
  );
  discover?.(suggestions);
  const selected = selectProgrammes(entries, c, independent, groups, channelItems);
  return c.folder ? selected : selected.slice(0, 200);
}

async function candidates(c: Channel, signal: AbortSignal) {
  if (c.split) return [];
  if (c.folder) return folderVideos(c, signal);
  if (!c.custom) {
    const rows = await sourcePage(c.libraryID, 0, signal);
    return channelItems(rows, c.libraryID);
  }
  // Browse applies grouping and random ordering to the whole authorized library
  // before paging. A stable seed keeps the editor and future tunes in sync.
  const entries: Entry[] = [];
  const seen = new Set<string>();
  for (let offset = 0; ; offset += 200) {
    signal.throwIfAborted();
    const data = await graphql<{ libraryItems: { total: number; items: SourceItem[] | null } }>(
      `query ChannelLineup($libraryID: String!, $sort: String, $seed: String, $groupFilters: Map, $offset: Int) {
      libraryItems(libraryID: $libraryID, sort: $sort, direction: "asc", seed: $seed, groupFilters: $groupFilters, limit: 200, offset: $offset) {
        total
        items { id kind title locked mediaClass sequence index durationSeconds artwork { poster dominantColor } artworkSlots container { id title artwork { poster dominantColor } } engagement { completed } }
      }
    }`,
      {
        libraryID: c.libraryID,
        offset,
        sort: c.shuffle ? "random" : "added",
        seed: c.shuffle ? c.seed || c.id : undefined,
        groupFilters: c.filter ? { [c.filter.kind]: c.filter.name } : undefined,
      },
      signal,
    );
    const rows = data.libraryItems.items ?? [];
    const before = seen.size;
    const page = rows.filter((row) => {
      if (seen.has(row.id)) return false;
      seen.add(row.id);
      return true;
    });
    entries.push(
      ...channelItems(
        page.map((row) => ({ ...row, libraryID: c.libraryID })),
        c.libraryID,
      ),
    );
    if (
      !c.filter ||
      (entries.length >= 200 && !entries.some((item) => item.group)) ||
      offset + rows.length >= data.libraryItems.total ||
      !rows.length
    )
      return entries;
    if (before === seen.size) throw new Error("Filtered paging did not advance");
  }
}

// The plugin returns one rotated cycle. Repeat it to fill the time window,
// including the last occurrence that extends past its right edge.
export function guideSlots(slots: Slot[], end: number) {
  const result: Slot[] = [];
  if (!slots.length) return result;
  const cycle = slots[slots.length - 1].end - slots[0].start;
  if (cycle <= 0) return result;
  for (let step = 0; step < end - slots[0].start; step += cycle) {
    for (const slot of slots) {
      if (slot.start + step >= end) return result;
      result.push({ ...slot, start: slot.start + step, end: slot.end + step });
    }
  }
  return result;
}

export async function pooled<T>(items: T[], signal: AbortSignal, task: (item: T) => Promise<void>) {
  let index = 0;
  async function worker() {
    while (!signal.aborted && index < items.length) await task(items[index++]);
  }
  await Promise.all(Array.from({ length: Math.min(items.length, 3) }, worker));
}

export function sourceMode(classes: string[], capabilities: string[]) {
  const host = globalThis as typeof globalThis & {
    beamfallVirtualSourceMode: (classes: string[], capabilities: string[]) => string;
  };
  return host.beamfallVirtualSourceMode(classes, capabilities);
}

// Folder trees can exceed the provider's 200-item queue. Locate the current
// window in the full cycle, then use the provider for its exact join offset.
export function tuneWindow(fn: Tune, items: Entry[], at: number, key: string): ReturnType<Tune> {
  if (items.length <= 200) return fn(items, at, key);
  const cycle = items.reduce((sum, i) => sum + i.duration * 1000, 0);
  let elapsed = at % cycle;
  for (let start = 0; start < items.length; start += 200) {
    const part = items.slice(start, start + 200);
    const length = part.reduce((sum, i) => sum + i.duration * 1000, 0);
    if (elapsed >= length) {
      elapsed -= length;
      continue;
    }
    const plan = fn(part, elapsed, key);
    if (!plan) return null;
    const index = start + part.findIndex((i) => i.id === plan.slots[0].id);
    let time = at - Math.round(plan.offset * 1000);
    const slots: Slot[] = [];
    for (let n = 0; n < items.length; n++) {
      const item = items[(index + n) % items.length];
      const end = time + item.duration * 1000;
      slots.push({ id: item.id, title: item.title, start: time, end });
      time = end;
    }
    return { offset: plan.offset, slots };
  }
  return null;
}
