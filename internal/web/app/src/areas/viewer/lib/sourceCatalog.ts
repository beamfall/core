import { type Entry, local, type Member, memberKey } from "@/lib/circleDirectory";
import { readRemote } from "./catalogIndexes";
import {
  fetchLibraryItems,
  type LibraryBrowseState,
  type LibraryItemsFacets,
  type LibraryItemsLetter,
  type LibraryItemsPage,
  type LibraryItemsRequest,
  libraryItemsVariables,
} from "./libraryBrowse";

// This is a conformance boundary, not an allowlist for making a binding.
export const coveredPlugins = ["music", "filmtv", "audiobook"] as const;
export function covered(plugin?: string | null) {
  return coveredPlugins.some((id) => id === plugin);
}
export type Copy = {
  rank?: number;
  pageOffset?: number;
  source: string;
  libraryTitle: string;
  item: Entry;
  mode?: string;
};
export type CatalogPage = {
  span?: number;
  items: Copy[];
  more: boolean;
  facets?: LibraryItemsFacets;
  letters?: LibraryItemsLetter[];
  total?: number;
};
export type CatalogQuery = {
  state: LibraryBrowseState;
  starts: Record<string, number>;
  seed?: string;
};
export function supportsIndexedBrowse(members: Member[]) {
  return (
    members.length > 0 &&
    members.every((m) => covered(m.pluginID) && (m.source === local || m.indexed))
  );
}
export function copyAllowed(copy: Copy, members: Member[]) {
  const m = members.find((m) => m.id === copy.item.libraryID && m.source === copy.source);
  return (
    !!m &&
    copy.mode !== "browse" &&
    m.mode !== "browse" &&
    (m.source === local ||
      ((m.mode === "direct" || m.mode === "fallback") &&
        (copy.mode === "direct" || copy.mode === "fallback")))
  );
}
export async function readLibraryPage(
  request: LibraryItemsRequest,
  signal?: AbortSignal,
  owner?: Member,
): Promise<LibraryItemsPage & { span?: number; positions?: number[] }> {
  if (!owner || owner.source === local) return fetchLibraryItems(request, signal);
  if (owner.id !== request.libraryID || !owner.indexed) throw Error("Library unavailable");
  // Apply viewer filters on the guest. Never ask about the sharing profile's activity.
  const { libraryID, offset, query, ...opts } = libraryItemsVariables({
    ...request,
    state: { ...request.state, watch: "", minRating: 0 },
  });
  if (["last-watched", "rating", "plays"].includes(String(opts.sort))) opts.sort = "title";
  const page = await readRemote(owner, "library", signal ?? new AbortController().signal, {
    q: String(query ?? ""),
    offset: String(offset),
    value: JSON.stringify(opts),
  });
  if (
    !Array.isArray(page.items) ||
    page.items.length > request.limit ||
    !Number.isSafeInteger(page.total) ||
    page.total < 0
  )
    throw Error("Invalid library page");
  const span = page.span ?? Math.min(request.limit, Math.max(0, page.total - request.offset));
  if (!Number.isSafeInteger(span) || span < page.items.length || span > request.limit)
    throw Error("Invalid page span");
  const positions: number[] = [];
  const items = page.items.flatMap(
    (i: Entry & { locked?: boolean; pageOffset?: number }, index: number) => {
      if (i.locked || i.libraryID !== libraryID || !i.id) return [];
      const position = i.pageOffset ?? index;
      if (
        !Number.isSafeInteger(position) ||
        position <= (positions.at(-1) ?? -1) ||
        position >= span
      )
        throw Error("Invalid row offset");
      positions.push(position);
      return [{ ...i, kind: "media" }];
    },
  );
  return {
    items,
    positions,
    span,
    total: page.total,
    facets: {
      groupings: page.facets?.groupings ?? [],
      decades: page.facets?.decades ?? [],
      qualities: page.facets?.qualities ?? [],
    },
    letters: page.letters ?? [],
    dates: [],
  };
}
export async function ownerPage(
  m: Member,
  q: CatalogQuery,
  start: number,
  limit: number,
  signal: AbortSignal,
): Promise<CatalogPage> {
  const offset = (q.starts[memberKey(m)] ?? 0) + start;
  const page = await readLibraryPage(
    { libraryID: m.id, state: q.state, offset, limit, shuffleSeed: q.seed },
    signal,
    m,
  );
  const span = page.span ?? page.items.length;
  if (!span && offset < page.total) throw Error("Empty library page");
  return {
    span,
    items: page.items.flatMap((item, index) =>
      item.locked || (item.libraryID && item.libraryID !== m.id)
        ? []
        : [
            {
              pageOffset: page.positions?.[index] ?? index,
              item: { ...item, libraryID: m.id },
              source: m.source,
              libraryTitle: m.title,
              mode: m.mode,
            },
          ],
    ),
    more: offset + span < page.total,
    total: page.total,
    facets: page.facets,
    letters: page.letters,
  };
}
export function combineIndexes(members: Member[], pages: (CatalogPage | undefined)[]) {
  const facets: LibraryItemsFacets = { groupings: [], decades: [], qualities: [] };
  const names = new Map<string, Set<string>>();
  const counts = new Map<string, number>();
  for (const p of pages) {
    if (!p) continue;
    for (const g of p.facets?.groupings ?? []) {
      if (!names.has(g.kind)) {
        names.set(g.kind, new Set());
        facets.groupings.push({ kind: g.kind, title: g.title, values: [] });
      }
      for (const value of g.values ?? []) names.get(g.kind)?.add(value);
    }
    for (const l of p.letters ?? []) counts.set(l.letter, (counts.get(l.letter) ?? 0) + l.count);
  }
  for (const g of facets.groupings) g.values = [...(names.get(g.kind) ?? [])].sort();
  facets.decades = [...new Set(pages.flatMap((p) => p?.facets?.decades ?? []))].sort(
    (a, b) => b - a,
  );
  facets.qualities = [...new Set(pages.flatMap((p) => p?.facets?.qualities ?? []))];
  const letters = [...counts.keys()]
    .sort()
    .map((letter, offset) => ({ letter, offset, count: counts.get(letter)! }));
  const seek = (index: number) =>
    Object.fromEntries(
      members.map((m, i) => {
        const p = pages[i],
          name = letters[index].letter;
        const letter =
          p?.letters?.find((l) => l.letter === name) ?? p?.letters?.find((l) => l.letter > name);
        return [memberKey(m), letter?.offset ?? p?.total ?? 0];
      }),
    );
  return { facets, letters, seek };
}

// The owner may order by additional private fields that are not projected
// onto cards. Never concatenate such pages and claim a global ordering.
export const sharedSorts = ["title", "year", "duration", "audience-score"] as const;
export function comparableState(
  state: LibraryBrowseState,
  owners: number,
  linked = false,
): LibraryBrowseState {
  return (owners > 1 || (linked && ["last-watched", "plays", "rating"].includes(state.sort))) &&
    !sharedSorts.some((key) => key === state.sort)
    ? { ...state, sort: "title", direction: "asc" }
    : state;
}
export function compareTitles(
  a: Pick<Entry, "title" | "browseTitleKey" | "id">,
  b: Pick<Entry, "title" | "browseTitleKey" | "id">,
) {
  const lexical = (x: string, y: string) => (x < y ? -1 : x > y ? 1 : 0);
  return (
    lexical(a.browseTitleKey ?? a.title.toLowerCase(), b.browseTitleKey ?? b.title.toLowerCase()) ||
    lexical(a.id, b.id)
  );
}
export function compareCopies(state: LibraryBrowseState) {
  const sign = state.direction === "desc" ? -1 : 1;
  const field =
    state.sort === "year"
      ? "year"
      : state.sort === "duration"
        ? "durationSeconds"
        : state.sort === "audience-score"
          ? "audienceScore"
          : null;
  if (!field && state.sort !== "title") return null;
  // Server order is lexical by title key and ID. Numeric ties always use
  // ascending titles, including when the primary field is descending.
  return (a: Copy, b: Copy) => {
    if (field) {
      const x = a.item[field],
        y = b.item[field];
      if (!x || !y) {
        if (!!x !== !!y) return x ? -1 : 1;
      } else if (x !== y) return sign * (x - y);
    }
    return (field ? 1 : sign) * compareTitles(a.item, b.item);
  };
}

// Move an owner forward only for rows emitted. A slow alphabetic range on
// one server must not push unseen rows off another server's next page.
export function mergePage(
  pages: CatalogPage[],
  offsets: number[],
  limit: number,
  number: number,
  compare: (a: Copy, b: Copy) => number,
) {
  const used = pages.map(() => 0);
  const items: Copy[][] = pages.map(() => []);
  // An entirely filtered page must advance before comparing the other heads.
  const waiting = pages.some((page) => page.more && !page.items.length);
  for (let rank = 0; !waiting && rank < limit; rank++) {
    let best = -1;
    for (const [index, page] of pages.entries()) {
      const copy = page.items[used[index]];
      if (copy && (best < 0 || compare(copy, pages[best].items[used[best]]) < 0)) best = index;
    }
    if (best < 0) break;
    items[best].push({ ...pages[best].items[used[best]++], rank: limit * number + rank });
    if (used[best] === pages[best].items.length && pages[best].more) break;
  }
  const more = pages.some((page, i) => page.more || used[i] < page.items.length);
  return {
    pages: pages.map((page, i) => ({ ...page, items: items[i], more })),
    next: offsets.map((offset, i) => {
      const page = pages[i];
      const next = page.items[used[i]];
      return (
        offset +
        (next ? (next.pageOffset ?? used[i]) : (page.span ?? (page.more ? limit : used[i])))
      );
    }),
  };
}
