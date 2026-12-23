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
type LinkedSong = { source: string; item: SourceItem };
export const SONG_WINDOW_PAGES = 3;
type RetainedPage = { before: number[]; after: number[]; rows: Map<string, SourceItem> };
/** `from` is the last page shown, as a later read may have failed or gone unused. */
export type SongStep = { at: number[]; back: boolean; from?: Pick<SongPage, "loaded"> };
/** A letter's offset, with the rows that puts before it in each library. */
export type SongLetter = LibraryItemsLetter & { at?: number[] };
export type SongPage = Omit<LibraryItemsPage, "letters"> & {
  letters: SongLetter[];
  cursor?: { before: number[]; after: number[]; more: boolean; estimated: boolean };
  /** Songs had been removed, so this page replaces the loaded ones instead of joining them. */
  reset?: boolean;
  loaded?: Loaded;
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
type Info = {
  total: number;
  letters: LibraryItemsLetter[];
  fields: LibraryItemsField[];
  /** Unreadable from the start, so left out until the songbook reopens. */
  failed?: boolean;
};
/** What the catalog knew once a page was read, for the reads that follow it. */
type Loaded = {
  key: string;
  infos: Info[];
  index: ReturnType<typeof indexes>;
  failed: string[];
  pages: RetainedPage[];
};
type Row = { item: SourceItem; position: number };
type Batch = Info & { rows: Row[]; start: number; end: number };
const sum = (values: number[]) => values.reduce((a, b) => a + b, 0);
const size = LIBRARY_BROWSE_PAGE;
/**
 * How many pages with nothing to show one read moves past, as when hides empty
 * them. Bounded so a mostly hidden library is not read through in one go.
 */
export const SONG_SKIP_PAGES = 10;

type Counted = { total: number; letters: LibraryItemsLetter[] };
/** At least how many songs a library lost between two reads. */
export function songsRemoved(before: Counted, now: Counted) {
  const left = new Map(now.letters.map((l) => [l.letter, l.count]));
  const gone = before.letters.map((l) => Math.max(0, l.count - (left.get(l.letter) ?? 0)));
  return Math.max(0, before.total - now.total, sum(gone));
}
/**
 * Where to reload after songs were removed. Any of them may have come before
 * the cursor, so step back that far, and a little more to keep the reader's place.
 */
export function resumeAt(offset: number, removed: number) {
  return Math.max(0, offset - removed - size / 2);
}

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
      at: vector,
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
  hidden?: (copies: LinkedSong[], signal: AbortSignal) => Promise<Set<LinkedSong>>,
): SongCatalog {
  const sources = new WeakMap<SourceItem, SongCopy>();
  // A later host copy can enable Add for singer, but must never redirect
  // an explicit choice of an already displayed server.
  const preferredRows = new WeakMap<SourceItem, SongCopy>();
  const options = new WeakMap<SourceItem, SongCopy[]>();
  const initials = new WeakMap<SourceItem, string>();
  let current: Loaded | undefined;
  /** The page without the linked songs this profile hides. Local pages omit them already. */
  async function visible(member: Member, batch: Batch, signal: AbortSignal): Promise<Batch> {
    if (!hidden || member.source === local || !batch.rows.length) return batch;
    const copies = batch.rows.map(({ item }) => ({ source: member.source, item }));
    const muted = await hidden(copies, signal);
    return { ...batch, rows: batch.rows.filter((_, i) => !muted.has(copies[i])) };
  }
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
    read: (request, signal = new AbortController().signal, step) => load(request, signal, step),
  };
  async function load(
    request: LibraryItemsRequest,
    signal: AbortSignal,
    step?: SongStep,
    resume?: number[],
    skipped?: { from: number[]; pages: number; opening: boolean },
  ): Promise<SongPage> {
    signal.throwIfAborted();
    const key = JSON.stringify([request.state, request.fieldSort, request.fieldFilters]);
    const known = step?.from?.loaded ?? current;
    const previous = known?.key === key ? known : undefined;
    // Nothing is on screen yet, so a library that fails is left out rather than failing the read.
    const opening = skipped?.opening ?? !previous;
    const back = !!step?.back;
    const at =
      resume ?? step?.at ?? previous?.index.jumps.get(request.offset) ?? members.map(() => 0);
    const failed = previous ? [...previous.failed] : [];
    const batches = await Promise.all(
      members.map(async (member, i) => {
        const info = previous?.infos[i];
        const offset = at[i];
        const spent = info && {
          done: back ? offset === 0 : offset >= info.total,
          batch: { ...info, start: offset, end: offset, rows: [] },
        };
        // A jump reads even a spent library, which may have grown since.
        if (spent && (info.failed || (step && spent.done))) return spent.batch;
        try {
          return await visible(member, await page(member, request, signal, offset, back), signal);
        } catch (error) {
          if (signal.aborted) throw error;
          if (spent?.done) return spent.batch;
          if (!opening) throw error;
          failed.push(member.source);
          return {
            total: 0,
            letters: [],
            fields: [],
            failed: true,
            start: 0,
            end: 0,
            rows: [],
          };
        }
      }),
    );
    signal.throwIfAborted();
    if (failed.length === members.length) throw Error("No readable libraries");
    // Facets come only with the first read, but a library can shrink or grow
    // while open. A stale total or letter would lead to songs no longer there.
    const infos = batches.map(({ total, letters, fields, failed }: Batch, i) => ({
      total,
      letters,
      failed,
      fields: failed ? [] : (previous?.infos[i].fields ?? fields),
    }));
    const index = indexes(infos);
    if (opening) onFailed(failed);
    const removed = infos.map((info, i) =>
      previous && !info.failed ? songsRemoved(previous.infos[i], info) : 0,
    );
    // The page starts where the first read did, so paging back covers what it skipped.
    const from = skipped?.from ?? at;
    if (step && removed.some((n) => n > 0)) {
      const target = from.map((n, i) => resumeAt(n, removed[i]));
      // Several libraries stay in step only where a letter starts in each.
      const start =
        infos.filter((info) => info.total).length < 2
          ? target
          : index.letters.findLast((l) => l.at.every((n, i) => n <= target[i]))?.at;
      const page = await load(request, signal, undefined, start ?? members.map(() => 0));
      return { ...page, reset: true };
    }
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
    const skips = skipped?.pages ?? 0;
    if (
      !picks.size &&
      skips < SONG_SKIP_PAGES &&
      cursor.some((n, i) => (back ? n > 0 : n < infos[i].total))
    ) {
      const loaded = { key, infos, index, failed, pages };
      const next = { at: cursor, back, from: { loaded } };
      return load(request, signal, next, undefined, { from, pages: skips + 1, opening });
    }
    const before = back ? cursor : from,
      after = back ? from : cursor;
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
    current = { key, infos, index, failed, pages };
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
      loaded: current,
    };
  }
}
