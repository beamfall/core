import { useEffect, useState } from "react";
import { local, type Member, memberKey, peer } from "@/lib/circleDirectory";
import { fetchEntity, fetchSourceItems } from "@/lib/graphql/viewer";
import { keepPage, type Numbered } from "./browseWindow";
import { type IndexedMember, indexedPage, readRemote } from "./catalogIndexes";
import { DEFAULT_BROWSE_STATE } from "./libraryBrowse";
import { fetchLibraryEntities } from "./libraryViews";

type Card = { id: string; title: string; year?: number };
type Parent = { member: Member; card: Card; offset: number; search?: string };
type Group = { key: string; title: string; image: string; copies: Parent[] };
type Parts = { key: string; title: string; targets: IndexedMember[] };
const normalize = (s: string) => s.trim().normalize("NFC").replace(/\s+/g, " ").toLowerCase();
const pageSize = 36;
export function mergeContainers(entries: Parent[], kind: string, role = "", singlePeer = false) {
  const groups = new Map<string, Group>();
  for (const copy of entries) {
    const { member, card, offset } = copy;
    if (!card.id || !card.title?.trim()) continue;
    const key = singlePeer
      ? JSON.stringify([kind, card.id])
      : JSON.stringify([kind, normalize(card.title), card.year || null]);
    const image =
      member.source === local
        ? "/api/entity/artwork/" + encodeURIComponent(card.id) + "/poster"
        : peer(member.source).prefix +
          "/catalog?" +
          new URLSearchParams({
            library: member.id,
            index: "containers",
            kind,
            offset: String(offset),
            value: card.id,
            art: "1",
            ...(copy.search ? { q: copy.search } : {}),
            role,
          });
    const group = groups.get(key) ?? { key, title: card.title, image, copies: [] as Parent[] };
    if (member.source === local) group.image = image;
    group.copies.push(copy);
    groups.set(key, group);
  }
  return [...groups.values()].sort((a, b) =>
    a.title.localeCompare(b.title, undefined, { numeric: true }),
  );
}
async function page(
  member: Member,
  kind: string,
  offset: number,
  signal: AbortSignal,
  role: string,
  search: string,
) {
  if (member.source === local) {
    if (role) {
      const data = await fetchSourceItems(
        {
          kind: "entity-items",
          entityKind: kind,
          creditRole: role,
          libraryID: member.id,
          entityID: "",
          fieldFilters: null,
          offset,
          limit: pageSize + 1,
        },
        signal,
      );
      return {
        cards: data.slice(0, pageSize).filter((i) => !i.locked && i.libraryID === member.id),
        more: data.length > pageSize,
      };
    }
    const data = await fetchLibraryEntities(
      {
        libraryID: member.id,
        kind,
        offset,
        limit: pageSize,
        ...(search ? { state: { ...DEFAULT_BROWSE_STATE, query: search } } : {}),
      },
      signal,
    );
    return { cards: data.items.filter((i) => !i.locked), more: data.total > offset + pageSize };
  }
  const data = await readRemote(member, "containers", signal, {
    kind,
    role,
    ...(search ? { q: search } : {}),
    offset: String(offset),
  });
  if (search && data.search !== search) throw Error("Peer does not support directory search");
  return { cards: data.cards as Card[], more: data.more === true };
}
async function children(copy: Parent, kind: string, signal: AbortSignal): Promise<Card[]> {
  const { member, offset, card } = copy;
  if (member.source !== local)
    return (
      await readRemote(member, "containers", signal, {
        kind,
        offset: String(offset),
        value: card.id,
        ...(copy.search ? { q: copy.search } : {}),
      })
    ).cards;
  const data = await fetchEntity(card.id, signal);
  if (!data) throw Error("Unavailable");
  return (
    data.relatedEntities?.flatMap((g) =>
      g.direction === "child" && g.archetype === "container"
        ? g.items.filter((i) => !i.locked)
        : [],
    ) ?? []
  );
}
type Report = { entries: Parent[]; more: boolean };
type State = {
  base: string;
  pages: Numbered<{ reports: Report[] }>[];
  scope: string;
  groups: Group[];
  parts: Parts[];
  match?: Group;
  related: IndexedMember[];
  more: boolean;
  failed: string[];
};
export function useContainers(
  kind: string,
  members: Member[],
  parent: string | null,
  part: string | null,
  role = "",
  offsets: string[] = [],
  search = "",
  expandMatch = false,
  singlePeer = false,
) {
  const [attempt, retry] = useState(0);
  // Fetch all children once per parent. The current part selects targets below
  // on every render, and usePages keys its track request by those targets.
  const base = JSON.stringify([
    kind,
    role,
    members,
    parent,
    offsets,
    search,
    expandMatch,
    singlePeer,
  ]);
  const [window, setWindow] = useState({ base, number: 0, back: false });
  if (base !== window.base) setWindow({ base, number: 0, back: false });
  const { number, back } = window;
  const scope = JSON.stringify([base, number, back, attempt]);
  const [result, set] = useState<State>();
  useEffect(() => {
    if (!kind) return;
    const ac = new AbortController();
    const failed = new Set<string>();
    async function run() {
      const reports = await Promise.all(
        members.map(async (member, memberIndex) => {
          const entries: Parent[] = [];
          let more = true;
          try {
            const requested = Number(offsets[memberIndex] ?? 0);
            const offset =
              parent &&
              Number.isSafeInteger(requested) &&
              requested >= 0 &&
              requested <= 1_000_000 &&
              requested % pageSize === 0
                ? requested
                : number * pageSize;
            const prior = result?.base === base ? result.pages.at(-1) : undefined;
            if (!back && prior?.number === number - 1 && !prior?.reports[memberIndex]?.more)
              return { entries, more: false };
            const data = await page(member, kind, offset, ac.signal, role, search);
            entries.push(...data.cards.map((card) => ({ member, card, offset, search })));
            more = data.more;
          } catch {
            failed.add(member.source);
            more = false;
          }
          return { entries, more };
        }),
      );
      if (ac.signal.aborted) return;
      const pages = keepPage(result?.base === base ? result.pages : [], { reports, number }, back);
      const groups = mergeContainers(
        pages.flatMap((p) => p.reports.flatMap((r) => r.entries)),
        kind,
        role,
        singlePeer,
      );
      // Expand only an unambiguous name. A substring can match many unrelated
      // artists and must never trigger one detail request per card.
      const matches =
        expandMatch && search ? groups.filter((g) => normalize(g.title) === normalize(search)) : [];
      const candidate = matches.length === 1 ? matches[0] : undefined;
      // Two different people with the same name on one server are ambiguous.
      const match =
        candidate &&
        (!parent || candidate.key === parent) &&
        new Set(candidate.copies.map((c) => memberKey(c.member))).size === candidate.copies.length
          ? candidate
          : undefined;
      const chosen = match ?? groups.find((g) => g.key === parent);
      const related: IndexedMember[] = [];
      const map = new Map<string, Parts>();
      if (chosen) {
        const lists = await Promise.all(
          chosen.copies.map(async (copy) => {
            try {
              return role ? [] : await children(copy, kind, ac.signal);
            } catch {
              failed.add(copy.member.source);
              return null;
            }
          }),
        );
        if (ac.signal.aborted) return;
        chosen.copies.forEach(({ member, offset, card }, i) => {
          const target = (part: string): IndexedMember => ({
            ...member,
            selection: { index: "containers", search, role, kind, value: card.id, offset, part },
          });
          if (match) related.push(target(card.id));
          const list = lists[i];
          if (!list) return;
          for (const child of list.length ? list : [card]) {
            const key = list.length ? (singlePeer ? child.id : normalize(child.title)) : "";
            const p = map.get(key) ?? { key, title: child.title, targets: [] as IndexedMember[] };
            p.targets.push(target(child.id));
            map.set(key, p);
          }
        });
      }
      set({
        base,
        pages,
        scope,
        groups,
        match,
        related,
        parts: [...map.values()],
        failed: [...failed],
        more: pages.at(-1)?.reports.some((r) => r.more) ?? false,
      });
    }
    void run();
    return () => ac.abort();
  }, [scope]);
  const current = result?.base === base ? result : undefined;
  const groups = current?.groups ?? [],
    parts = current?.parts ?? [];
  return {
    groups,
    parts,
    chosen: groups.find((g) => g.key === parent),
    match: current?.match,
    targets:
      current?.match && (!parent || !part)
        ? current.related
        : ((part ? parts.find((p) => p.key === part) : parts[0])?.targets ?? []),
    pending: !!kind && current?.scope !== scope,
    failed: current?.failed ?? [],
    retry: () => retry((n) => n + 1),
    more: current?.more,
    load: () => setWindow({ base, number: (current?.pages.at(-1)?.number ?? 0) + 1, back: false }),
    earlier: !!current?.pages[0]?.number,
    previous: () => setWindow({ base, number: (current?.pages[0]?.number ?? 1) - 1, back: true }),
  };
}
export type Containers = ReturnType<typeof useContainers>;

// A related container may have only hidden, unavailable or removed media.
// Confirm one visible item before linking it. Bound both the number of
// concurrent lookups and the number of relationships checked per step.
export function useRelatedAlbums(containers: Containers) {
  const parts = containers.match ? containers.parts : undefined;
  const [checked, setChecked] = useState<{
    parts?: Parts[];
    end: number;
    visible: Parts[];
    failed: boolean;
  }>({ end: 0, visible: [], failed: false });
  const [batch, setBatch] = useState({ parts, number: 1 });
  const number = batch.parts === parts ? batch.number : 1;
  const end = Math.min(number * 12, parts?.length ?? 0);
  const current = parts && checked.parts === parts ? checked : undefined;
  const start = current?.end ?? 0;
  useEffect(() => {
    if (!parts || start >= end) return;
    const ac = new AbortController();
    const entries = parts;
    const visible = new Set<Parts>();
    let failed = false;
    let cursor = start;
    async function worker() {
      while (cursor < end && !ac.signal.aborted) {
        const p = entries[cursor++];
        if (!p.key) continue;
        for (const target of p.targets) {
          if (ac.signal.aborted) return;
          try {
            const page = await indexedPage(target, 0, 1, ac.signal);
            if (page.items.length > 0) {
              visible.add(p);
              break;
            }
          } catch {
            failed = true;
          }
        }
      }
    }
    void Promise.all([worker(), worker()]).then(() => {
      if (ac.signal.aborted) return;
      setChecked({
        parts,
        end,
        failed: failed || !!current?.failed,
        visible: [
          ...(current?.visible ?? []),
          ...parts.slice(start, end).filter((p) => visible.has(p)),
        ],
      });
    });
    return () => ac.abort();
  }, [parts, start, end, current]);
  return {
    items: current?.visible ?? [],
    failed: current?.failed,
    pending: start < end,
    more: end < (parts?.length ?? 0),
    load: () => setBatch({ parts, number: number + 1 }),
  };
}
