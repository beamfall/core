import { Pause, Play } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { Link, useParams, useSearchParams } from "react-router";
import { InlineAlert } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { type Entry, local, type Member, memberKey, useDirectory } from "@/lib/circleDirectory";
import { displayString } from "@/lib/display";
import type { Section, SourceItem } from "@/lib/graphql/types";
import { fetchMedia, fetchMutes } from "@/lib/graphql/viewer";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { useEngagementEpoch } from "../actions/engagementSync";
import { usePersonal, usePersonalReadiness } from "../actions/SourceActions";
import {
  BrowseFilters,
  BrowseSearch,
  BrowseSelect,
  hasBrowseFilters,
  LibraryBrowseToolbar,
  SortMenu,
  WATCH_LABELS,
} from "../components/LibraryBrowseToolbar";
import { LibraryDisplayToggle } from "../components/LibraryDisplayToggle";
import { LibraryLetterRail } from "../components/LibraryLetterRail";
import { LibraryHeading, LibraryPivotLinks } from "../components/LibraryPivots";
import { MediaItemCard } from "../components/MediaItemCard";
import { PosterSizeControl } from "../components/PosterSizeControl";
import { SectionHeading, type SeeAllTarget, ShelfFrame } from "../components/SectionView";
import { SmartStationsShelf } from "../components/SmartStationsShelf";
import { ContainerTracks, TrackCopy } from "../components/TrackList";
import type { CatalogIndex } from "../lib/catalogIndexes";
import { matchKey, type NativeMatch } from "../lib/circleHistory";
import { useDockedTransport } from "../lib/dockedTransport";
import {
  browseStateParams,
  LIBRARY_SORTS,
  LIBRARY_WATCH_STATES,
  type LibraryBrowseState,
  type LibraryViewMode,
  libraryViewClass,
  parseBrowseState,
} from "../lib/libraryBrowse";
import { isUnknownMedia } from "../lib/mediaDetail";
import { type Containers, useContainers, useRelatedAlbums } from "../lib/mergedContainers";
import { feedIDs, nativeMatches } from "../lib/nativeMatches";
import { matchedPersonal, type Personal, viewerCopy } from "../lib/personalState";
import { loadPlaylists } from "../lib/playlists";
import { type combineIndexes, comparableState, sharedSorts as sorts } from "../lib/sourceCatalog";
import { compareParts, entryKey } from "../lib/sourcePlayback";
import { albumTrackRows, isAudioListing, listedRow } from "../lib/trackList";
import { useOptimisticSearchParams } from "../lib/useRequestedSearchParams";
import { useSourceQueue } from "../player/SourceQueue";
import { CircleCover } from "./CirclesPage";
import { MergedSongbook } from "./MergedSongbook";
import "./library-categories.css";

type Hit = { item: Entry; source: string; mode?: string; libraryTitle: string };

export function browseRows(rows: Hit[][], params: URLSearchParams) {
  const watch = params.get("watch");
  const sort = sorts.find((s) => s === params.get("sort")) ?? "title";
  const direction = params.get("direction") === "desc" ? "desc" : "asc";
  const items = rows.filter((row) => {
    const state = row[0].item.engagement;
    if (watch === "watched") return state?.completed;
    if (watch === "in-progress") return !state?.completed && (state?.positionSeconds ?? 0) > 0;
    if (watch === "unwatched") return !state?.completed;
    return true;
  });
  if (sort === "title") {
    if (direction === "desc") items.reverse();
  } else {
    const field =
      sort === "year" ? "year" : sort === "duration" ? "durationSeconds" : "audienceScore";
    items.sort(([a], [b]) => {
      const x = a.item[field],
        y = b.item[field];
      if (x == null || y == null) return Number(x == null) - Number(y == null);
      return direction === "desc" ? y - x : x - y;
    });
  }
  return { items, sort, direction } as const;
}

export function Shelf({
  title,
  children,
  seeAll,
}: {
  title: string;
  children: ReactNode;
  seeAll?: SeeAllTarget;
}) {
  const rail = useRef<HTMLUListElement>(null);
  return (
    <section className="bf-section flex flex-col gap-3">
      <SectionHeading title={title} seeAll={seeAll} />
      <ShelfFrame enabled railRef={rail}>
        <ul className="bf-shelf" ref={rail} aria-label={title}>
          {children}
        </ul>
      </ShelfFrame>
    </section>
  );
}

export function CatalogCard({
  hit,
  to,
  mode,
  play,
}: {
  hit: Hit;
  to: string;
  mode: LibraryViewMode;
  play?: () => void;
}) {
  const row = mode === "list" || mode === "table";
  const item: SourceItem = { ...hit.item, kind: "media", engagement: hit.item.engagement };
  return (
    <MediaItemCard
      item={item}
      display={mode}
      quickPlay={!!play}
      showPlayButton={row && !!play}
      destination={{
        spoilerScope:
          hit.source === local ? undefined : JSON.stringify([hit.source, hit.item.libraryID]),
        to,
        play,
        artwork: <CircleCover source={hit.source} id={item.id} className="size-full" />,
      }}
    />
  );
}

function EntityShelf({
  singlePeer = false,
  mode = "poster",
  section,
  members,
  chosen,
  tab,
  shelf,
  square,
  rows,
  card,
  tracks,
  footer,
}: {
  singlePeer?: boolean;
  mode?: LibraryViewMode;
  section: Section;
  members: Member[];
  chosen?: Containers;
  tab: string;
  shelf: string | null;
  square: boolean;
  rows: Hit[][];
  card: (row: Hit[], section?: string) => ReactNode;
  tracks: ReactNode;
  footer: ReactNode;
}) {
  const t = useT(),
    locale = useDisplayLocale();
  const [params, setParams] = useSearchParams();
  const source = params.get("source") ?? "";
  const selected = !!chosen;
  const term = shelf ? (params.get("find") ?? "").trim() : "";
  const directory = useContainers(
    selected ? "" : (section.source.entityKind ?? ""),
    members,
    null,
    null,
    section.source.creditRole,
    [],
    section.source.creditRole ? "" : term,
    false,
    singlePeer,
  );
  const containers = selected ? chosen : directory;
  const target = new URLSearchParams(source ? { source } : {});
  target.set(tab === "all" ? "view" : "shelf", section.id);
  const name = displayString(section.title, locale);
  const parent = params.get("parent");
  if (term) target.set("find", term);
  const visible =
    term && section.source.creditRole
      ? containers.groups.filter((g) =>
          g.title.toLocaleLowerCase().includes(term.trim().toLocaleLowerCase()),
        )
      : containers.groups;
  const parentURL = (g: (typeof visible)[number]) => {
    const url = new URLSearchParams(target);
    url.set("parent", g.key);
    if (g.copies.some((c) => c.offset > 0))
      for (const m of members)
        url.append(
          "page",
          String(g.copies.find((c) => memberKey(c.member) === memberKey(m))?.offset ?? 0),
        );
    return url;
  };
  const match = containers.match;
  const albums = useRelatedAlbums(containers);
  const cards = (shelf || section.kind === "grid" ? visible : visible.slice(0, 20)).map((g) => {
    const url = parentURL(g);
    return (
      <li className="bf-card-shell list-none" key={g.key}>
        <Link className="bf-card" to={"?" + url} aria-label={g.title}>
          {mode !== "table" && (
            <div
              className={
                mode === "thumbnail"
                  ? "bf-poster bf-poster-wide"
                  : square
                    ? "bf-poster bf-poster-square"
                    : "bf-poster"
              }
            >
              <img
                loading="lazy"
                alt=""
                className="size-full object-cover"
                onError={(e) => {
                  e.currentTarget.hidden = true;
                }}
                src={g.image}
              />
            </div>
          )}
          <div className="bf-card-copy">
            <span className="bf-card-title" dir="auto">
              {g.title}
            </span>
          </div>
        </Link>
      </li>
    );
  });
  const albumLinks = match &&
    (albums.items.length > 0 || albums.pending || albums.more || albums.failed) && (
      <>
        <SectionHeading title={t("assignLibraryAlbums")} />
        <nav className="bf-pivots" aria-label={t("assignLibraryAlbums")}>
          {albums.items.map((p) => {
            const url = parentURL(match);
            url.set("part", p.key);
            return (
              <Link
                className="bf-pivot"
                key={p.key}
                aria-current={params.get("part") === p.key ? "page" : undefined}
                to={"?" + url}
              >
                {p.title}
              </Link>
            );
          })}
        </nav>
        {albums.pending && <p role="status">{t("loading")}</p>}
        {albums.failed && (
          <Button variant="ghost" onClick={containers.retry}>
            {t("circleRetry")}
          </Button>
        )}
        {albums.more && (
          <Button variant="outline" disabled={albums.pending} onClick={albums.load}>
            {t("circleLoadMore")}
          </Button>
        )}
      </>
    );
  if (!cards.length && !shelf && !containers.failed.length && !containers.pending) return null;
  return (
    <div key={section.id} className="flex flex-col gap-3">
      {!!containers.failed.length && (
        <div role="alert">
          {t("circleUnavailable", { source: containers.failed.join(", ") })}
          <Button variant="ghost" onClick={containers.retry}>
            {t("circleRetry")}
          </Button>
        </div>
      )}
      {containers.pending && !containers.groups.length && (!shelf || parent) ? (
        <p role="status">{t("loading")}</p>
      ) : parent && containers.chosen ? (
        <>
          <SectionHeading title={containers.chosen.title} />
          {match
            ? albumLinks
            : containers.parts.length > 1 && (
                <nav className="bf-pivots">
                  {containers.parts.map((p) => {
                    const url = new URLSearchParams(target);
                    url.set("parent", parent);
                    url.set("part", p.key);
                    for (const offset of params.getAll("page")) url.append("page", offset);
                    return (
                      <Link
                        key={p.key}
                        className="bf-pivot"
                        aria-current={
                          (params.get("part") ?? containers.parts[0].key) === p.key
                            ? "page"
                            : undefined
                        }
                        to={"?" + url}
                      >
                        {p.title}
                      </Link>
                    );
                  })}
                </nav>
              )}
          {tracks ?? (
            <ul className={libraryViewClass(mode)} aria-label={containers.chosen.title}>
              {rows.map((row) => card(row, section.id))}
            </ul>
          )}
          {footer}
        </>
      ) : shelf || section.kind === "grid" ? (
        <>
          <SectionHeading title={name} />
          {shelf && (
            <BrowseSearch
              value={term}
              label={t("libraryBrowseSearchLabel", { library: name })}
              onCommit={(value) => {
                const next = new URLSearchParams(params);
                if (value) next.set("find", value);
                else next.delete("find");
                setParams(next, { replace: true });
              }}
            />
          )}
          {containers.earlier && (
            <Button variant="outline" disabled={containers.pending} onClick={containers.previous}>
              {t("circleEarlier")}
            </Button>
          )}
          {!containers.pending &&
            !containers.failed.length &&
            !cards.length &&
            !containers.more && <p className="bf-empty">{t("circleNoMatchingTitles")}</p>}
          <ul className={libraryViewClass(mode)} aria-label={name} aria-busy={containers.pending}>
            {cards}
          </ul>
          {containers.more && (
            <Button variant="outline" disabled={containers.pending} onClick={containers.load}>
              {t("circleLoadMore")}
            </Button>
          )}
          {match && (
            <>
              {albumLinks}
              {tracks ??
                (rows.length > 0 && (
                  <>
                    <SectionHeading title={t("trackListLabel")} />
                    <ul className={libraryViewClass(mode)} aria-label={t("trackListLabel")}>
                      {rows.map((row) => card(row, section.id))}
                    </ul>
                  </>
                ))}
              {footer}
            </>
          )}
        </>
      ) : (
        <Shelf title={name} seeAll={{ href: "?" + target, state: null }}>
          {cards}
        </Shelf>
      )}
    </div>
  );
}
function useNativeMatches(copies: Hit[], members: Member[], ratings: boolean) {
  const identity = useViewerIdentity();
  const epoch = useEngagementEpoch();
  const scope = JSON.stringify([
    identity,
    epoch,
    members.map((m) => [m.source, m.id, m.pluginID]),
    ratings,
    copies.map(matchKey),
  ]);
  const [result, set] = useState<{ scope: string; matches?: Map<string, NativeMatch> }>();
  const [attempt, retry] = useState(0);
  useEffect(() => {
    if (!copies.length) return;
    const controller = new AbortController();
    const { signal } = controller;
    void nativeMatches(copies, members, signal, ratings).then(
      (matches) => {
        if (!signal.aborted) set({ scope, matches });
      },
      () => {
        if (!signal.aborted) set({ scope });
      },
    );
    return () => controller.abort();
  }, [scope, attempt]);
  return {
    matches: result?.scope === scope ? result.matches : undefined,
    pending: copies.length > 0 && result?.scope !== scope,
    retry: result?.scope === scope && !result.matches ? () => retry((n) => n + 1) : undefined,
  };
}

// Native actions write to Core. Keep their membership separate from guest
// records and read the complete selection so later Play All pages agree.
function useLocalMembership(members: Member[], filter: string) {
  const identity = useViewerIdentity();
  const epoch = useEngagementEpoch();
  const libraries = members.map((m) => m.id);
  const scope = JSON.stringify([identity, epoch, libraries]);
  const [playlists, setPlaylists] = useState<{ scope: string; lists: Map<string, Set<string>> }>();
  const [feed, setFeed] = useState<{
    scope: string;
    kind: string;
    ids: Set<string>;
    hidden?: Hit[];
  }>();
  const [failed, setFailed] = useState(false);
  const [retry, reload] = useState(0);
  useEffect(() => {
    if (!libraries.length) return;
    let active = true;
    void loadPlaylists(libraries).then((rows) => {
      if (!active) return;
      const lists = new Map<string, Set<string>>();
      for (const row of rows) {
        const ids = lists.get(row.name) ?? new Set<string>();
        for (const entry of row.members) ids.add(entry.mediaID);
        lists.set(row.name, ids);
      }
      setPlaylists({ scope, lists });
    });
    return () => {
      active = false;
    };
  }, [scope]);
  useEffect(() => {
    setFailed(false);
    setFeed(undefined);
    if (
      !libraries.length ||
      (filter !== "favorite" && filter !== "watchlist" && filter !== "hidden")
    )
      return;
    const controller = new AbortController();
    const { signal } = controller;
    const kind = filter === "favorite" ? "favorites" : "watchlist";
    async function load() {
      const ids = new Set<string>();
      if (filter === "hidden") {
        // Passive library pages exclude directly muted media. Resolve only
        // this profile's explicit media mutes and recheck library visibility.
        const mutes = (await fetchMutes(signal)).filter((m) => m.kind === "media");
        const hidden: Hit[] = [];
        for (let i = 0; i < mutes.length; i += 4) {
          signal.throwIfAborted();
          const batch = await Promise.all(
            mutes.slice(i, i + 4).map(async ({ targetID }) => {
              const item = await fetchMedia(targetID, signal).catch((error) => {
                if (isUnknownMedia(error)) return null;
                throw error;
              });
              if (!item || item.locked || item.id !== targetID) return;
              const owner = members.find((m) => m.id === item.libraryID);
              if (!owner) return;
              return { item, source: local, mode: owner.mode, libraryTitle: owner.title };
            }),
          );
          for (const hit of batch)
            if (hit) {
              ids.add(hit.item.id);
              hidden.push(hit);
            }
        }
        if (!signal.aborted) setFeed({ scope, kind: filter, ids, hidden });
        return;
      }
      for (const libraryID of libraries) {
        for (const id of await feedIDs(kind, libraryID, signal)) ids.add(id);
      }
      if (!signal.aborted) setFeed({ scope, kind: filter, ids });
    }
    void load().catch(() => {
      if (!signal.aborted) setFailed(true);
    });
    return () => controller.abort();
  }, [scope, filter, retry]);
  const lists = playlists?.scope === scope ? playlists.lists : undefined;
  const ids = filter.startsWith("list:")
    ? lists?.get(filter.slice(5))
    : feed?.scope === scope && feed.kind === filter
      ? feed.ids
      : undefined;
  return {
    lists: [...(lists?.keys() ?? [])],
    hidden: filter === "hidden" && feed?.scope === scope ? feed.hidden : undefined,
    ids,
    pending:
      libraries.length > 0 &&
      (filter.startsWith("list:")
        ? !lists
        : (filter === "favorite" || filter === "watchlist" || filter === "hidden") && !ids),
    retry: failed ? () => reload((n) => n + 1) : undefined,
  };
}

// Resolve personal selection above the grid so details and quick play
// use the same authorized set even when the grid unmounts.
export function useLibrarySelection(
  members: Member[],
  tab: string,
  entitySection?: string,
  constraints?: LibraryBrowseState,
  source = "",
) {
  const [params] = useSearchParams();
  const query = params.get("q") ?? "";
  const watch = params.get("watch") ?? "";
  const personal = usePersonal(members[0]?.pluginID);
  const [selection, choosePersonal] = useState("");
  const filterPersonal = personal && tab === "all" && !entitySection ? selection : "";
  const localMembers = members.filter(
    (m) => m.source === local && (!source || memberKey(m) === source),
  );
  const directory = useDirectory();
  const compatible = directory.members.filter((m) => m.pluginID === members[0]?.pluginID);
  const homes = compatible.filter((m) => m.source === local);
  // Hiding applies in every library, including those without personal state.
  const matchPeers = !!homes.length && members.some((m) => m.source !== local);
  const native = useLocalMembership(
    personal && tab === "all" && !entitySection ? (matchPeers ? homes : localMembers) : [],
    filterPersonal,
  );
  // Never add a local file to a linked-only selection. Keep other active
  // browse constraints authoritative when the card lacks their metadata.
  const hiddenLocal = (native.hidden ?? []).filter(
    ({ item }) =>
      localMembers.some((m) => m.id === item.libraryID) &&
      (!query || item.title.toLowerCase().includes(query.toLowerCase())) &&
      !watch &&
      !(
        constraints &&
        (constraints.watch ||
          constraints.minRating ||
          constraints.quality ||
          constraints.decade ||
          constraints.yearFrom ||
          constraints.yearTo ||
          Object.keys(constraints.groups).length)
      ),
  );
  return {
    personal,
    choosePersonal,
    filterPersonal,
    localMembers,
    compatible,
    matchPeers,
    native,
    hiddenLocal,
  };
}

export function MergedLibrary({
  selection,
  songbook = false,
  indexed,
  switcher,
  square = false,
  view,
  folders = [],
  containers,
  entitySection,
  shelves,
  catalog,
  group,
  allLabel,
  title,
  members,
  rows: rawRows,
  tab,
  mode,
  chooseMode,
  busy,
  complete,
  canPlay,
  play,
  playList,
  itemKey,
  footer,
}: {
  selection: ReturnType<typeof useLibrarySelection>;
  switcher?: ReactNode;
  square?: boolean;
  view?: string;
  folders?: string[];
  songbook?: boolean;
  indexed?: ReturnType<typeof combineIndexes> & {
    state: LibraryBrowseState;
    jump: (i: number) => void;
  };
  catalog?: CatalogIndex;
  containers?: Containers;
  entitySection?: string;
  shelves?: { section: Section; rows: Hit[][] }[];
  group?: string;
  allLabel?: Section["title"];
  title: string;
  members: Member[];
  rows: Hit[][];
  tab: string;
  mode: LibraryViewMode;
  chooseMode: (mode: LibraryViewMode) => void;
  busy: boolean;
  complete: boolean;
  canPlay: (hit: Hit) => boolean;
  play: (hit: Hit) => void;
  playList?: (
    shuffle: boolean,
    select: (copies: Hit[], signal: AbortSignal) => Promise<Hit[]>,
  ) => void;
  itemKey: (hit: Hit) => string;
  footer: ReactNode;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const route = useParams();
  const { searchParams: params, requestedParams, requestParams } = useOptimisticSearchParams();
  const base = group
    ? "/merged/" + encodeURIComponent(group)
    : "/shared/" +
      encodeURIComponent(route.source ?? "") +
      "/" +
      encodeURIComponent(route.library ?? "");
  const source = group ? (params.get("source") ?? "") : "";
  const query = params.get("q") ?? "";
  const watch = params.get("watch") ?? "";
  const {
    personal,
    choosePersonal,
    filterPersonal,
    localMembers,
    compatible,
    matchPeers,
    native,
    hiddenLocal,
  } = selection;
  const ratings = !!personal && !!indexed?.state.minRating;
  const resolved = useNativeMatches(
    matchPeers ? rawRows.flat().filter((h) => h.source !== local) : [],
    compatible,
    ratings,
  );
  const hiddenMatches = new Map(
    native.hidden
      ?.filter((h) => /^media-sha256-[a-f0-9]{16,64}$/.test(h.item.id))
      .map((h) => [h.item.id, h.item.mediaClass]),
  );
  function selectRows(copies: Hit[], matches?: Map<string, NativeMatch>) {
    const selected: Hit[] = [];
    for (const copy of copies) {
      if (
        matchPeers &&
        !matches &&
        copy.source !== local &&
        /^media-sha256-[a-f0-9]{16,64}$/.test(copy.item.id)
      )
        continue;
      const match = matches?.get(matchKey(copy));
      if (match?.muted && !query.trim() && !filterPersonal) continue;
      const value: Personal | undefined =
        match && personal
          ? matchedPersonal(personal.get(copy), {
              engagement: match.card.engagement,
              rating: match.rating,
            })
          : personal?.get(copy);
      const hit = viewerCopy(copy, value ?? {});
      if (copy.source !== local && indexed) {
        const state = hit.item.engagement;
        if (indexed.state.watch === "watched" && !state?.completed) continue;
        if (indexed.state.watch === "unwatched" && state?.completed) continue;
        if (indexed.state.watch === "in-progress" && (state?.completed || !state?.positionSeconds))
          continue;
        if (indexed.state.minRating > (value?.rating ?? 0)) continue;
      }
      if (
        copy.source === local ||
        (match && filterPersonal && native.ids?.has(copy.item.id)) ||
        (copy.item.mediaClass && hiddenMatches.get(copy.item.id) === copy.item.mediaClass)
      ) {
        if (!filterPersonal || native.ids?.has(copy.item.id)) selected.push(hit);
        continue;
      }
      if (filterPersonal === "hidden" ? !value?.hidden : value?.hidden) continue;
      if (filterPersonal === "favorite" && !value?.favorite) continue;
      if (filterPersonal === "watchlist" && !value?.watchlisted) continue;
      if (filterPersonal.startsWith("list:") && !value?.lists?.includes(filterPersonal.slice(5)))
        continue;
      selected.push(hit);
    }
    return selected;
  }
  function visibleRows(groups: Hit[][]) {
    return groups.map((row) => selectRows(row, resolved.matches)).filter((row) => row.length > 0);
  }
  const rows = visibleRows(rawRows);
  const visible = rows;
  const fallback = browseRows(visible, params);
  const { sort, direction } = fallback;
  const items = indexed ? visible : fallback.items;
  const heading = displayString(allLabel, locale) || t("libraryViewAll");
  const link = (pivot: string) =>
    base + (pivot ? "/" + pivot : "") + (source ? "?" + new URLSearchParams({ source }) : "");
  const update = (patch: Record<string, string | undefined>) => {
    const next = new URLSearchParams(requestedParams);
    if ("source" in patch) {
      next.delete("folder");
      next.delete("parent");
      next.delete("part");
      next.delete("page");
    }
    for (const [key, value] of Object.entries(patch))
      if (value) next.set(key, value);
      else next.delete(key);
    requestParams(next);
  };
  const requestedSource = group ? requestedParams.get("source") : null;
  const sourceSelect = group && (
    <BrowseSelect
      id="merged-server"
      label={t("infoSource")}
      value={requestedSource || "all"}
      onChange={(v) => update({ source: v === "all" ? "" : v })}
      options={[
        { value: "all", label: t("circleAllServers") },
        ...members.map((m) => ({
          value: memberKey(m),
          label: (m.source === local ? t("circleDevelopment") : m.source) + " · " + m.title,
        })),
      ]}
    />
  );
  const card = (row: Hit[], section?: string) => {
    const hit = row[0];
    const key = itemKey(hit);
    const detail = new URLSearchParams(params);
    detail.set("item", key);
    if (section && !tab && !params.has("parent")) detail.set("shelf", section);
    return (
      <CatalogCard
        key={key}
        hit={hit}
        mode={tab === "all" || catalog?.selected ? mode : "poster"}
        to={"?" + detail}
        play={row.length === 1 && canPlay(hit) ? () => play(hit) : undefined}
      />
    );
  };
  const audioItems: SourceItem[] = entitySection
    ? rows.map(([hit]) => ({ ...hit.item, kind: "media" }))
    : [];
  const listening = isAudioListing(audioItems, {});
  function queueActions(groups: Hit[][]) {
    if (!playList) return null;
    if (
      !groups.some((group) =>
        group.some((h) => canPlay(h) && h.item.mediaClass === "audio" && !h.item.playsAlone),
      )
    )
      return null;
    async function select(copies: Hit[], signal: AbortSignal) {
      const matches = matchPeers
        ? await nativeMatches(copies, compatible, signal, ratings)
        : undefined;
      const allowed = selectRows(copies, matches);
      // The queue feed deduplicates by source and ID across later batches.
      for (const hit of hiddenLocal)
        if (
          hit.item.mediaClass === "audio" &&
          !hit.item.playsAlone &&
          canPlay(hit) &&
          !allowed.some((copy) => copy.item.id === hit.item.id && copy.source === local)
        )
          allowed.push(hit);
      if (entitySection) return allowed.sort(compareParts);
      if (indexed) return allowed;
      return browseRows(
        allowed.map((h) => [h]),
        params,
      ).items.flat();
    }
    return (
      <div className="flex flex-wrap gap-2">
        <Button disabled={busy || native.pending} onClick={() => playList(false, select)}>
          {t("libraryBrowsePlayAll")}
        </Button>
        <Button
          disabled={busy || native.pending}
          variant="outline"
          onClick={() => playList(true, select)}
        >
          {t("libraryBrowseShuffle")}
        </Button>
      </div>
    );
  }
  const shelf = entitySection ?? params.get("shelf");
  const continuing = rows.filter(
    ([h]) => !h.item.engagement?.completed && (h.item.engagement?.positionSeconds ?? 0) > 0,
  );
  const showLibrary = tab === "all";
  // Linked titles are left out until they are matched, so an empty view means nothing before then.
  const settled = complete && !resolved.pending && !resolved.retry;
  const scoped = members.filter((m) => !source || memberKey(m) === source);
  const groups = new Map<string, CatalogIndex["choices"]>();
  for (const choice of catalog?.choices ?? []) {
    const values = groups.get(choice.kind) ?? [];
    values.push(choice);
    groups.set(choice.kind, values);
  }
  const facets = tab === "collections" || tab === "categories";
  const count = Number(!!source) + Number(!!watch);
  // Blur can submit the search just before a filter click. Build both changes
  // from the requested URL while the grid still shows the applied one.
  const requestedMembers = requestedSource
    ? members.filter((m) => memberKey(m) === requestedSource)
    : members;
  const requested =
    requestedParams === params
      ? indexed?.state
      : comparableState(
          parseBrowseState(requestedParams),
          requestedMembers.length,
          requestedMembers.some((m) => m.source !== local),
        );
  // The index does not include the viewer's linked watch history or lists.
  const linked = usePersonalReadiness(
    members[0]?.pluginID,
    personal && showLibrary && !entitySection && view !== "folders"
      ? rawRows.flat().filter((copy) => copy.source !== local)
      : [],
  );
  const personalPending = resolved.pending || linked.pending || (native.pending && !native.retry);
  const browseReady =
    settled && !native.pending && !native.retry && !linked.pending && !linked.retry;
  const noMatches = browseReady && items.length === 0;
  const activeSource = members.find((m) => memberKey(m) === source);
  const emptyState =
    noMatches && indexed && (filterPersonal || hasBrowseFilters(indexed.state))
      ? {
          state: indexed.state,
          source: activeSource?.source === local ? t("circleDevelopment") : activeSource?.source,
          clearPersonal: filterPersonal ? () => choosePersonal("") : undefined,
        }
      : undefined;
  return (
    <div className="flex flex-col gap-5">
      <LibraryHeading
        heading={title}
        aside={
          songbook && !tab ? (
            members.length > 1 ? (
              sourceSelect
            ) : null
          ) : showLibrary && !entitySection && view !== "folders" ? (
            (browseReady || (complete && !busy && personalPending)) && (
              <p role="status" className="text-sm text-muted-foreground">
                {browseReady ? t("libraryBrowseCount", { count: items.length }) : t("loading")}
              </p>
            )
          ) : (
            <PosterSizeControl className="ml-auto" />
          )
        }
      >
        <LibraryPivotLinks songbook={songbook} href={(path) => link(path.slice(1))} />
      </LibraryHeading>
      {source && !facets && !(songbook && !tab) && (
        <div className="flex items-center gap-2 text-sm text-muted-foreground">
          {activeSource && (
            <span>
              {activeSource.source === local ? t("circleDevelopment") : activeSource.source} ·{" "}
              {activeSource.title}
            </span>
          )}
          <Button variant="ghost" size="sm" onClick={() => update({ source: "" })}>
            {t("circleAllServers")}
          </Button>
        </div>
      )}
      {showLibrary && !indexed && switcher}
      {showLibrary && !listening && (entitySection || view === "folders") && (
        <div className="bf-browse-toolbar">
          {group && (
            <BrowseFilters count={Number(!!source)} onClear={() => update({ source: "" })}>
              {sourceSelect}
            </BrowseFilters>
          )}
          <LibraryDisplayToggle mode={mode} onChange={chooseMode} />
        </div>
      )}
      {!tab && !shelf && shelves && (localMembers.length > 0 || scoped.some((m) => m.stations)) && (
        <SmartStationsShelf
          key={JSON.stringify(scoped.map(memberKey))}
          members={scoped}
          libraryID={localMembers[0]?.id ?? ""}
        />
      )}
      {(resolved.retry || native.retry || linked.retry) && !(songbook && !tab) && (
        <div className="flex flex-wrap items-center gap-2">
          <InlineAlert tone="danger">
            {t(linked.retry ? "libraryBrowseActivityFailed" : "libraryBrowseLoadFailed")}
          </InlineAlert>
          <Button
            variant="outline"
            onClick={() => {
              resolved.retry?.();
              native.retry?.();
              linked.retry?.();
            }}
          >
            {t("tryAgain")}
          </Button>
        </div>
      )}
      {songbook && !tab ? (
        scoped.length > 0 && (
          <MergedSongbook
            key={JSON.stringify([scoped, localMembers])}
            members={scoped}
            hostIDs={localMembers.map((m) => m.id)}
            compatible={matchPeers ? compatible : undefined}
          />
        )
      ) : facets ? (
        <>
          {catalog?.pending && <p role="status">{t("loading")}</p>}
          {!!catalog?.failed.length && (
            <div role="alert">
              {t("circleUnavailable", { source: catalog.failed.join(", ") })}
              <Button variant="ghost" onClick={catalog.retry}>
                {t("circleRetry")}
              </Button>
            </div>
          )}
          {params.has("bucket") ? (
            <>
              <Link className="bf-category-back" to={link(tab)}>
                {t("back")}
              </Link>
              {catalog?.selected && (
                <>
                  <SectionHeading title={catalog.selected.name} />
                  <ul
                    className={libraryViewClass(mode)}
                    aria-label={catalog.selected.name}
                    aria-busy={busy}
                  >
                    {rows.map((row) => card(row))}
                  </ul>
                  {footer}
                </>
              )}
              {settled && !catalog?.pending && !rows.length && (
                <p className="bf-empty">{t("circleNoMatchingTitles")}</p>
              )}
            </>
          ) : (
            <>
              {Array.from(groups, ([kind, choices]) => (
                <section className="flex flex-col gap-3" key={kind}>
                  {kind && (
                    <SectionHeading
                      title={(choices[0].title && displayString(choices[0].title, locale)) || kind}
                    />
                  )}
                  <ul className={kind ? "bf-category-chips" : "bf-tile-grid"}>
                    {choices.map((choice) => (
                      <li key={choice.key}>
                        <Link
                          className={kind ? "bf-chip" : "bf-tile"}
                          to={
                            "?" +
                            new URLSearchParams({
                              ...(source ? { source } : {}),
                              bucket: choice.key,
                            })
                          }
                        >
                          {choice.name}
                        </Link>
                      </li>
                    ))}
                  </ul>
                </section>
              ))}
              {catalog && !catalog.pending && !catalog.failed.length && !groups.size && (
                <p className="bf-empty">
                  {t(tab === "collections" ? "libraryCollectionsEmpty" : "libraryCategoriesEmpty")}
                </p>
              )}
            </>
          )}
        </>
      ) : view === "folders" ? (
        <>
          {group && !source ? (
            <div className="bf-pivots">
              {members.map((m) => (
                <Button
                  key={memberKey(m)}
                  variant="ghost"
                  onClick={() => update({ source: memberKey(m) })}
                >
                  {m.source === local ? t("circleDevelopment") : m.source} · {m.title}
                </Button>
              ))}
            </div>
          ) : (
            <>
              <nav className="bf-pivots">
                {[t("libraryBrowseViewFolders"), ...params.getAll("folder")].map((name, i) => {
                  const url = new URLSearchParams({
                    view: "folders",
                    ...(source ? { source } : {}),
                  });
                  for (const segment of params.getAll("folder").slice(0, i))
                    url.append("folder", segment);
                  return (
                    <Link className="bf-pivot" key={url.toString()} to={"?" + url}>
                      {name}
                    </Link>
                  );
                })}
              </nav>
              <ul className="bf-tile-grid">
                {folders.map((name) => {
                  const url = new URLSearchParams(params);
                  url.append("folder", name);
                  return (
                    <li key={name}>
                      <Link className="bf-tile" to={"?" + url}>
                        {name}
                      </Link>
                    </li>
                  );
                })}
              </ul>
              <ul className={libraryViewClass(mode)} aria-label={title}>
                {rows.map((row) => card(row))}
              </ul>
              {footer}
            </>
          )}
        </>
      ) : showLibrary && !entitySection ? (
        <>
          {(personal || (indexed && sourceSelect)) && (
            <div className="bf-browse-scope">
              {personal && (
                <BrowseSelect
                  id="personal"
                  label={t("circlePersonal")}
                  value={filterPersonal || "all"}
                  onChange={(v) => choosePersonal(v === "all" ? "" : v)}
                  options={[
                    { value: "all", label: t("libraryBrowseAny") },
                    { value: "favorite", label: t("favoritesTitle") },
                    { value: "watchlist", label: t("circleWatchlist") },
                    { value: "hidden", label: t("hiddenItemsLabel") },
                    ...Array.from(new Set([...native.lists, ...personal.lists])).map((list) => ({
                      value: "list:" + list,
                      label: list,
                    })),
                  ]}
                />
              )}
              {indexed && sourceSelect}
            </div>
          )}
          {queueActions(items)}
          {indexed && requested ? (
            <>
              <LibraryBrowseToolbar
                allowedSorts={
                  scoped.length > 1
                    ? sorts
                    : scoped.some((m) => m.source !== local)
                      ? LIBRARY_SORTS.filter(
                          (s) => !["rating", "plays", "last-watched", "timeline"].includes(s),
                        )
                      : undefined
                }
                state={requested}
                emptyState={emptyState}
                facets={indexed.facets}
                audioOnly={square}
                libraryName={title}
                leading={switcher}
                trailing={
                  <>
                    <PosterSizeControl />
                    <LibraryDisplayToggle mode={mode} onChange={chooseMode} />
                  </>
                }
                onUpdate={(patch) => {
                  const next = browseStateParams({ ...requested, ...patch });
                  if (requestedSource) next.set("source", requestedSource);
                  next.set("view", "media");
                  requestParams(next);
                }}
              />
              {indexed.letters.length > 1 &&
                indexed.state.sort === "title" &&
                indexed.state.direction === "asc" && (
                  <LibraryLetterRail
                    letters={indexed.letters}
                    current={null}
                    onJump={indexed.jump}
                  />
                )}
            </>
          ) : (
            <div className="bf-browse-toolbar">
              <BrowseSearch
                value={requestedParams.get("q") ?? ""}
                label={t("libraryBrowseSearchLabel", { library: title })}
                onCommit={(q) => update({ q })}
              />
              <div className="bf-browse-toolbar-end">
                <BrowseFilters count={count} onClear={() => update({ source: "", watch: "" })}>
                  {sourceSelect}
                  <BrowseSelect
                    id="merged-watch"
                    label={t("gridProgressLabel")}
                    value={watch || "any"}
                    onChange={(v) => update({ watch: v === "any" ? "" : v })}
                    options={[
                      { value: "any", label: t("libraryBrowseAny") },
                      ...LIBRARY_WATCH_STATES.map((v) => ({ value: v, label: t(WATCH_LABELS[v]) })),
                    ]}
                  />
                </BrowseFilters>
                <SortMenu
                  sorts={sorts}
                  sort={sort}
                  direction={direction}
                  onUpdate={(patch) =>
                    update(patch.sort ? { sort: patch.sort } : { direction: patch.direction })
                  }
                />
                <PosterSizeControl />
                <LibraryDisplayToggle mode={mode} onChange={chooseMode} />
              </div>
            </div>
          )}
          <ul
            className={libraryViewClass(mode)}
            aria-label={title}
            aria-busy={busy || personalPending}
          >
            {items.map((row) => card(row))}
          </ul>
          {noMatches && !emptyState && <p className="bf-empty">{t("circleNoMatchingTitles")}</p>}
          {footer}
        </>
      ) : shelves ? (
        <>
          {shelf && (!showLibrary || params.has("parent")) && (
            <Link
              className="bf-category-back"
              to={
                showLibrary
                  ? "?" +
                    new URLSearchParams({
                      ...(source ? { source } : {}),
                      view: shelf,
                      ...(params.has("find") ? { find: params.get("find") ?? "" } : {}),
                    })
                  : params.has("parent")
                    ? "?" +
                      new URLSearchParams({
                        ...(source ? { source } : {}),
                        shelf,
                        ...(params.has("find") ? { find: params.get("find") ?? "" } : {}),
                      })
                    : link("")
              }
            >
              {t("back")}
            </Link>
          )}
          {shelves.map(({ section, rows: shelfRows }) => {
            if (shelf && section.id !== shelf) return null;
            if (
              section.source?.kind === "entity-items" &&
              section.source.entityKind &&
              !section.source.fieldFilters
            ) {
              return (
                <EntityShelf
                  singlePeer={!group}
                  key={section.id}
                  section={section}
                  members={members.filter((m) => !source || memberKey(m) === source)}
                  chosen={section.id === entitySection ? containers : undefined}
                  tab={tab}
                  shelf={shelf}
                  square={square}
                  mode={showLibrary ? mode : "poster"}
                  rows={rows}
                  card={card}
                  tracks={
                    listening && section.id === entitySection ? (
                      <SharedTracks
                        rows={rows}
                        canPlay={canPlay}
                        itemKey={itemKey}
                        play={play}
                        queueActions={queueActions}
                      />
                    ) : null
                  }
                  footer={footer}
                />
              );
            }
            const entries = visibleRows(shelfRows);
            if (!entries.length) return null;
            const name = displayString(section.title, locale);
            if (shelf || section.kind === "grid")
              return (
                <section key={section.id} className="flex flex-col gap-3">
                  <SectionHeading
                    title={name}
                    seeAll={
                      shelf
                        ? undefined
                        : { href: link("all") + (source ? "&" : "?") + "view=media", state: null }
                    }
                  />
                  <ul className={libraryViewClass("poster")} aria-label={name}>
                    {entries.map((row) => card(row, section.id))}
                  </ul>
                  {shelf && footer}
                </section>
              );
            const target = new URLSearchParams(source ? { source } : {});
            target.set("shelf", section.id);
            return (
              <Shelf key={section.id} title={name} seeAll={{ href: "?" + target, state: null }}>
                {entries.slice(0, 36).map((row) => card(row, section.id))}
              </Shelf>
            );
          })}
          {busy && <p role="status">{t("loading")}</p>}
          {settled &&
            !shelves.some(({ section }) => section.source.kind === "entity-items") &&
            !rows.length && <p className="bf-empty">{t("circleNoMatchingTitles")}</p>}
        </>
      ) : (
        <>
          {!!continuing.length && (
            <Shelf
              title={t(
                continuing[0][0].item.mediaClass === "audio"
                  ? "lensOverlayContinueListening"
                  : "lensOverlayContinueWatching",
              )}
            >
              {continuing.map((row) => card(row))}
            </Shelf>
          )}
          {!!rows.length && (
            <Shelf title={heading} seeAll={{ href: link("all"), state: null }}>
              {rows.slice(0, 48).map((row) => card(row))}
            </Shelf>
          )}
          {busy && <p role="status">{t("loading")}</p>}
          {settled && (!entitySection || shelf !== entitySection) && !rows.length && (
            <p className="bf-empty">{t("circleNoMatchingTitles")}</p>
          )}
        </>
      )}
    </div>
  );
}

export function SharedTracks({
  rows,
  play,
  canPlay,
  itemKey,
  queueActions,
  title,
}: {
  rows: Hit[][];
  play: (hit: Hit) => void;
  canPlay: (hit: Hit) => boolean;
  itemKey: (hit: Hit) => string;
  queueActions?: (groups: Hit[][]) => ReactNode;
  title?: string;
}) {
  const [params] = useSearchParams();
  const t = useT();
  const current = useSourceQueue()?.current;
  const transport = useDockedTransport(
    current && current.source !== local ? entryKey(current) : undefined,
  );
  if (!rows.length) return null;
  const audioItems: SourceItem[] = rows.map(([hit]) => ({ ...hit.item, kind: "media" }));
  const copies = new Map(audioItems.map((item, i) => [item, rows[i]]));
  const metadata = Object.fromEntries(
    audioItems.flatMap((item) => {
      const info = listedRow(item);
      return info ? [[item.id, info]] : [];
    }),
  );
  const tracks = albumTrackRows(audioItems, metadata, new Set());
  return (
    <>
      {queueActions?.(tracks.map((track) => copies.get(track.item)!))}
      <ContainerTracks
        title={title}
        tracks={tracks}
        renderRow={(track) => {
          const row = copies.get(track.item)!;
          const hit = row[0];
          const key = itemKey(hit);
          const mediaID = hit.source === local ? hit.item.id : entryKey(hit);
          const active = transport?.mediaID === mediaID ? transport : null;
          const playing = active && !active.paused;
          const detail = new URLSearchParams(params);
          detail.set("item", key);
          return (
            <li key={key} className="bf-card-shell bf-track">
              <Link className="bf-track-row" aria-label={track.item.title} to={"?" + detail}>
                <TrackCopy row={track} playing={!!playing} />
              </Link>
              {row.length === 1 && canPlay(hit) && (
                <div className="bf-child-actions">
                  <Button
                    variant="ghost"
                    className="bf-row-play bf-track-play-slot"
                    aria-label={
                      playing
                        ? [t("pause"), track.item.title].join(" · ")
                        : t("trackPlay", { title: track.item.title })
                    }
                    onClick={active ? active.toggle : () => play(hit)}
                  >
                    {playing ? (
                      <Pause aria-hidden fill="currentColor" />
                    ) : (
                      <Play aria-hidden fill="currentColor" />
                    )}
                  </Button>
                </div>
              )}
            </li>
          );
        }}
      />
    </>
  );
}
