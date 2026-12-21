import { useEffect, useState } from "react";
import { type Entry, local, type Member, memberKey, peer } from "@/lib/circleDirectory";
import { fetchCollections } from "@/lib/graphql";
import type { DisplayString } from "@/lib/graphql/types";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import {
  DEFAULT_BROWSE_STATE,
  fetchLibraryItems,
  type LibraryItemsGrouping,
} from "./libraryBrowse";
import { fetchLibraryFolder } from "./libraryFolders";

type IndexName = "categories" | "collections";
type Selection = {
  index: IndexName | "shelf" | "containers" | "folders";
  role?: string;
  search?: string;
  offset?: number;
  part?: string;
  section?: string;
  value: string;
  kind: string;
  memberCount?: number;
};
export type IndexedMember = Member & { selection: Selection };
type Choice = {
  key: string;
  name: string;
  kind: string;
  title?: DisplayString;
  targets: IndexedMember[];
};
type Directory = {
  groupings?: LibraryItemsGrouping[] | null;
  collections?: {
    id: string;
    name: string;
    memberCount: number;
    private?: boolean;
    sharedWithMe?: boolean;
    trashedAt?: string;
  }[];
};
type Report = { member: Member; directory: Directory };
const normalize = (value: string) =>
  value.trim().normalize("NFC").replace(/\s+/g, " ").toLowerCase();

export async function readRemote(
  member: Member,
  index: Selection["index"] | "browse" | "library" | "related" | "station" | "preset",
  signal: AbortSignal,
  params: Record<string, string> = {},
) {
  const url = new URLSearchParams({ library: member.id, index, ...params });
  const response = await fetch(peer(member.source).prefix + "/catalog?" + url, {
    signal,
    cache: "no-store",
  });
  if (!response.ok) throw Error("Index unavailable");
  const data = await response.json();
  if (data.index !== index || data.library !== member.id || data.plugin !== member.pluginID)
    throw Error("Wrong catalog scope");
  return data;
}

async function directory(
  member: Member,
  index: IndexName,
  signal: AbortSignal,
): Promise<Directory> {
  if (member.source !== local) return readRemote(member, index, signal);
  if (index === "collections") return { collections: await fetchCollections(member.id) };
  const page = await fetchLibraryItems(
    { libraryID: member.id, state: DEFAULT_BROWSE_STATE, limit: 1, offset: 0 },
    signal,
  );
  return { groupings: page.facets.groupings };
}

export function mergeIndexes(reports: Report[], index: IndexName) {
  const map = new Map<string, Choice>();
  for (const { member, directory } of reports) {
    function add(name: string, selection: Selection, title?: DisplayString, isolated = false) {
      if (!name.trim()) return;
      const kind = selection.kind;
      const key = JSON.stringify([
        kind,
        normalize(name),
        ...(isolated ? [memberKey(member), selection.value] : []),
      ]);
      const choice = map.get(key) ?? { key, name, kind, title, targets: [] as IndexedMember[] };
      if (
        !choice.targets.some(
          (m) => memberKey(m) === memberKey(member) && m.selection.value === selection.value,
        )
      )
        choice.targets.push({ ...member, selection });
      map.set(key, choice);
    }
    if (index === "collections") {
      for (const c of directory.collections ?? []) {
        if (c.trashedAt) continue;
        const personal = !!(c.private || c.sharedWithMe);
        if (personal && member.source !== local) continue;
        add(
          c.name,
          { index, kind: "", value: c.id, memberCount: c.memberCount },
          undefined,
          personal,
        );
      }
    } else
      for (const group of directory.groupings ?? []) {
        for (const value of group.values ?? [])
          add(value, { index, kind: group.kind, value }, group.title);
      }
  }
  return [...map.values()].sort((a, b) =>
    a.name.localeCompare(b.name, undefined, { numeric: true }),
  );
}

export function useCatalogIndex(tab: string, members: Member[], bucket: string | null) {
  const index = tab === "collections" || tab === "categories" ? tab : undefined;
  const [attempt, retry] = useState(0);
  const scope = JSON.stringify([index, index ? members : [], attempt]);
  const [read, set] = useState<{ scope: string; choices: Choice[]; failed: string[] }>();
  useEffect(() => {
    if (!index) return;
    const controller = new AbortController();
    void Promise.all(
      members.map(async (member) => {
        try {
          return { member, directory: await directory(member, index, controller.signal) };
        } catch {
          return { member, directory: null };
        }
      }),
    ).then((results) => {
      if (controller.signal.aborted) return;
      const reports = results.flatMap(({ member, directory }) =>
        directory ? [{ member, directory }] : [],
      );
      set({
        scope,
        choices: mergeIndexes(reports, index),
        failed: results.filter((r) => !r.directory).map((r) => r.member.source),
      });
    });
    return () => controller.abort();
  }, [scope]);
  const current = read?.scope === scope ? read : undefined;
  const choices = current?.choices ?? [];
  return {
    index,
    choices,
    selected: choices.find((c) => c.key === bucket),
    pending: !!index && !current,
    failed: current?.failed ?? [],
    retry: () => retry((n) => n + 1),
  };
}
export type CatalogIndex = ReturnType<typeof useCatalogIndex>;

export async function indexedPage(
  m: IndexedMember,
  offset: number,
  limit: number,
  signal: AbortSignal,
) {
  const { index, kind, value, memberCount } = m.selection;
  let items: Entry[], more: boolean, folders: string[] | undefined;
  if (m.source !== local) {
    const data = await readRemote(m, index, signal, {
      kind,
      ...(value ? { value } : {}),
      role: m.selection.role ?? "",
      ...(m.selection.search ? { q: m.selection.search } : {}),
      offset: String(m.selection.offset ?? offset),
      ...(m.selection.part ? { part: m.selection.part, start: String(offset) } : {}),
    });
    folders = data.folders;
    items = data.items.filter((i: Entry) => i.libraryID === m.id);
    more = data.more === true;
  } else if (index === "folders") {
    const trail: string[] = JSON.parse(value);
    let path = "";
    for (const name of trail) {
      const page = await fetchLibraryFolder({ libraryID: m.id, path, offset: 0, limit: 1 }, signal);
      const choices = page.folders.filter((f) => f.name === name);
      if (choices.length !== 1) throw Error("Unknown folder");
      path = choices[0].path;
    }
    const page = await fetchLibraryFolder({ libraryID: m.id, path, offset, limit }, signal);
    folders = page.folders.map((f) => f.name);
    items = page.items.filter((i) => !i.locked).map((i) => ({ ...i, libraryID: m.id }));
    more = page.total > offset + limit;
  } else if (index === "shelf" || index === "containers") {
    const data = await fetchSourceItems(
      {
        libraryID: m.id,
        kind: index === "containers" ? "entity-media" : kind,
        entityID: m.selection.part ?? "",
        fieldFilters: null,
        offset,
        limit: limit + 1,
      },
      signal,
    );
    items = data.slice(0, limit).filter((i) => !i.locked && i.libraryID === m.id);
    more = data.length > limit;
  } else if (index === "categories") {
    const data = await fetchLibraryItems(
      {
        libraryID: m.id,
        state: { ...DEFAULT_BROWSE_STATE, groups: { [kind]: value } },
        offset,
        limit,
      },
      signal,
    );
    items = data.items
      .filter((i) => !i.locked && (!i.libraryID || i.libraryID === m.id))
      .map((i) => ({ ...i, libraryID: m.id }));
    more = offset + limit < data.total;
  } else {
    const data = await fetchSourceItems(
      {
        libraryID: m.id,
        kind: "collection",
        value,
        entityID: "",
        fieldFilters: null,
        offset,
        limit,
      },
      signal,
    );
    items = data.filter((i) => !i.locked && i.libraryID === m.id);
    more = offset + limit < (memberCount ?? 0);
  }
  return {
    folders,
    items: items.map((item) => ({ item, source: m.source, mode: m.mode, libraryTitle: m.title })),
    more,
  };
}
