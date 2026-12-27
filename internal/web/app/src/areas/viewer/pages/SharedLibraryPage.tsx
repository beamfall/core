import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Navigate, useParams, useSearchParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { InlineAlert, PageContainer } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { getExpectedProfile, getIdentityEpochSignal } from "@/lib/api";
import {
  type Catalog,
  type Entry,
  enabled,
  local,
  type Member,
  memberKey,
  mergedLibraries,
  peers,
  readPeer,
  resolveBinding,
  useDirectory,
} from "@/lib/circleDirectory";
import { type Section, type SourceItemEngagement } from "@/lib/graphql/types";
import { fetchSourceItems } from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { useSession } from "@/lib/session";
import { useEngagementEpoch } from "../actions/engagementSync";
import { PersonalControls, usePersonal } from "../actions/SourceActions";
import { LibrarySearchProvider } from "../components/LibraryBrowseToolbar";
import { useLibraryViewMode } from "../components/LibraryDisplayToggle";
import { CopyButton } from "../components/VideoCopies";
import { ViewerActions } from "../components/ViewerActions";
import { browsePages, keepPage } from "../lib/browseWindow";
import {
  type IndexedMember,
  indexedPage,
  readRemote,
  useCatalogIndex,
} from "../lib/catalogIndexes";
import { alternateKey, sampleKey } from "../lib/catalogMatch";
import { drainHistory, useMatchingCard } from "../lib/circleHistory";
import { parseBrowseState } from "../lib/libraryBrowse";
import { libraryPresentation } from "../lib/libraryPresentation";
import { type MediaTrackVersion, resumeProgress } from "../lib/mediaDetail";
import { useContainers } from "../lib/mergedContainers";
import { viewerCopy } from "../lib/personalState";
import {
  type CatalogPage,
  type CatalogQuery,
  combineIndexes,
  comparableState,
  compareCopies,
  covered,
  mergePage,
  ownerPage,
  supportsIndexedBrowse,
} from "../lib/sourceCatalog";
import { compareParts, entryKey, playbackPages } from "../lib/sourcePlayback";
import { formatDuration } from "../lib/trackList";
import {
  RequestedSearchParamsProvider,
  useRequestedSearchParams,
} from "../lib/useRequestedSearchParams";
import { longestFirst, videoKey } from "../lib/videoCopies";
import { distance, preferNearby } from "../lib/videoPreference";
import { newStartID, type StartTracks } from "../lib/watchQueue";
import { useSourceQueue } from "../player/SourceQueue";
import { Avatar, avatarKey, CircleCover, Player } from "./CirclesPage";
import { useLibraryViewPlan } from "./LibraryViews";
import { MediaDetailPage } from "./MediaDetailPage";
import {
  CatalogCard,
  MergedLibrary,
  SharedTracks,
  Shelf,
  useLibrarySelection,
} from "./MergedLibrary";

type Hit = { item: Entry; source: string; mode?: string; libraryTitle: string };
type Page = CatalogPage & { number?: number; folders?: string[]; failed?: boolean };

export function shelfTargets(sections: Section[], members: Member[]): IndexedMember[] {
  return sections.flatMap((section) => {
    const { kind, entityFilter, fieldFilters } = section.source ?? {};
    if (fieldFilters && Object.keys(fieldFilters).length) return [];
    const category = kind === "all-items" && entityFilter;
    if (kind === "all-items" && !category && section.kind !== "grid") return [];
    if (
      !category &&
      ![
        "recently-played",
        "recently-added",
        "continue-watching",
        "next-up",
        "most-played",
        "all-items",
      ].includes(kind)
    )
      return [];
    // Personal shelves may only be read from the current viewer's local profile.
    const owners =
      kind === "all-items" || kind === "recently-added"
        ? members
        : members.filter((member) => member.source === local);
    return owners.map(
      (member): IndexedMember => ({
        ...member,
        selection: {
          index: category ? "categories" : "shelf",
          section: section.id,
          kind: category ? category.kind : kind,
          value: category ? category.name : "",
        },
      }),
    );
  });
}
type Target = {
  selection?: IndexedMember["selection"];
  mode?: string;
  source: string;
  id: string;
  title: string;
  pluginID?: string | null;
};
function targetKey(m: Target) {
  return JSON.stringify([m.source, m.id, m.selection]);
}
const limit = 36;
async function pageFor(m: Target, q: string, offset: number, signal: AbortSignal): Promise<Page> {
  if (m.selection?.kind === "all-items" && m.selection.index === "shelf")
    return pageFor({ ...m, selection: undefined }, "", offset, signal);
  if (m.selection) return indexedPage(m as IndexedMember, offset, limit, signal);
  if (m.source === local) {
    const items = await fetchSourceItems(
      {
        kind: "all-items",
        query: q,
        libraryID: m.id,
        entityID: "",
        fieldFilters: null,
        limit: limit + 1,
        offset,
      },
      signal,
    );
    return {
      items: items
        .slice(0, limit)
        .filter((i) => !i.locked && i.libraryID === m.id)
        .map((item) => ({ item, source: local, libraryTitle: m.title })),
      more: items.length > limit,
    };
  }
  const data: Catalog = await readPeer(m.source, m.id, q, offset, signal);
  if (m.id && (!data.libraries[m.id] || data.libraries[m.id].pluginID !== m.pluginID))
    throw Error();
  return {
    items: data.items.flatMap((item) => {
      const l = data.libraries[item.libraryID ?? ""];
      if (!l || (m.id && l.id !== m.id)) return [];
      return [{ item, source: m.source, mode: l.mode, libraryTitle: l.title }];
    }),
    more: data.more,
  };
}

// A local match supplies viewer state, never a grant to its siblings.
// Container identifiers are meaningful only within the selected owner.
export function scopedTracks(hits: Hit[], selected: Hit[]) {
  return grouped(
    hits.filter(
      (h) =>
        h.item.mediaClass === "audio" &&
        selected.some(
          (copy) =>
            copy.source === h.source &&
            copy.item.libraryID === h.item.libraryID &&
            !!copy.item.container?.id &&
            copy.item.container.id === h.item.container?.id,
        ),
    ),
    false,
  ).sort(([a], [b]) => compareParts(a, b));
}

function contextLabel(item: Entry) {
  const ordinals = [item.sequence, item.index].filter((n) => n != null && n > 0).join(".");
  return [item.container?.title, ordinals].filter(Boolean).join(" · ");
}
function titleKey(hit: Hit) {
  return hit.item.id.startsWith("media-sha256-") ? hit.item.id : entryKey(hit);
}

// grouped() already chose the representative. Equivalent playable versions
// are displayed by proximity, without reordering the underlying grid row.
export function playbackOptions(row: Hit[], quality: (hit: Hit) => string | undefined) {
  return preferNearby(row, quality, (h) => distance(h.source));
}

export function grouped(hits: Hit[], sorted = true) {
  const map = new Map<string, Hit[]>();
  const byContent = new Map<string, string>();
  for (const hit of hits) {
    const key = videoKey(hit.item) ?? alternateKey(hit.item);
    if (key) byContent.set(sampleKey(hit.item) ?? titleKey(hit), key);
  }
  for (const hit of hits) {
    const identity = sampleKey(hit.item) ?? titleKey(hit);
    const key = byContent.get(identity) ?? identity;
    const row = map.get(key) ?? [];
    if (!row.some((h) => entryKey(h) === entryKey(hit))) row.push(hit);
    map.set(key, row);
  }
  for (const row of map.values())
    if (row.some((h) => videoKey(h.item))) row.sort((a, b) => longestFirst(a.item, b.item));
  if (!sorted) return [...map.values()];
  return [...map.values()].sort(([a], [b]) => {
    const left = a.item,
      right = b.item;
    return (
      (left.container?.title || left.title).localeCompare(
        right.container?.title || right.title,
        undefined,
        { numeric: true },
      ) ||
      (left.sequence ?? 0) - (right.sequence ?? 0) ||
      (left.index ?? 0) - (right.index ?? 0) ||
      left.title.localeCompare(right.title, undefined, { numeric: true })
    );
  });
}
export function nextPage(previous: Page[], action: "first" | "load" | "retry" | "previous") {
  if (action === "first") return 0;
  if (action === "retry") {
    const index = previous.findIndex((p) => p.failed);
    return index < 0 ? null : (previous[index].number ?? index);
  }
  if (previous.some((p) => p.failed)) return null;
  if (action === "previous") return previous[0]?.number ? previous[0].number - 1 : null;
  const last = previous.at(-1);
  const index = last?.number ?? previous.length - 1;

  return last?.more ? index + 1 : null;
}
function usePages(
  targets: Target[],
  term: string,
  selectedID?: string | null,
  browse?: CatalogQuery,
  playing?: string,
) {
  // Refresh native filters and progress on return to the grid. A save
  // must not remove an open detail or stop the stream reporting it.
  const epoch = useEngagementEpoch();
  const [revision, refresh] = useState(epoch);
  const localPages = targets.some((m) => m.source === local);
  useEffect(() => {
    if (localPages && !selectedID && !playing) refresh(epoch);
  }, [localPages, epoch, selectedID, playing]);
  const scope = JSON.stringify([targets, term, browse, localPages ? revision : 0]);
  const [request, dispatch] = useState<{ scope: string; action: "load" | "retry" | "previous" }>();
  const [result, setResult] = useState<{
    scope: string;
    pages: Record<string, (Page & { number: number })[]>;
  }>({
    scope: "",
    pages: {},
  });
  const pages = result.pages;
  const cursors = useRef<{ scope: string; at: number[][] }>({ scope: "", at: [] });

  const [pending, setPending] = useState(false);
  useEffect(() => {
    const action = request?.scope === scope ? request.action : "first";
    if (request && request.scope !== scope) {
      dispatch(undefined);
      return;
    }
    if (!targets.length) {
      setPending(false);
      setResult({ scope, pages: {} });
      return;
    }
    const ac = new AbortController();
    setPending(true);
    const timer = setTimeout(
      async () => {
        const next: typeof pages = result.scope === scope ? { ...pages } : {};
        const compare = browse && targets.length > 1 && compareCopies(browse.state);
        if (browse && compare) {
          const first = next[targetKey(targets[0])] ?? [];
          const number = nextPage(first, action);
          if (number === null) {
            setPending(false);
            return;
          }
          const at = cursors.current.scope === scope ? cursors.current.at : [targets.map(() => 0)];
          const offsets = at[number];
          let merged: Page[];
          try {
            const reads = await Promise.all(
              targets.map((m, i) => ownerPage(m as Member, browse, offsets[i], limit, ac.signal)),
            );
            if (ac.signal.aborted) return;
            const batch = mergePage(reads, offsets, limit, number, compare);
            at[number + 1] = batch.next;
            merged = batch.pages;
          } catch {
            if (ac.signal.aborted) return;
            merged = targets.map(() => ({ items: [], more: false, failed: true }));
          }
          cursors.current = { scope, at };
          targets.forEach((m, i) => {
            const key = targetKey(m);
            next[key] = keepPage(
              action === "first" ? [] : (next[key] ?? []),
              { ...merged[i], number },
              action === "previous" || (action === "retry" && first[0]?.number === number),
            );
          });
          setResult({ scope, pages: next });
          setPending(false);
          return;
        }
        await Promise.all(
          targets.map(async (m) => {
            const key = targetKey(m);
            const previous = next[key] ?? [];
            const count = nextPage(previous, action);
            if (count === null) return;
            let page: Page;
            try {
              page = browse
                ? await ownerPage(m as Member, browse, count * limit, limit, ac.signal)
                : await pageFor(m, term, count * limit, ac.signal);
            } catch {
              page = { items: [], more: false, failed: true };
            }
            if (ac.signal.aborted) return;
            next[key] = keepPage(
              action === "first" ? [] : previous,
              { ...page, number: count },
              action === "previous" || (action === "retry" && previous[0]?.number === count),
            );
            setResult({ scope, pages: { ...next } });
          }),
        );
        if (ac.signal.aborted) return;
        setPending(false);
      },
      action === "first" && term ? 160 : 0,
    );
    return () => {
      ac.abort();
      clearTimeout(timer);
    };
    // The serialized scope includes all source identities and the term. Results
    // arriving independently must not restart other in-flight reads.
  }, [scope, request]);
  // Keep previous hits while the query changes, but immediately drop any
  // source outside the selected or currently shared libraries.
  const groups = targets.map((m) => pages[targetKey(m)] ?? []);
  const hits = groups.flatMap((g, i) =>
    g.flatMap((p) =>
      covered(targets[i].pluginID) ? p.items.map((h) => viewerCopy(h, {})) : p.items,
    ),
  );
  if (browse && targets.length > 1) hits.sort((a, b) => (a.rank ?? 0) - (b.rank ?? 0));
  // Keep a selected title available while looking for alternate sources.
  const pinned = useRef<{ scope: string; id: string; hits: Hit[] } | undefined>(undefined);
  useEffect(() => {
    if (!selectedID || scope !== result.scope) {
      pinned.current = undefined;
      return;
    }
    const row = grouped(hits, false).find((row) => row.some((hit) => titleKey(hit) === selectedID));
    if (row) pinned.current = { scope, id: selectedID, hits: row };
  }, [scope, result, selectedID]);
  if (selectedID && pinned.current?.scope === scope && pinned.current.id === selectedID)
    for (const hit of pinned.current.hits)
      if (!hits.some((h) => entryKey(h) === entryKey(hit))) hits.push(hit);
  const failed = targets.filter((m) => pages[targetKey(m)]?.some((p) => p.failed));
  return {
    hits,
    indexes: browse
      ? combineIndexes(
          targets as Member[],
          groups.map((g) => g[0]),
        )
      : undefined,
    folders: groups.flatMap((g) => g[0]?.folders ?? []),
    shelfHits: (section: string) => {
      const lists = groups.flatMap((g, i) =>
        targets[i].selection?.section === section ? [g.flatMap((p) => p.items)] : [],
      );
      // Interleave ranked results so a full first page cannot crowd out another server.
      const hits: Hit[] = [];
      for (let i = 0; i < Math.max(0, ...lists.map((l) => l.length)); i++)
        for (const list of lists) if (list[i]) hits.push(list[i]);
      return hits;
    },
    targets,
    failed,
    // Appending another page does not invalidate the current playback choice.
    stale: result.scope !== scope,
    pending: !!targets.length && (pending || result.scope !== scope),
    more: groups.some((g) => g.at(-1)?.more && !g.some((p) => p.failed)),
    remaining: targets.filter((_, i) => groups[i]?.at(-1)?.more),
    pagesRead: Math.max(0, ...groups.map((g) => (g.at(-1)?.number ?? -1) + 1)),
    full: groups.some((g) => g.length >= browsePages),
    earlier: groups.some((g) => g[0]?.number && !g.some((p) => p.failed)),
    previous: () => dispatch({ scope, action: "previous" }),
    load: () => dispatch({ scope, action: "load" }),
    retry: () => dispatch({ scope, action: "retry" }),
  };
}
export function usePeerSearch(term: string) {
  const targets =
    enabled && term ? peers.map(({ name }) => ({ source: name, id: "", title: name })) : [];
  return usePages(targets, term);
}
export function SharedResults({
  results,
  compact = false,
  initial,
}: {
  results: ReturnType<typeof usePages>;
  compact?: boolean;
  initial?: string;
}) {
  const t = useT();
  const [playing, setPlaying] = useState<Hit>();
  const [expanded, setExpanded] = useState(false);
  const rows = useMemo(() => grouped(results.hits, !compact), [results.hits, compact]);
  const available =
    playing &&
    results.targets.some(
      (m) => m.source === playing.source && (!m.id || m.id === playing.item.libraryID),
    );
  useEffect(() => {
    if (playing && !available) setPlaying(undefined);
  }, [playing, available]);
  const choice =
    (available ? playing : undefined) ??
    (initial && !results.stale
      ? results.hits.find(
          (h) => JSON.stringify([h.source, h.item.id]) === initial && h.mode !== "browse",
        )
      : undefined);
  const [closed, setClosed] = useState(false);
  const top = useRef<HTMLElement>(null);
  useEffect(() => {
    if (playing && !closed && top.current && top.current.getBoundingClientRect().top < 0)
      top.current.scrollIntoView({ block: "start" });
  }, [playing, closed]);
  return (
    <section ref={top} className="scroll-mt-20 space-y-4">
      {choice && !closed && (
        <Player
          key={choice.source + choice.item.id}
          choice={choice}
          image={localStorage.getItem(avatarKey(choice.source)) ?? undefined}
          close={() => {
            setPlaying(undefined);
            setClosed(true);
          }}
        />
      )}
      {results.failed.map((m) => (
        <InlineAlert key={m.source + m.id} tone="danger">
          {t("circleUnavailable", {
            source: m.source === local ? t("circleDevelopment") : m.source,
          })}{" "}
          <Button variant="ghost" disabled={results.pending} onClick={results.retry}>
            {t("circleRetry")}
          </Button>
        </InlineAlert>
      ))}
      {results.pending && (
        <p role="status" className="text-sm text-muted-foreground">
          {t("circleSearchingLibraries")}
        </p>
      )}
      {results.earlier && (
        <Button variant="outline" disabled={results.pending} onClick={results.previous}>
          {t("circleEarlier")}
        </Button>
      )}
      {!compact && !rows.length && !results.pending && !results.failed.length && (
        <p>{t("circleNoMatchingTitles")}</p>
      )}
      <div
        className={
          compact
            ? "flex gap-4 overflow-x-auto pb-3"
            : "grid grid-cols-[repeat(auto-fill,minmax(min(100%,11rem),1fr))] gap-5"
        }
      >
        {(compact && !expanded ? rows.slice(0, 10) : rows).map((row) => {
          const { source, item, libraryTitle } = row[0];
          return (
            <article
              key={JSON.stringify([source, item.id, item.libraryID])}
              className={compact ? "w-44 shrink-0 space-y-2" : "min-w-0 space-y-2"}
            >
              <div className="relative rounded-lg bg-muted">
                <CircleCover
                  source={source}
                  id={item.id}
                  className={
                    (compact
                      ? "aspect-video"
                      : item.mediaClass === "audio"
                        ? "aspect-square"
                        : "aspect-[2/3]") + " w-full rounded-lg"
                  }
                />
              </div>
              <h3 className="wrap-anywhere font-semibold" title={item.title}>
                {item.title}
              </h3>
              <p className="wrap-anywhere text-sm text-muted-foreground">
                {[item.byline?.join(", "), item.year, libraryTitle].filter(Boolean).join(" · ")}
              </p>
              {row.map((hit) => (
                <Button
                  variant="outline"
                  className="h-auto w-full justify-start whitespace-normal"
                  key={entryKey(hit)}
                  aria-label={t(hit.mode === "browse" ? "circleBrowseFrom" : "circlePlayFrom", {
                    title: hit.item.title,
                    source: hit.source === local ? t("circleDevelopment") : hit.source,
                  })}
                  disabled={results.stale || hit.mode === "browse"}
                  onClick={() => {
                    setPlaying(hit);
                    setClosed(false);
                  }}
                >
                  <Avatar
                    source={hit.source}
                    image={localStorage.getItem(avatarKey(hit.source)) ?? undefined}
                  />
                  <span className="wrap-anywhere">
                    {hit.source === local ? t("circleDevelopment") : hit.source}
                    {row.length > 1 && hit.item.durationSeconds
                      ? " · " + formatDuration(hit.item.durationSeconds)
                      : ""}
                    {hit.mode === "browse" ? " · " + t("circleBrowseOnly") : ""}
                  </span>
                </Button>
              ))}
            </article>
          );
        })}
      </div>
      {compact && !expanded && rows.length > 10 ? (
        <Button variant="outline" onClick={() => setExpanded(true)}>
          {t("circleShowAll", { count: rows.length })}
        </Button>
      ) : (
        results.more && (
          <Button variant="outline" disabled={results.pending} onClick={results.load}>
            {t("circleLoadMore")}
          </Button>
        )
      )}
    </section>
  );
}
export function SharedLibraryPage() {
  const t = useT();
  const params = useParams();
  const [searchParams] = useSearchParams();
  const { bindings, members, loading, offline, refresh } = useDirectory();
  // Old bookmarked searches belong to the Library pivot.
  const legacyPeer =
    !params.group &&
    (searchParams.has("view") || (searchParams.has("item") && !searchParams.has("shelf")));
  if (!params.pivot && (searchParams.has("q") || legacyPeer)) {
    return (
      <Navigate
        replace
        to={{
          pathname: params.group
            ? "/merged/" + encodeURIComponent(params.group) + "/all"
            : "/shared/" +
              encodeURIComponent(params.source ?? "") +
              "/" +
              encodeURIComponent(params.library ?? "") +
              "/all",
          search: searchParams.toString(),
        }}
      />
    );
  }
  const group = mergedLibraries(members, bindings).find((b) => b.id === params.group);
  const selected = group
    ? resolveBinding(group, members)
    : members.filter(
        (m) => m.source === params.source && m.id === params.library && m.source !== local,
      );
  return (
    <RequestedSearchParamsProvider
      key={JSON.stringify([params.group, params.source, params.library])}
    >
      <Collection
        members={selected}
        title={group?.name ?? selected[0]?.title ?? t("circleSharedLibrary")}
        groupID={params.group}
        loading={loading}
        missing={(group?.keys.length ?? 1) > selected.length && !loading}
        offline={offline}
        refresh={refresh}
      />
    </RequestedSearchParamsProvider>
  );
}

function useSuggestions(owner: Member | undefined, seed: string | undefined) {
  const scope = JSON.stringify([owner, seed]);
  const [result, set] = useState<{ scope: string; hits: Hit[] }>();
  useEffect(() => {
    if (!owner?.indexed || owner.source === local || !seed || !covered(owner.pluginID)) return;
    const controller = new AbortController();
    const epoch = getIdentityEpochSignal();
    const signal = epoch ? AbortSignal.any([epoch, controller.signal]) : controller.signal;
    void readRemote(owner, "related", signal, { value: seed })
      .then((page) => {
        if (!signal.aborted) set({ scope, hits: discovered(owner, page.items) });
      })
      .catch(() => {});
    return () => controller.abort();
  }, [scope]);
  return result?.scope === scope ? result.hits : [];
}
function discovered(owner: Member, items: (Entry & { locked?: boolean })[]): Hit[] {
  return items
    .filter((item) => !item.locked && item.libraryID === owner.id && item.id)
    .map((item) =>
      viewerCopy({ item, source: owner.source, mode: owner.mode, libraryTitle: owner.title }, {}),
    );
}
function StationButton({ owner, hit }: { owner: Member; hit: Hit }) {
  const queue = useSourceQueue();
  const personal = usePersonal(owner.pluginID);
  const t = useT();
  const [status, set] = useState<"busy" | "failed">();
  const controller = useRef<AbortController | null>(null);
  useEffect(() => () => controller.current?.abort(), []);
  if (!queue) return null;
  async function generate() {
    controller.current?.abort();
    const abort = new AbortController();
    controller.current = abort;
    const epoch = getIdentityEpochSignal();
    const signal = epoch ? AbortSignal.any([epoch, abort.signal]) : abort.signal;
    set("busy");
    try {
      const page = await readRemote(owner, "station", signal, { value: hit.item.id });
      const tracks = discovered(owner, page.items).filter(
        (h) => h.item.mediaClass === "audio" && !h.item.playsAlone,
      );
      await personal?.load(tracks);
      const playable = tracks.filter((track) => !personal?.get(track).hidden);
      if (!playable.length) throw Error();
      if (!signal.aborted) {
        queue?.start([hit, ...playable]);
        set(undefined);
      }
    } catch {
      if (!signal.aborted) set("failed");
    }
  }
  return (
    <>
      <Button variant="outline" disabled={status === "busy"} onClick={generate}>
        {t("radioStart")}
      </Button>
      {status === "failed" && <span role="status">{t("itemActionFailed")}</span>}
    </>
  );
}
function Collection({
  members,
  title,
  groupID,
  loading,
  missing,
  offline,
  refresh,
}: {
  members: Member[];
  title: string;
  groupID?: string;
  loading: boolean;
  missing: boolean;
  offline: string[];
  refresh: () => void;
}) {
  const t = useT();
  const { searchParams: params, requestedParams, requestParams } = useRequestedSearchParams();
  const query = params.get("q") ?? "";
  const id = params.get("item");
  const member = members[0];
  const sourceQueue = useSourceQueue();
  const queue = covered(member?.pluginID) ? sourceQueue : null;
  const filter = groupID ? (params.get("source") ?? "") : "";
  const { pivot } = useParams();
  const { manifest } = useSession();
  const host = members.find((m) => m.source === local);
  const layoutID =
    host &&
    manifest?.navigation?.find((n) => n.libraryID === host.id && n.view === "layout")?.layoutID;
  const { sections, entities, kinds, allLabel, songbook, square, expandArtist } =
    libraryPresentation(
      manifest,
      member?.pluginID,
      layoutID,
      t,
      members.find((m) => m.source !== local && m.sections?.length)?.sections,
    );

  const tab = songbook && pivot === "all" && !query && !id ? "" : (pivot ?? "");

  const active = groupID ? members.find((m) => memberKey(m) === filter) : member;
  const [mode, chooseMode] = useLibraryViewMode(
    groupID ? "merged:" + groupID : member ? "peer:" + memberKey(member) : "peer",
  );
  // A stale or unavailable source must never widen a private search to all members.
  const scoped = filter ? members.filter((m) => memberKey(m) === filter) : members;
  const catalog = useCatalogIndex(tab, scoped, params.get("bucket"));
  const requested = params.get("view");
  const legacyKind = entities.find((s) => s.id === requested)?.source.entityKind;
  const { view: chosenView, switcher } = useLibraryViewPlan(
    kinds,
    allLabel,
    legacyKind ?? requested ?? (query || id ? "media" : null),
    chooseView,
  );
  const view = tab === "all" ? chosenView?.id : undefined;
  // The media index calls the search q, while grouped views call it find.
  // Keep one draft even if the next grid hasn't finished rendering (CORE-5228).
  const requestedView = requestedParams.get("view");
  const targetView = requestedView === requested ? view : requestedView;
  const searchParam = targetView === "media" ? "q" : "find";
  function chooseView(next: string) {
    if (next === targetView) return;
    const target = new URLSearchParams({ view: next });
    const source = groupID && requestedParams.get("source");
    if (source) target.set("source", source);
    const term = requestedParams.get(searchParam);
    if (term && targetView !== "folders" && next !== "folders") {
      target.set(next === "media" ? "q" : "find", term);
    }
    requestParams(target, { replace: false });
  }
  const shelf =
    tab === "all"
      ? entities.find((s) => !s.source.creditRole && s.source.entityKind === chosenView?.kind)?.id
      : params.get("shelf");
  const recommended = !tab && !songbook;
  const feeds = recommended ? shelfTargets(sections, scoped) : [];
  const hasShelves = recommended && (feeds.length > 0 || entities.length > 0);
  const entitySection = entities.find((s) => s.id === shelf);
  const browsingEntities = !!entitySection;
  const parent = params.get("parent");
  const containers = useContainers(
    browsingEntities ? (entitySection.source.entityKind ?? "") : "",
    scoped,
    parent,
    params.get("part"),
    entitySection?.source.creditRole,
    params.getAll("page"),
    entitySection?.source.creditRole ? "" : (params.get("find") ?? "").trim(),
    expandArtist && entitySection?.source.entityKind === "artist",
    !groupID,
  );
  // A plugin layout can advertise a kind that has no entries in this
  // library (for example, Shows in a films-only catalog). Only move past
  // an empty default after every selected owner has answered successfully.
  useEffect(() => {
    if (
      !browsingEntities ||
      tab !== "all" ||
      requested ||
      parent ||
      params.has("find") ||
      params.has("page") ||
      params.has("part") ||
      !scoped.length ||
      !covered(member?.pluginID) ||
      containers.pending ||
      containers.failed.length ||
      containers.groups.length ||
      containers.more !== false ||
      containers.earlier
    )
      return;
    const next = new URLSearchParams(params);
    next.set("view", "media");
    requestParams(next);
  }, [
    browsingEntities,
    tab,
    requested,
    parent,
    params,
    scoped.length,
    member?.pluginID,
    containers.pending,
    containers.failed.length,
    containers.groups.length,
    containers.more,
    containers.earlier,
    requestParams,
  ]);
  const folders = view === "folders";
  const trail = params.getAll("folder");
  const folderTargets: IndexedMember[] =
    folders && active && trail.length <= 24
      ? [{ ...active, selection: { index: "folders", kind: "", value: JSON.stringify(trail) } }]
      : [];
  const selectedFeeds = shelf ? feeds.filter((m) => m.selection.section === shelf) : feeds;
  const libraryTab = tab === "all" || !!catalog.selected || !!shelf;
  const [jump, setJump] = useState<{ key: string; starts: Record<string, number> }>();
  const state = comparableState(
    parseBrowseState(params),
    scoped.length,
    scoped.some((m) => m.source !== local),
  );
  const indexed = view === "media" && supportsIndexedBrowse(scoped);
  const indexKey = JSON.stringify([state, scoped.map(memberKey)]);
  const browse = indexed ? { state, starts: jump?.key === indexKey ? jump.starts : {} } : undefined;
  const [inline, setPlaying] = useState<{ key: string; startAt?: number; token?: string }>();
  const playing = inline?.key;
  const results = usePages(
    songbook && !tab
      ? []
      : folders
        ? folderTargets
        : browsingEntities
          ? containers.targets
          : catalog.index
            ? (catalog.selected?.targets ?? [])
            : hasShelves
              ? selectedFeeds
              : scoped,
    catalog.index ? "" : query,
    id,
    browse,
    playing,
  );

  const selection = useLibrarySelection(
    members,
    tab,
    entitySection?.id,
    indexed ? state : undefined,
    filter,
  );
  const hits = [...results.hits, ...selection.hiddenLocal];
  const rows = grouped(
    hits,
    !indexed && (browsingEntities || (!feeds.length && catalog.index !== "collections")),
  );
  const origin = scoped.find((m) => memberKey(m) === params.get("origin"));
  const suggestions = useSuggestions(origin, params.get("via") ?? undefined);
  const personal = usePersonal(
    member?.pluginID,
    [...results.hits, ...suggestions].filter((h) => h.source !== local),
  );
  const listing = useRef<AbortController | null>(null);
  const [listState, listStatus] = useState<"pending" | "failed">();
  const listScope = JSON.stringify([results.targets, params.toString()]);
  useEffect(() => {
    listStatus(undefined);
    return () => listing.current?.abort();
  }, [listScope]);
  async function playList(
    shuffle: boolean,
    select: (hits: Hit[], signal: AbortSignal) => Promise<Hit[]>,
    from?: Hit,
    picks?: StartTracks,
  ) {
    if (!queue || results.stale) return;
    listing.current?.abort();
    const controller = new AbortController();
    listing.current = controller;
    const epoch = getIdentityEpochSignal();
    const signal = epoch ? AbortSignal.any([controller.signal, epoch]) : controller.signal;
    const owners = results.targets as Member[];
    const seed = shuffle ? crypto.randomUUID() : undefined;
    const compare =
      !shuffle && owners.length > 1
        ? browsingEntities
          ? compareParts
          : browse
            ? compareCopies(browse.state)
            : undefined
        : undefined;
    const read = playbackPages({
      members: owners,
      limit,
      shuffle,
      seeded: !!browse,
      from,
      compare: compare ?? undefined,
      read: (index, offset, signal) =>
        browse
          ? ownerPage(
              owners[index],
              { state: browse.state, starts: {}, seed },
              offset,
              limit,
              signal,
            )
          : pageFor(results.targets[index], catalog.index ? "" : query, offset, signal),
      select: async (copies, queueSignal) => {
        await personal?.load(copies.filter((c) => c.source !== local));
        return select(copies, queueSignal);
      },
    });
    listStatus("pending");
    try {
      const page = await read(signal);
      if (signal.aborted) return;
      if (!page.items.length) throw Error("No playable items");
      queue.start(page.items, page.more, undefined, picks);
      listStatus(undefined);
    } catch {
      if (!signal.aborted) listStatus("failed");
    }
  }
  const selectedRow = !results.stale
    ? (origin ? grouped(suggestions, false) : rows).find((row) =>
        row.some((h) => titleKey(h) === id),
      )
    : undefined;
  const selected = selectedRow?.[0];
  const owner = scoped.find(
    (m) => m.source === selected?.source && m.id === selected?.item.libraryID,
  );
  const related = useSuggestions(
    owner,
    owner?.pluginID === "filmtv" ? selected?.item.id : undefined,
  );
  const canPlay = (hit: Hit) =>
    !results.stale &&
    (hit.source === local ||
      ((hit.mode === "direct" || hit.mode === "fallback") &&
        (origin ? [origin] : results.targets).some(
          (m) =>
            m.source === hit.source &&
            m.id === hit.item.libraryID &&
            (m.mode === "direct" || m.mode === "fallback"),
        )));
  const albumTrack = (hit: Hit) =>
    queue && browsingEntities && !origin && hit.item.mediaClass === "audio" && !hit.item.playsAlone;
  function start(hit: Hit, picks?: StartTracks, startAt?: number) {
    listing.current?.abort();
    listStatus(undefined);
    if (!canPlay(hit)) return;
    if (queue && hit.item.mediaClass === "audio") {
      setPlaying(undefined);
      if (albumTrack(hit)) {
        void playList(
          false,
          async (copies) =>
            copies.filter((c) => c.source === local || !personal?.get(c).hidden).sort(compareParts),
          hit,
          picks,
        );
      } else queue.start([hit]);
    } else {
      sourceQueue?.clear();
      setPlaying({
        key: entryKey(hit),
        startAt,
        token: startAt === undefined ? undefined : newStartID(),
      });
    }
  }
  const current = (origin ? suggestions : hits).find(
    (hit) => entryKey(hit) === playing && canPlay(hit),
  );
  useEffect(() => {
    if (playing && !current) setPlaying(undefined);
  }, [playing, current]);
  const serverName = (source: string) => (source === local ? t("circleDevelopment") : source);
  const avatar = (source: string) => localStorage.getItem(avatarKey(source)) ?? undefined;
  const search = new URLSearchParams(params);
  search.delete("item");
  search.delete("origin");
  search.delete("via");
  const moreSources = Boolean(
    id &&
      (!selected ||
        (groupID &&
          (id.startsWith("media-sha256-") ||
            sampleKey(selected.item) ||
            alternateKey(selected.item) ||
            videoKey(selected.item)) &&
          results.remaining.some(
            (m) =>
              !selectedRow?.some((hit) => hit.source === m.source && hit.item.libraryID === m.id),
          ))),
  );
  // Check the next window for matching copies without scanning a whole library on open.
  useEffect(() => {
    if (moreSources && results.more && !results.pending && results.pagesRead === 1) results.load();
  }, [moreSources, results.more, results.pending, results.pagesRead, results.load]);
  const top = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (id || playing || tab) top.current?.scrollIntoView?.({ block: "start" });
  }, [id, playing, tab]);
  const more = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const target = more.current;
    if (
      !target ||
      !libraryTab ||
      selected ||
      results.full ||
      !results.more ||
      results.pending ||
      results.failed.length ||
      typeof IntersectionObserver === "undefined"
    )
      return;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (entry.isIntersecting) {
          observer.disconnect();
          results.load();
        }
      },
      { rootMargin: "400px" },
    );
    observer.observe(target);
    return () => observer.disconnect();
  }, [libraryTab, selected, results.more, results.pending, results.failed.length, results.load]);

  const { card: match, resolving, retry } = useMatchingCard(selected);
  const profile = getExpectedProfile();
  const epoch = getIdentityEpochSignal();
  const [latest, setLatest] = useState<{
    key: string;
    engagement: SourceItemEngagement;
    profile?: string;
    epoch?: AbortSignal;
  }>();
  const recent =
    latest && latest.profile === profile && latest.epoch === epoch && !epoch?.aborted
      ? latest
      : undefined;
  const card =
    match ?? selectedRow?.find((h) => h.source === local && h.item.id === selected?.item.id)?.item;
  const engagement =
    recent && selected && recent.key === titleKey(selected) && (current || match || !personal)
      ? recent.engagement
      : (card?.engagement ??
        (selected ? personal?.get(selected).engagement : undefined) ??
        selected?.item.engagement);
  const progress = resumeProgress(
    selected ? { ...selected.item, kind: "media", engagement } : undefined,
  );
  const player = current && (
    <Player
      key={inline?.token ?? entryKey(current)}
      startAt={inline?.startAt}
      choice={current}
      handoff={
        recent?.key === titleKey(current)
          ? recent.engagement
          : selected && titleKey(current) === titleKey(selected)
            ? engagement
            : undefined
      }
      onProgress={(engagement) => setLatest({ key: titleKey(current), engagement, profile, epoch })}
      image={avatar(current.source)}
      close={() => setPlaying(undefined)}
    />
  );
  const [qualities, setQualities] = useState<Record<string, string>>({});
  const noteQuality = useCallback((key: string, value?: string) => {
    setQualities((old) => {
      if (old[key] === value) return old;
      const next = { ...old };
      if (value) next[key] = value;
      else delete next[key];
      return next;
    });
  }, []);
  const sourceID = (hit: Hit) => "source-" + encodeURIComponent(entryKey(hit));
  const eligibleQuality = (hit: Hit) =>
    canPlay(hit) && hit.item.mediaClass === "video" ? qualities[sourceID(hit)] : undefined;
  const alternatives = new Set(selectedRow?.map((h) => h.item.id)).size > 1;
  const options = playbackOptions(selectedRow ?? [], eligibleQuality);
  const playable = options.filter(canPlay);
  const preferred =
    playable.length > 1 &&
    eligibleQuality(playable[0]) &&
    playable.some((h) => distance(h.source) > distance(playable[0].source)) &&
    playable.every((h) => eligibleQuality(h) === eligibleQuality(playable[0]))
      ? playable[0]
      : undefined;
  const actions = (
    version?: MediaTrackVersion,
    playLocal?: () => void,
    picks?: StartTracks | null,
  ) =>
    selected ? (
      <div className="flex flex-wrap items-center gap-3">
        {progress && (
          <span
            className="text-sm text-muted-foreground"
            role="progressbar"
            aria-label={t("mediaDetailProgress", { percent: progress.percent })}
            aria-valuenow={progress.percent}
          >
            {formatDuration(progress.positionSeconds)} / {formatDuration(progress.durationSeconds)}
          </span>
        )}
        {options.map((hit) => {
          // Separate editions may resume independently. Never use a peer owner's history.
          const sharedProgress =
            hit === selected ||
            (match &&
              hit.item.id === match.id &&
              /^media-sha256-[a-f0-9]{16,64}$/.test(hit.item.id));
          const copyProgress = sharedProgress
            ? progress
            : resumeProgress({
                ...(personal ? viewerCopy(hit, personal.get(hit)) : hit).item,
                kind: "media",
              });
          const resumeTime =
            !sharedProgress && copyProgress && canPlay(hit)
              ? " · " + formatDuration(copyProgress.positionSeconds)
              : "";
          const name = [
            serverName(hit.source),
            alternatives && formatDuration(hit.item.durationSeconds),
          ]
            .filter(Boolean)
            .join(" · ");
          const label =
            members.filter((m) => m.source === hit.source).length > 1
              ? name + " · " + hit.libraryTitle
              : name;
          return (
            <CopyButton
              key={entryKey(hit)}
              preferred={options.length === 1 || hit === preferred}
              quality={
                hit.item.mediaClass === "video" || hit.item.mediaClass === "audio"
                  ? {
                      id: sourceID(hit),
                      preferred: hit === preferred,
                      onQuality: noteQuality,
                      item: hit.item,
                      source: hit.source,
                      version:
                        hit.source === local && hit.item.id === match?.id ? version : undefined,
                    }
                  : undefined
              }
              aria-label={t(canPlay(hit) ? "circlePlayFrom" : "circleBrowseFrom", {
                title: card?.title ?? selected.item.title,
                source: label + resumeTime,
              })}
              disabled={!canPlay(hit)}
              onClick={() => {
                if (hit.source === local && hit.item.id === match?.id && playLocal) {
                  if (albumTrack(hit)) return start(hit, picks ?? undefined);
                  setPlaying(undefined);
                  if (!current) {
                    playLocal();
                    return;
                  }
                  window.setTimeout(() => {
                    void drainHistory(hit.item.id).then(() => {
                      if (!epoch?.aborted && profile === getExpectedProfile()) playLocal();
                    });
                  }, 0);
                } else start(hit);
              }}
            >
              {canPlay(hit)
                ? t(copyProgress ? "mediaDetailResume" : "play")
                : t("circleBrowseOnly")}
              {resumeTime}
              {options.length > 1 && (
                <>
                  <Avatar source={hit.source} image={avatar(hit.source)} />
                  {label}
                </>
              )}
            </CopyButton>
          );
        })}
        {queue &&
          playable
            .filter((h) => h.item.mediaClass === "audio" && !h.item.playsAlone)
            .map((hit) => (
              <div key={entryKey(hit)} className="flex gap-2">
                {playable.length > 1 && (
                  <span>
                    {serverName(hit.source)} · {hit.libraryTitle}
                  </span>
                )}
                <Button variant="outline" onClick={() => queue.insert(hit, true)}>
                  {t("cardPlayNext")}
                </Button>
                <Button variant="outline" onClick={() => queue.insert(hit, false)}>
                  {t("cardAddToQueue")}
                </Button>
              </div>
            ))}
        {!match &&
          owner?.indexed &&
          owner.pluginID === "music" &&
          canPlay(selected) &&
          selected.item.mediaClass === "audio" && (
            <StationButton key={entryKey(selected)} owner={owner} hit={selected} />
          )}
        {moreSources && (
          <Button variant="ghost" disabled={results.pending} onClick={results.load}>
            {t(results.pending ? "circleSearchingLibraries" : "circleMoreSources")}
          </Button>
        )}
      </div>
    ) : null;
  const footer = (
    <div ref={more}>
      {results.pending || (loading && !member) ? (
        <p role="status">{t("loading")}</p>
      ) : (
        results.more && (
          <Button variant="outline" onClick={results.load}>
            {t("circleLoadMore")}
          </Button>
        )
      )}
    </div>
  );
  const page = (
    <AppShell actions={<ViewerActions />}>
      <PageContainer
        width="full"
        className="gap-5"
        data-shared-detail={match && selected ? "" : undefined}
      >
        <div className="scroll-mt-20" ref={top}>
          {player}
          {listState === "failed" && (
            <InlineAlert tone="danger">{t("musicQueueReadFailed")}</InlineAlert>
          )}
          {!id && results.earlier && (
            <Button variant="outline" disabled={results.pending} onClick={results.previous}>
              {t("circleEarlier")}
            </Button>
          )}
          {selected ? (
            <MediaDetailPage
              key={JSON.stringify([entryKey(selected), match?.id])}
              shared={{
                card: { ...(match ?? { ...selected.item, kind: "media" }), engagement },
                audioSiblings:
                  queue && selected.item.mediaClass === "audio" ? (
                    <SharedTracks
                      rows={scopedTracks(
                        hits.filter((h) => h.source === local || !personal?.get(h).hidden),
                        selectedRow ?? [],
                      )}
                      canPlay={canPlay}
                      itemKey={titleKey}
                      play={start}
                      title={selected.item.container?.title}
                    />
                  ) : undefined,
                playAt:
                  selected.source === local
                    ? undefined
                    : selected.item.mediaClass === "video" && canPlay(selected)
                      ? (seconds) => start(selected, undefined, seconds)
                      : queue && canPlay(selected) && selected.item.mediaClass === "audio"
                        ? (seconds) => {
                            listing.current?.abort();
                            listStatus(undefined);
                            setPlaying(undefined);
                            queue.start([selected], undefined, seconds);
                          }
                        : null,
                back: () => requestParams(search),
                nativeCard: match,
                actions: match
                  ? actions
                  : () => (
                      <>
                        {actions()}
                        {retry && (
                          <Button variant="outline" onClick={retry}>
                            {t("circleRetry")}
                          </Button>
                        )}
                        {!retry && !resolving && owner && owner.source !== local && personal && (
                          <PersonalControls
                            key={entryKey(selected)}
                            store={personal}
                            copy={selected}
                          />
                        )}
                      </>
                    ),
                external: match
                  ? undefined
                  : {
                      artwork: (
                        <CircleCover
                          source={selected.source}
                          id={selected.item.id}
                          className={
                            "bf-detail-poster" +
                            (selected.item.mediaClass === "audio" ? " bf-entity-photo-square" : "")
                          }
                        />
                      ),
                      byline: (
                        <p className="bf-detail-position">
                          {[
                            contextLabel(selected.item),
                            selected.item.byline?.join(", "),
                            selected.item.year || null,
                            formatDuration(selected.item.durationSeconds),
                            selected.item.certification,
                            selected.item.audienceScore ? "★ " + selected.item.audienceScore : null,
                            title,
                          ]
                            .filter(Boolean)
                            .join(" · ")}
                        </p>
                      ),
                      rows: owner && related.length > 0 && (
                        <div className="bf-related-artwork">
                          <Shelf title={t("mediaDetailRelated")}>
                            {related.map((hit) => {
                              const url = new URLSearchParams(params);
                              url.set("via", selected.item.id);
                              url.set("origin", memberKey(owner));
                              url.set("item", titleKey(hit));
                              return (
                                <CatalogCard
                                  key={entryKey(hit)}
                                  hit={hit}
                                  mode="poster"
                                  to={"?" + url}
                                />
                              );
                            })}
                          </Shelf>
                        </div>
                      ),
                    },
              }}
            />
          ) : (
            <MergedLibrary
              selection={selection}
              songbook={songbook}
              indexed={
                results.indexes && {
                  ...results.indexes,
                  state,
                  jump: (i: number) => {
                    setJump({ key: indexKey, starts: results.indexes!.seek(i) });
                    top.current?.scrollIntoView?.();
                  },
                }
              }
              allLabel={allLabel}
              containers={containers}
              view={view}
              switcher={switcher}
              square={square}
              folders={results.folders}
              entitySection={entitySection?.id}
              shelves={
                hasShelves || browsingEntities
                  ? sections.map((section) => ({
                      section,
                      rows: grouped(
                        results
                          .shelfHits(section.id)
                          .filter((h) => !personal?.get(h).hidden)
                          .map((h) => viewerCopy(h, personal?.get(h) ?? {})),
                        false,
                      ),
                    }))
                  : undefined
              }
              catalog={catalog}
              group={groupID}
              title={title}
              members={members}
              rows={rows}
              tab={tab}
              mode={mode}
              chooseMode={chooseMode}
              busy={results.pending || loading || listState === "pending"}
              complete={
                !missing &&
                (!filter || !!active) &&
                !loading &&
                !results.pending &&
                !results.more &&
                !results.failed.length
              }
              canPlay={canPlay}
              play={start}
              playList={queue ? playList : undefined}
              itemKey={titleKey}
              footer={footer}
            />
          )}
        </div>
        {(missing || (filter && !active && !loading)) && (
          <InlineAlert tone="danger">
            {offline.length
              ? t("circleUnavailable", { source: offline.join(", ") })
              : t("circleUnshared")}
            <Button variant="ghost" onClick={refresh}>
              {t("circleRefresh")}
            </Button>
          </InlineAlert>
        )}
        {results.failed.length > 0 && (
          <InlineAlert tone="danger">
            {t("circleUnavailable", {
              source: [...new Set(results.failed.map((m) => serverName(m.source)))].join(", "),
            })}
            <Button variant="ghost" disabled={results.pending} onClick={results.retry}>
              {t("circleRetry")}
            </Button>
          </InlineAlert>
        )}
      </PageContainer>
    </AppShell>
  );
  return tab === "all" ? (
    <LibrarySearchProvider param={searchParam}>{page}</LibrarySearchProvider>
  ) : (
    page
  );
}
