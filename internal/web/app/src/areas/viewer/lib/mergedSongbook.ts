import { local, type Member, memberKey } from "@/lib/circleDirectory";
import { displayString } from "@/lib/display";
import type { SourceItem } from "@/lib/graphql/types";
import { readRemote } from "./catalogIndexes";
import {
  fetchLibraryItems,
  LIBRARY_BROWSE_PAGE,
  type LibraryItemsField,
  type LibraryItemsLetter,
  type LibraryItemsPage,
  type LibraryItemsRequest,
  libraryItemsVariables,
} from "./libraryBrowse";
import { compareTitles } from "./sourceCatalog";

export type SongCopy = { member: Member; item: SourceItem };
export const SONG_WINDOW_PAGES = 3;
type RetainedPage = { before: number[]; after: number[]; rows: Map<string, SourceItem> };
export type SongStep = { at: number[]; back: boolean };
export type SongPage = LibraryItemsPage & {
  cursor?: { before: number[]; after: number[]; more: boolean; estimated: boolean };
};
export type SongCatalog = {
  supportsPlaySort: boolean;
  supportsAddedSort?: boolean;
  choices?: (item: SourceItem) => SongCopy[];
  read: (request: LibraryItemsRequest, signal?: AbortSignal, step?: SongStep) => Promise<SongPage>;
  copy: (item: SourceItem) => SongCopy | undefined;
  play: (item: SourceItem) => void;
  letter?: (item: SourceItem) => string | undefined;
};
type Info = { total: number; letters: LibraryItemsLetter[]; fields: LibraryItemsField[] };
type Row = { item: SourceItem; position: number };
type Batch = Info & { rows: Row[]; start: number; end: number };
const sum = (values: number[]) => values.reduce((a, b) => a + b, 0);
const size = LIBRARY_BROWSE_PAGE;

async function page(
  member: Member,
  request: LibraryItemsRequest,
  signal: AbortSignal,
  at: number,
  back: boolean,
): Promise<Batch> {
  const start = back ? Math.max(0, at - size) : at;
  const req = { ...request, libraryID: member.id, limit: size, offset: start };
  let total: number,
    fields: LibraryItemsField[],
    letters: LibraryItemsLetter[],
    rows: Row[],
    end: number;
  if (member.source === local) {
    const data = await fetchLibraryItems(req, signal);
    total = data.total;
    fields = data.facets.fields ?? [];
    letters = data.letters;
    end = start + data.items.length;
    rows = data.items
      .map((item, i) => ({ item, position: start + i }))
      .filter(({ item }) => !item.locked && (!item.libraryID || item.libraryID === member.id));
  } else {
    const { sort, direction, fieldFilters, facetFields, query } = libraryItemsVariables(req);
    const data = await readRemote(member, "browse", signal, {
      q: String(query ?? ""),
      offset: String(start),
      value: JSON.stringify({ sort, direction, fieldFilters, facetFields }),
    });
    total = data.total;
    fields = data.fields ?? [];
    letters = data.letters ?? [];
    end = data.next ?? Math.min(total, start + size);
    rows = data.items.flatMap((item: SourceItem & { position?: number }, i: number) => {
      const position = item.position ?? start + i;
      return !item.locked && item.libraryID === member.id && position >= start && position < end
        ? [{ item, position }]
        : [];
    });
  }
  if (
    !Number.isSafeInteger(total) ||
    total < 0 ||
    total > 1000000 ||
    !Number.isSafeInteger(end) ||
    end > start + size ||
    (end <= start && start < total)
  )
    throw Error("Invalid song page");
  return {
    total,
    letters,
    fields,
    start,
    end: back ? at : end,
    rows: back ? rows.filter((r) => r.position < at).reverse() : rows,
  };
}
function identity(member: Member, item: SourceItem) {
  return /^media-(sha256-|sample1-[a-f0-9]{17}$)/.test(item.id)
    ? item.id
    : JSON.stringify([memberKey(member), item.id]);
}
function preferred(member: Member, previous?: SongCopy) {
  return (
    !previous ||
    member.source === local ||
    (previous.member.mode === "browse" && member.mode !== "browse")
  );
}
function indexes(infos: Info[]) {
  const jumps = new Map<number, number[]>();
  const initials = new Set(infos.flatMap((info) => info.letters.map((l) => l.letter)));
  const letters = Array.from(initials, (letter) => {
    const vector = infos.map(
      (info) =>
        info.letters.find((l) => l.letter === letter)?.offset ??
        info.letters.find((l) => l.letter > letter)?.offset ??
        info.total,
    );
    const offset = sum(vector);
    jumps.set(offset, vector);
    return {
      letter,
      offset,
      count: Math.max(
        ...infos.map((info) => info.letters.find((l) => l.letter === letter)?.count ?? 0),
      ),
    };
  }).sort((a, b) => a.offset - b.offset);
  const facets = new Map<string, Map<string, number>>();
  for (const info of infos)
    for (const f of info.fields) {
      const values = facets.get(f.field) ?? new Map<string, number>();
      f.values.forEach((v, i) => values.set(v, Math.max(values.get(v) ?? 0, f.counts[i] ?? 0)));
      facets.set(f.field, values);
    }
  const fields = Array.from(facets, ([field, values]) => ({
    field,
    values: [...values.keys()],
    counts: [...values.values()],
  }));
  return { letters, jumps, fields };
}

// The cursor records how many raw rows each server has contributed, not
// how many distinct songs are visible. Never advance past an unread head.
export function songCatalog(
  members: Member[],
  locale: string,
  onPlay: (copy: SongCopy) => void,
  onFailed: (names: string[]) => void,
): SongCatalog {
  const sources = new WeakMap<SourceItem, SongCopy>();
  // A later host copy can enable Add for singer, but must never redirect
  // an explicit choice of an already displayed server.
  const preferredRows = new WeakMap<SourceItem, SongCopy>();
  const options = new WeakMap<SourceItem, SongCopy[]>();
  const initials = new WeakMap<SourceItem, string>();
  let current:
    | {
        key: string;
        infos: Info[];
        index: ReturnType<typeof indexes>;
        failed: string[];
        pages: RetainedPage[];
      }
    | undefined;
  return {
    supportsPlaySort: members.length === 1 && members[0].source === local,
    supportsAddedSort: members.length === 1,
    choices: (item) =>
      (options.get(item) ?? []).filter(
        ({ member, item }) =>
          !item.locked &&
          (member.source === local || member.mode === "direct" || member.mode === "fallback"),
      ),
    copy: (item) => preferredRows.get(item) ?? sources.get(item),
    letter: (item) => initials.get(item),
    play: (item) => {
      const copy = sources.get(item);
      if (copy) onPlay(copy);
    },
    async read(request, signal = new AbortController().signal, step) {
      signal.throwIfAborted();
      const key = JSON.stringify([request.state, request.fieldSort, request.fieldFilters]);
      const previous = current?.key === key ? current : undefined;
      const back = !!step?.back;
      const at = step?.at ?? previous?.index.jumps.get(request.offset) ?? members.map(() => 0);
      const failed: string[] = [];
      const batches = await Promise.all(
        members.map(async (member, i) => {
          const info = previous?.infos[i];
          const offset = at[i];
          if (info && (back ? offset === 0 : offset >= info.total))
            return { ...info, start: offset, end: offset, rows: [] };
          try {
            return await page(member, request, signal, offset, back);
          } catch (error) {
            if (previous || signal.aborted) throw error;
            failed.push(member.source);
            return { total: 0, letters: [], fields: [], start: 0, end: 0, rows: [] };
          }
        }),
      );
      signal.throwIfAborted();
      if (failed.length === members.length) throw Error("No readable libraries");
      const infos =
        previous?.infos ??
        batches.map(({ total, letters, fields }) => ({ total, letters, fields }));
      const index = previous?.index ?? indexes(infos);
      if (!previous) onFailed(failed);
      // Match only against rows that remain in the mounted window.
      // A copy outside it must be reachable when its own page is loaded.
      const pages =
        step && previous
          ? previous.pages.filter((page) =>
              (back ? page.before : page.after).every((offset, i) =>
                back ? offset >= at[i] : offset <= at[i],
              ),
            )
          : [];
      if (pages.length >= SONG_WINDOW_PAGES) {
        if (back) pages.pop();
        else pages.shift();
      }
      const retained = new Map(pages.flatMap((p) => [...p.rows]));
      const ordered = !!request.fieldSort || request.state.sort === "title";
      const artist = (item: SourceItem) =>
        item.subtitle ? displayString(item.subtitle, locale).trim().toLowerCase() : "";
      const compare = (a: Row, b: Row) => {
        if (!ordered) return a.position - b.position;
        const sign = request.state.direction === "desc" ? -1 : 1;
        if (request.fieldSort) {
          const x = artist(a.item),
            y = artist(b.item);
          if (!x || !y) return x ? -1 : y ? 1 : compareTitles(a.item, b.item);
          if (x !== y) return sign * (x < y ? -1 : 1);
        }
        return sign * compareTitles(a.item, b.item);
      };
      const cursor = [...at],
        used = batches.map(() => 0);
      const picks = new Map<string, SongCopy>();
      // Keep the bounded page of distinct grants behind each displayed row.
      const alternatives = new Map<string, SongCopy[]>();
      while (picks.size < size) {
        let best = -1;
        let exhausted = false;
        for (let i = 0; i < batches.length; i++) {
          const b = batches[i],
            row = b.rows[used[i]];
          if (!row) {
            cursor[i] = back ? b.start : b.end;
            if (back ? b.start > 0 : b.end < b.total) exhausted = true;
            continue;
          }
          if (best < 0 || compare(row, batches[best].rows[used[best]]) * (back ? -1 : 1) < 0)
            best = i;
        }
        if (best < 0 || exhausted) break;
        const head = batches[best].rows[used[best]];
        const id = identity(members[best], head.item);
        for (let i = 0; i < batches.length; i++) {
          const row = batches[i].rows[used[i]];
          if (!row || identity(members[i], row.item) !== id) continue;
          used[i]++;
          cursor[i] = row.position + (back ? 0 : 1);
          const earlier = retained.get(id);
          const copy = { member: members[i], item: row.item };
          const choices = (earlier ? options.get(earlier) : alternatives.get(id)) ?? [];
          if (!choices.some((c) => memberKey(c.member) === memberKey(copy.member)))
            choices.push(copy);
          alternatives.set(id, choices);
          sources.set(row.item, copy);
          if (earlier) {
            if (preferred(copy.member, preferredRows.get(earlier) ?? sources.get(earlier)))
              preferredRows.set(earlier, copy);
            continue;
          }
          if (preferred(members[i], picks.get(id))) {
            picks.set(id, copy);

            const letter = infos[i].letters.findLast((l) => l.offset <= row.position)?.letter;
            if (letter) initials.set(row.item, letter);
          }
        }
      }
      const before = back ? cursor : at,
        after = back ? at : cursor;
      const more = after.some((n, i) => n < infos[i].total);
      const items = Array.from(picks.values(), (copy) => {
        const choices = alternatives.get(identity(copy.member, copy.item)) ?? [];
        options.set(copy.item, choices);
        return copy.item;
      });
      if (back) items.reverse();
      const loaded = {
        before,
        after,
        rows: new Map(Array.from(picks, ([id, copy]) => [id, copy.item])),
      };
      if (back) pages.unshift(loaded);
      else pages.push(loaded);
      current = { key, infos, index, failed: previous?.failed ?? failed, pages };
      const complete =
        pages[0].before.every((n) => n === 0) &&
        pages[pages.length - 1].after.every((n, i) => n >= infos[i].total);
      const estimated = infos.filter((i) => i.total).length > 1 && !complete;
      const count = retained.size + items.length;
      const total = complete ? count : Math.max(count, ...infos.map((i) => i.total));
      return {
        items,
        total,
        letters: index.letters,
        dates: [],
        facets: { groupings: [], decades: [], qualities: [], fields: index.fields },
        cursor: { before, after, more, estimated },
      };
    },
  };
}
