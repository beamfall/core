import { Bookmark, Check, PanelRight, Play, Search, X } from "lucide-react";
import {
  type KeyboardEvent,
  type MouseEvent,
  startTransition,
  useCallback,
  useContext,
  useDeferredValue,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, useNavigate } from "react-router";
import { useCardImageSizes } from "@/components/chrome/posterSize";
import { buttonVariants } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { NativeSelect } from "@/components/ui/select";
import { displayString } from "@/lib/display";
import { fetchEntity, fetchSourceItems } from "@/lib/graphql";
import type {
  EntityFieldInfo,
  EntityInfo,
  GenericMediaInfo,
  SourceItem,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { plainTextLine } from "@/lib/plainText";
import { useViewerIdentity } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import { readViewerCache, writeViewerCache } from "@/lib/viewerCache";
import { ItemActions, itemTargetFor } from "../actions";
import { useEngagementEpoch } from "../actions/engagementSync";
import { artworkBucketURL, artworkSlotURL, artworkSrcSet } from "../lib/artwork";
import { cardAccessibleName, cardRating, cardState } from "../lib/cardState";
import { groupHeading, textOverview } from "../lib/containerPage";
import {
  entityFacts,
  entityOffersWatchActions,
  entitySummary,
  heroFields,
  heroGroups,
} from "../lib/entityHero";
import { entityLinkState } from "../lib/entityPreview";
import { mediaPath } from "../lib/mediaAddress";
import {
  fetchMedia,
  fetchMediaDetailFields,
  type MediaDetail,
  mediaDetailCacheKey,
  mediaLinkState,
} from "../lib/mediaDetail";
import { castGroups, creditsWithJob, filmographyOrder } from "../lib/people";
import { streamFacts } from "../lib/streamFacts";
import { detailFacts, fieldDisplayValue, formatScore, runtimeParts } from "../lib/viewerFields";
import {
  navTitleState,
  type PlayerNavState,
  playQueueOf,
  queueWindow,
  rememberFullCatalogQueue,
} from "../lib/watchQueue";
import { preloadPlayer } from "../player/preload";
import { shownVersion, useMediaTracks } from "./MediaTrackPickers";
import { PosterGlyph } from "./PosterGlyph";

export type EntityBrowseFilter = "all" | "unwatched" | "watched" | "watchlist";
export type EntityBrowseSort = "default" | "title" | "newest" | "oldest" | "rating";

const CARD_BUCKETS = ["w320", "w640"] as const;
const DIRECTOR_JOBS = ["Director"];
const WRITER_JOBS = ["Writer", "Screenplay"];
const CAST_PREVIEW_LIMIT = 8;
const WATCHLIST_PAGE_SIZE = 200;
const WATCHLIST_MAX_ITEMS = 2000;
const MASTER_DETAIL_MIN_ITEMS = 6;
const SPATIAL_TOLERANCE_PX = 2;
const SPATIAL_PERP_WEIGHT = 2;

type SpatialDirection = "ArrowLeft" | "ArrowRight" | "ArrowUp" | "ArrowDown";

const GRID_KEY_MOVES: Record<string, SpatialDirection | "first" | "last"> = {
  Home: "first",
  End: "last",
  ArrowLeft: "ArrowLeft",
  ArrowRight: "ArrowRight",
  ArrowUp: "ArrowUp",
  ArrowDown: "ArrowDown",
};

/**
 * Whether an Entity's non-container, non-audio media listing should render as
 * the two-pane poster & live detail browser (Genre, Studio, Tag, Collection,
 * and non-audio Person filmography).
 */
export function usesMasterDetailBrowse(
  entity: EntityInfo | null,
  items: readonly SourceItem[],
): boolean {
  if (!entity || entity.archetype === "container" || entity.audioForm) return false;
  if (!items.some((item) => item.kind === "media" || item.kind === "entity")) return false;
  if (items.every((item) => item.mediaClass === "audio")) return false;
  return (
    entity.archetype === "category" ||
    entity.archetype === "person" ||
    /^(genre|studio|tag|collection)$/i.test(entity.kind)
  );
}

function isModifiedClick(event: MouseEvent): boolean {
  return event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0;
}

function isItemWatched(item: SourceItem, overrides: Readonly<Record<string, boolean>>): boolean {
  if (Object.hasOwn(overrides, item.id)) return overrides[item.id];
  if (item.engagement?.completed === true) return true;
  if (item.kind === "entity" && item.engagement) {
    if (item.engagement.remainingCount !== undefined) {
      return item.engagement.remainingCount === 0;
    }
    if ((item.engagement.totalCount ?? 0) > 0) {
      return true;
    }
  }
  return false;
}

function applyWatchedOverride(
  item: SourceItem,
  overrides: Readonly<Record<string, boolean>>,
): SourceItem {
  if (!Object.hasOwn(overrides, item.id)) return item;
  const watched = overrides[item.id];
  const engagement = item.engagement;
  const remainingCount = watched
    ? 0
    : engagement?.remainingCount && engagement.remainingCount > 0
      ? engagement.remainingCount
      : engagement?.totalCount && engagement.totalCount > 0
        ? engagement.totalCount
        : engagement?.remainingCount;
  return {
    ...item,
    engagement: {
      ...engagement,
      completed: watched,
      ...(remainingCount !== undefined ? { remainingCount } : {}),
    },
  };
}

function matchesSearch(item: SourceItem, query: string, locale: string): boolean {
  if (!query) return true;
  const haystacks = [
    item.title,
    item.year ? String(item.year) : "",
    displayString(item.subtitle, locale),
    item.summary ?? "",
    item.byline?.join(" ") ?? "",
  ];
  return haystacks.some((value) => value.toLocaleLowerCase().includes(query));
}

function sortItems(
  items: readonly SourceItem[],
  sort: EntityBrowseSort,
  locale: string,
  personDefault: boolean,
): SourceItem[] {
  if (sort === "default") {
    return personDefault ? filmographyOrder(items) : [...items];
  }
  const indexed = items.map((item, index) => ({ item, index }));
  indexed.sort((a, b) => {
    switch (sort) {
      case "title":
        return (
          a.item.title.localeCompare(b.item.title, locale, { sensitivity: "base" }) ||
          a.index - b.index
        );
      case "newest": {
        const ya = a.item.year ?? Number.NEGATIVE_INFINITY;
        const yb = b.item.year ?? Number.NEGATIVE_INFINITY;
        return yb - ya || a.index - b.index;
      }
      case "oldest": {
        const ya = a.item.year ?? Number.POSITIVE_INFINITY;
        const yb = b.item.year ?? Number.POSITIVE_INFINITY;
        return ya - yb || a.index - b.index;
      }
      case "rating": {
        const ra = a.item.audienceScore ?? -1;
        const rb = b.item.audienceScore ?? -1;
        return rb - ra || a.index - b.index;
      }
    }
  });
  return indexed.map((entry) => entry.item);
}

function findSpatialCandidate(
  links: readonly HTMLAnchorElement[],
  current: HTMLAnchorElement,
  direction: SpatialDirection,
): HTMLAnchorElement | null {
  const currentRect = current.getBoundingClientRect();
  const hasLayout = links.some((el) => {
    const r = el.getBoundingClientRect();
    return r.width > 0 || r.height > 0;
  });
  const currentIndex = links.indexOf(current);
  if (currentIndex < 0) return null;

  if (!hasLayout) {
    // Headless DOM (jsdom) reports zero rects; fall back cleanly to list order.
    const delta = direction === "ArrowRight" || direction === "ArrowDown" ? 1 : -1;
    const next = currentIndex + delta;
    return next >= 0 && next < links.length ? links[next] : null;
  }

  const curCenterX = currentRect.left + currentRect.width / 2;
  const curCenterY = currentRect.top + currentRect.height / 2;

  let bestOverlap: { el: HTMLAnchorElement; gap: number; perp: number } | null = null;
  let bestFallback: { el: HTMLAnchorElement; score: number } | null = null;

  for (const candidate of links) {
    if (candidate === current) continue;
    if (typeof candidate.checkVisibility === "function" && !candidate.checkVisibility()) continue;
    const rect = candidate.getBoundingClientRect();
    if (rect.width === 0 && rect.height === 0) continue;

    let gap = 0;
    let overlaps = false;
    let perpOffset = 0;
    const candCenterX = rect.left + rect.width / 2;
    const candCenterY = rect.top + rect.height / 2;

    if (direction === "ArrowRight") {
      if (rect.left < currentRect.right - SPATIAL_TOLERANCE_PX) continue;
      gap = Math.max(0, rect.left - currentRect.right);
      overlaps = rect.bottom > currentRect.top && rect.top < currentRect.bottom;
      perpOffset = Math.abs(candCenterY - curCenterY);
    } else if (direction === "ArrowLeft") {
      if (rect.right > currentRect.left + SPATIAL_TOLERANCE_PX) continue;
      gap = Math.max(0, currentRect.left - rect.right);
      overlaps = rect.bottom > currentRect.top && rect.top < currentRect.bottom;
      perpOffset = Math.abs(candCenterY - curCenterY);
    } else if (direction === "ArrowDown") {
      if (rect.top < currentRect.bottom - SPATIAL_TOLERANCE_PX) continue;
      gap = Math.max(0, rect.top - currentRect.bottom);
      overlaps = rect.right > currentRect.left && rect.left < currentRect.right;
      perpOffset = Math.abs(candCenterX - curCenterX);
    } else {
      if (rect.bottom > currentRect.top + SPATIAL_TOLERANCE_PX) continue;
      gap = Math.max(0, currentRect.top - rect.bottom);
      overlaps = rect.right > currentRect.left && rect.left < currentRect.right;
      perpOffset = Math.abs(candCenterX - curCenterX);
    }

    if (overlaps) {
      if (
        !bestOverlap ||
        gap < bestOverlap.gap ||
        (gap === bestOverlap.gap && perpOffset < bestOverlap.perp)
      ) {
        bestOverlap = { el: candidate, gap, perp: perpOffset };
      }
    } else {
      const score = gap + SPATIAL_PERP_WEIGHT * perpOffset;
      if (!bestFallback || score < bestFallback.score) {
        bestFallback = { el: candidate, score };
      }
    }
  }

  return bestOverlap?.el ?? bestFallback?.el ?? null;
}

function runtimeText(seconds: number | undefined, t: ReturnType<typeof useT>): string {
  if (!seconds || !Number.isFinite(seconds) || seconds < 60) return "";
  const parts = runtimeParts(seconds);
  return parts.hours > 0
    ? t("mediaDetailRuntimeHours", parts)
    : t("mediaDetailRuntimeMinutes", { minutes: parts.minutes });
}

/**
 * Two-pane poster grid & live detail inspector with in-page search, watch
 * state filter pills, sort order, keyboard spatial navigation, and split-view
 * toggle for non-container / non-audio Entity media lists.
 */
export function EntityMasterDetailBrowse({
  entity,
  items,
  label,
  heading,
  headingCount,
}: {
  entity: EntityInfo | null;
  items: readonly SourceItem[];
  label: string;
  heading?: string;
  headingCount?: number;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const identity = useViewerIdentity();
  const navigate = useNavigate();
  const cardImageSizes = useCardImageSizes();
  const engagementEpoch = useEngagementEpoch();

  const searchId = useId();
  const sortId = useId();
  const gridRef = useRef<HTMLUListElement | null>(null);
  const searchInputRef = useRef<HTMLInputElement | null>(null);

  const entityKey = entity?.id ?? "";
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState<EntityBrowseFilter>("all");
  const [sort, setSort] = useState<EntityBrowseSort>("default");
  const [splitView, setSplitView] = useState(true);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [failedPosters, setFailedPosters] = useState<Record<string, true>>({});
  const [watchedOverrides, setWatchedOverrides] = useState<Record<string, boolean>>({});
  const [watchlistRequested, setWatchlistRequested] = useState(false);
  const [watchlistState, setWatchlistState] = useState<{
    key: string;
    ids: Set<string>;
    loading: boolean;
  }>({ key: "", ids: new Set(), loading: false });

  useEffect(() => {
    setSearch("");
    setFilter("all");
    setSort("default");
    setSelectedId(null);
    setWatchedOverrides({});
    setWatchlistRequested(false);
  }, [entityKey]);

  const watchlistLoadKey = `${identity ?? ""}:${engagementEpoch}`;

  useEffect(() => {
    if (filter !== "watchlist" && !watchlistRequested) return;
    if (!watchlistRequested) setWatchlistRequested(true);
    let alive = true;
    const controller = new AbortController();
    setWatchlistState((prev) => ({ ...prev, loading: true }));
    (async () => {
      const ids = new Set<string>();
      for (let offset = 0; offset < WATCHLIST_MAX_ITEMS; offset += WATCHLIST_PAGE_SIZE) {
        const page = await fetchSourceItems(
          {
            kind: "watchlist",
            libraryID: "",
            entityID: "",
            fieldFilters: null,
            entityFilter: null,
            limit: WATCHLIST_PAGE_SIZE,
            offset,
          },
          controller.signal,
        );
        if (!alive) return;
        for (const entry of page) ids.add(entry.id);
        if (page.length < WATCHLIST_PAGE_SIZE) break;
      }
      if (alive) {
        setWatchlistState({ key: watchlistLoadKey, ids, loading: false });
      }
    })().catch(() => {
      if (alive) {
        setWatchlistState((prev) => ({ ...prev, loading: false }));
      }
    });
    return () => {
      alive = false;
      controller.abort();
    };
  }, [filter, watchlistRequested, watchlistLoadKey]);

  const deferredSearch = useDeferredValue(search);
  const normalizedQuery = deferredSearch.trim().toLocaleLowerCase();
  const isPerson = entity?.archetype === "person";

  const filteredItems = useMemo(() => {
    const matched = items.filter((item) => {
      if (!matchesSearch(item, normalizedQuery, displayLocale)) return false;
      if (filter === "watched") return isItemWatched(item, watchedOverrides);
      if (filter === "unwatched") return !isItemWatched(item, watchedOverrides);
      if (filter === "watchlist") return watchlistState.ids.has(item.id);
      return true;
    });
    return sortItems(matched, sort, displayLocale, isPerson);
  }, [
    items,
    normalizedQuery,
    displayLocale,
    filter,
    watchedOverrides,
    watchlistState.ids,
    sort,
    isPerson,
  ]);

  const selectedItem = useMemo(() => {
    if (filteredItems.length === 0) return null;
    return (selectedId && filteredItems.find((item) => item.id === selectedId)) || filteredItems[0];
  }, [filteredItems, selectedId]);

  const filteredQueue = useMemo(() => playQueueOf(filteredItems), [filteredItems]);

  const queueForItem = useCallback(
    (item: SourceItem): PlayerNavState => {
      const state: PlayerNavState = { ...navTitleState(identity, item.title) };
      if (identity && filteredQueue.length > 0) {
        const windowed = queueWindow(filteredQueue, item.id);
        const catalogKey = rememberFullCatalogQueue(identity, windowed, filteredQueue);
        state.queue = windowed;
        state.queueIdentity = identity;
        state.explicitQueue = true;
        if (catalogKey) state.catalogKey = catalogKey;
      }
      return state;
    },
    [identity, filteredQueue],
  );

  const playMedia = useCallback(
    (item: SourceItem) => {
      if (item.locked || item.kind !== "media") return;
      const routeKind = item.mediaClass === "image" ? "view" : "watch";
      navigate(mediaPath(routeKind, item.id), { state: queueForItem(item) });
    },
    [navigate, queueForItem],
  );

  const openItemFullPage = useCallback(
    (item: SourceItem) => {
      if (item.kind === "entity") {
        navigate(`/entity/${encodeURIComponent(item.id)}`, {
          state: entityLinkState(item, identity),
        });
        return;
      }
      const base = mediaLinkState(item, identity);
      const queue = queueForItem(item);
      navigate(mediaPath("media", item.id), {
        state: base ? { ...base, ...queue } : queue,
      });
    },
    [identity, navigate, queueForItem],
  );

  const activateCard = useCallback(
    (item: SourceItem) => {
      if (item.kind === "media" && !item.locked) {
        playMedia(item);
        return;
      }
      openItemFullPage(item);
    },
    [openItemFullPage, playMedia],
  );

  function handleGridKeyDown(event: KeyboardEvent<HTMLUListElement>) {
    if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
    const grid = gridRef.current;
    if (!grid) return;

    const target = event.target as HTMLElement | null;
    if (!target || target.matches(":read-write, select, button")) return;

    const move = GRID_KEY_MOVES[event.key];
    if (!move) return;

    const links = Array.from(grid.querySelectorAll<HTMLAnchorElement>("a.bf-master-detail-card"));
    if (links.length === 0) return;

    const activeLink = target.closest<HTMLAnchorElement>("a.bf-master-detail-card");
    if (!activeLink) return;

    let next: HTMLAnchorElement | null = null;
    if (move === "first") {
      next = links[0];
    } else if (move === "last") {
      next = links[links.length - 1];
    } else {
      next = findSpatialCandidate(links, activeLink, move);
    }

    if (!next) return;
    event.preventDefault();
    const nextId = next.dataset.itemId;
    if (nextId) setSelectedId(nextId);
    next.focus();
    next.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }

  const handleWatchedChange = useCallback((mediaID: string, watched: boolean) => {
    setWatchedOverrides((prev) =>
      prev[mediaID] === watched ? prev : { ...prev, [mediaID]: watched },
    );
  }, []);

  if (items.length === 0) return null;

  const gridHeading = heading ?? (isPerson ? t("personAppearsIn") : "");
  const gridLabel = gridHeading || label;
  const showMasterDetail = items.length >= MASTER_DETAIL_MIN_ITEMS;
  const isSplitActive = showMasterDetail && splitView;
  const hasActiveFilter = search.trim() !== "" || filter !== "all";

  return (
    <section className="bf-section bf-master-detail">
      {gridHeading && (
        <h2 className="bf-section-title">
          <span>{gridHeading}</span>
          {headingCount !== undefined && <span className="bf-section-count">{headingCount}</span>}
        </h2>
      )}
      {showMasterDetail && (
        <div className="bf-master-detail-toolbar">
          <div className="bf-browse-search">
            <label htmlFor={searchId} className="sr-only">
              {t("entityBrowseSearchLabel")}
            </label>
            <Search aria-hidden className="bf-browse-search-icon" />
            <Input
              ref={searchInputRef}
              id={searchId}
              type="search"
              enterKeyHint="search"
              autoComplete="off"
              spellCheck={false}
              placeholder={t("entityBrowseSearchPlaceholder")}
              value={search}
              onChange={(event) => setSearch(event.currentTarget.value)}
              className="h-8 pr-8 pl-8"
            />
            {search && (
              <button
                type="button"
                className="bf-browse-search-clear"
                aria-label={t("libraryBrowseSearchClear")}
                onClick={() => {
                  setSearch("");
                  searchInputRef.current?.focus();
                }}
              >
                <X aria-hidden className="size-4" />
              </button>
            )}
          </div>

          <div
            className="bf-view-switch bf-master-detail-filters"
            role="group"
            aria-label={t("entityBrowseFilterLabel")}
          >
            {(
              [
                ["all", t("entityBrowseFilterAll")],
                ["unwatched", t("entityBrowseFilterUnwatched")],
                ["watched", t("entityBrowseFilterWatched")],
                ["watchlist", t("entityBrowseFilterWatchlist")],
              ] as const
            ).map(([key, text]) => (
              <button
                key={key}
                type="button"
                className="bf-chip"
                aria-pressed={filter === key}
                onClick={() => startTransition(() => setFilter(key))}
              >
                {key === "watchlist" && <Bookmark aria-hidden className="size-3.5" />}
                {text}
              </button>
            ))}
          </div>

          <span className="bf-master-detail-count" aria-live="polite">
            {t("entityBrowseMatchCount", { shown: filteredItems.length, total: items.length })}
          </span>

          <div className="bf-master-detail-toolbar-end">
            <label htmlFor={sortId} className="sr-only">
              {t("entityBrowseSortLabel")}
            </label>
            <NativeSelect
              id={sortId}
              aria-label={t("entityBrowseSortLabel")}
              className="bf-master-detail-sort"
              value={sort}
              onValueChange={(value) => startTransition(() => setSort(value as EntityBrowseSort))}
            >
              <option value="default">{t("entityBrowseSortDefault")}</option>
              <option value="title">{t("entityBrowseSortTitle")}</option>
              <option value="newest">{t("entityBrowseSortNewest")}</option>
              <option value="oldest">{t("entityBrowseSortOldest")}</option>
              <option value="rating">{t("entityBrowseSortRating")}</option>
            </NativeSelect>

            <button
              type="button"
              className="bf-chip bf-master-detail-split-toggle"
              aria-pressed={splitView}
              onClick={() => startTransition(() => setSplitView((prev) => !prev))}
            >
              <PanelRight aria-hidden className="size-4" />
              {t("entityBrowseSplitView")}
            </button>
          </div>
        </div>
      )}

      <div className="bf-master-detail-layout" data-split={isSplitActive ? "true" : "false"}>
        <div className="bf-master-detail-list">
          {filteredItems.length === 0 ? (
            <div className="bf-master-detail-empty" role="status">
              <p>
                {filter === "watchlist" && watchlistState.loading
                  ? t("loading")
                  : t("entityBrowseEmpty")}
              </p>
              {hasActiveFilter && !(filter === "watchlist" && watchlistState.loading) && (
                <button
                  type="button"
                  className="bf-chip"
                  onClick={() => {
                    setSearch("");
                    startTransition(() => setFilter("all"));
                  }}
                >
                  {t("libraryBrowseClearAll")}
                </button>
              )}
            </div>
          ) : (
            <ul
              ref={gridRef}
              className={`bf-grid bf-master-detail-grid transition-opacity${
                filter === "watchlist" && watchlistState.loading ? " opacity-60" : ""
              }`}
              aria-label={gridLabel}
              aria-busy={filter === "watchlist" && watchlistState.loading ? true : undefined}
              onKeyDown={isSplitActive ? handleGridKeyDown : undefined}
            >
              {filteredItems.map((item, index) => {
                const isSelected = isSplitActive && selectedItem?.id === item.id;
                const isMedia = item.kind === "media";
                const effectiveItem = applyWatchedOverride(item, watchedOverrides);
                const state = cardState(effectiveItem, t);
                const rating = isMedia ? cardRating(effectiveItem, displayLocale, t) : undefined;
                const accessibleName = cardAccessibleName(effectiveItem, state, rating);
                const poster = artworkSlotURL(item, "poster") || artworkSlotURL(item, "thumb");
                const showArtwork = Boolean(poster) && !failedPosters[poster];
                const href = isMedia
                  ? mediaPath(item.mediaClass === "image" ? "view" : "media", item.id)
                  : `/entity/${encodeURIComponent(item.id)}`;
                const linkState = isMedia
                  ? mediaLinkState(item, identity)
                  : entityLinkState(item, identity);
                const entitySubtitle = !isMedia
                  ? displayString(item.subtitle, displayLocale).trim()
                  : "";
                const subline = [
                  item.year ? String(item.year) : "",
                  isMedia ? item.certification?.trim() : entitySubtitle,
                ]
                  .filter(Boolean)
                  .join(" · ");
                const quickPlayTitle = item.year ? `${item.title} (${item.year})` : item.title;

                return (
                  <li
                    key={item.id}
                    className="bf-card-shell bf-master-detail-item"
                    data-selected={isSelected ? "true" : undefined}
                    aria-posinset={index + 1}
                    aria-setsize={filteredItems.length}
                  >
                    <Link
                      to={href}
                      state={linkState}
                      data-item-id={item.id}
                      className="bf-card bf-master-detail-card"
                      aria-label={accessibleName}
                      aria-current={isSelected ? "true" : undefined}
                      tabIndex={isSplitActive ? (isSelected ? 0 : -1) : undefined}
                      onClick={(event) => {
                        if (isModifiedClick(event)) return;
                        if (isSplitActive) {
                          event.preventDefault();
                          setSelectedId(item.id);
                        }
                      }}
                      onDoubleClick={isSplitActive ? () => activateCard(item) : undefined}
                      onKeyDown={
                        isSplitActive
                          ? (event) => {
                              if (event.key === "Enter") {
                                event.preventDefault();
                                activateCard(item);
                              }
                            }
                          : undefined
                      }
                    >
                      <div className="bf-poster">
                        {showArtwork ? (
                          <img
                            src={artworkBucketURL(poster, "w320")}
                            srcSet={artworkSrcSet(poster, CARD_BUCKETS)}
                            sizes={cardImageSizes}
                            alt=""
                            loading={index < 6 ? "eager" : "lazy"}
                            fetchPriority={index < 6 ? "high" : undefined}
                            decoding="async"
                            onError={() =>
                              setFailedPosters((prev) =>
                                prev[poster] ? prev : { ...prev, [poster]: true },
                              )
                            }
                          />
                        ) : (
                          <PosterGlyph mediaClass={item.mediaClass} icon={item.placeholderIcon} />
                        )}
                        {state.progressPercent !== undefined && (
                          <span className="bf-card-progress" aria-hidden="true">
                            <span style={{ width: `${state.progressPercent}%` }} />
                          </span>
                        )}
                        {state.finished && (
                          <span className="bf-card-badge bf-card-badge-finished" aria-hidden="true">
                            <Check strokeWidth={2.5} />
                          </span>
                        )}
                        {state.remainingCount !== undefined && (
                          <span className="bf-card-badge" aria-hidden="true">
                            {state.remainingCount}
                          </span>
                        )}
                      </div>
                      <div className="bf-card-copy">
                        <span className="bf-card-title">{item.title}</span>
                        {subline && <span className="bf-card-sub">{subline}</span>}
                        {rating?.score && (
                          <span className="bf-card-rating" aria-hidden="true">
                            ★ {rating.score}
                          </span>
                        )}
                      </div>
                    </Link>
                    {isMedia && !item.locked && (
                      <button
                        type="button"
                        className="bf-card-quickplay"
                        aria-label={t(
                          state.progressPercent === undefined
                            ? "mediaDetailPlayLabel"
                            : "mediaDetailResumeLabel",
                          { title: quickPlayTitle },
                        )}
                        onClick={() => playMedia(item)}
                        onPointerEnter={preloadPlayer}
                        onFocus={preloadPlayer}
                      >
                        <Play aria-hidden="true" />
                      </button>
                    )}
                  </li>
                );
              })}
            </ul>
          )}
        </div>

        {isSplitActive && selectedItem && (
          <DetailInspectorPane
            item={selectedItem}
            watchedOverride={watchedOverrides[selectedItem.id]}
            onPlay={() => playMedia(selectedItem)}
            onWatchedChange={handleWatchedChange}
            fullPageState={
              selectedItem.kind === "entity"
                ? entityLinkState(selectedItem, identity)
                : { ...mediaLinkState(selectedItem, identity), ...queueForItem(selectedItem) }
            }
          />
        )}
      </div>
    </section>
  );
}

interface HydratedInspectorDetail {
  id: string;
  media: GenericMediaInfo | null;
  fields: EntityFieldInfo[];
  entity: EntityInfo | null;
}

function DetailInspectorPane({
  item,
  watchedOverride,
  onPlay,
  onWatchedChange,
  fullPageState,
}: {
  item: SourceItem;
  watchedOverride?: boolean;
  onPlay: () => void;
  onWatchedChange: (mediaID: string, watched: boolean) => void;
  fullPageState: unknown;
}) {
  const t = useT();
  const locale = useDisplayLocale();
  const identity = useViewerIdentity();
  const session = useContext(SessionContext)?.session ?? null;

  const isMedia = item.kind === "media";
  const cacheKey = mediaDetailCacheKey(item.id);
  const entityCacheKey = `entity:${item.id}`;
  const readCachedDetail = useCallback((): HydratedInspectorDetail | null => {
    if (isMedia) {
      const cached = readViewerCache<MediaDetail>(identity, cacheKey);
      return cached
        ? { id: item.id, media: cached.media, fields: cached.fields, entity: null }
        : null;
    }
    const cached = readViewerCache<EntityInfo>(identity, entityCacheKey);
    return cached ? { id: item.id, media: null, fields: [], entity: cached } : null;
  }, [isMedia, identity, cacheKey, entityCacheKey, item.id]);
  const [hydrated, setHydrated] = useState<HydratedInspectorDetail | null>(() =>
    readCachedDetail(),
  );

  useEffect(() => {
    let alive = true;
    const controller = new AbortController();

    if (!isMedia) {
      const entityCache = readViewerCache<EntityInfo>(identity, entityCacheKey);
      setHydrated(
        entityCache ? { id: item.id, media: null, fields: [], entity: entityCache } : null,
      );
      fetchEntity(item.id, controller.signal)
        .then((loaded) => {
          if (!alive || !loaded) return;
          writeViewerCache(identity, entityCacheKey, loaded);
          setHydrated({ id: item.id, media: null, fields: [], entity: loaded });
        })
        .catch(() => {});
      return () => {
        alive = false;
        controller.abort();
      };
    }

    const cached = readViewerCache<MediaDetail>(identity, cacheKey);
    setHydrated(
      cached ? { id: item.id, media: cached.media, fields: cached.fields, entity: null } : null,
    );

    const fieldsPromise = fetchMediaDetailFields(item.id, controller.signal).catch(
      (): EntityFieldInfo[] | null => null,
    );
    fetchMedia(item.id, controller.signal)
      .then(async (media) => {
        if (!alive || !media) return;
        const fields = (await fieldsPromise) ?? cached?.fields ?? [];
        if (!alive) return;
        const next: MediaDetail = { media, fields };
        writeViewerCache(identity, cacheKey, next);
        setHydrated({ id: item.id, media, fields, entity: null });
      })
      .catch(() => {});

    return () => {
      alive = false;
      controller.abort();
    };
  }, [identity, item.id, isMedia, cacheKey, entityCacheKey]);

  const versions = useMediaTracks(isMedia ? item.id : "");
  const version = isMedia ? shownVersion(versions, null, session?.profileID, item.id) : undefined;
  const streamBadges = isMedia
    ? streamFacts(version, {
        mono: t("trackChannelsMono"),
        stereo: t("trackChannelsStereo"),
        channels: (count) => t("trackChannelsCount", { count }),
      })
    : [];

  const active = hydrated?.id === item.id ? hydrated : readCachedDetail();
  const media = active?.media ?? null;
  const fields = active?.fields ?? [];
  const entityInfo = active?.entity ?? null;

  const effectiveItem = applyWatchedOverride(
    item,
    watchedOverride !== undefined ? { [item.id]: watchedOverride } : {},
  );
  const state = cardState(effectiveItem, t);
  const progress = state.progressPercent;

  const durationSeconds =
    media?.durationSeconds ?? item.durationSeconds ?? item.engagement?.durationSeconds;
  const facts = isMedia ? detailFacts(media, fields, durationSeconds) : entityFacts(entityInfo);
  const yearText = facts.date
    ? fieldDisplayValue(facts.date, locale)
    : String(facts.year ?? item.year ?? "") || "";
  const durationText = isMedia ? runtimeText(facts.runtimeSeconds ?? durationSeconds, t) : "";
  const ratingText = facts.rating || item.certification?.trim() || "";
  const scoreValue =
    facts.score?.value ??
    (typeof item.audienceScore === "number" && item.audienceScore > 0 ? item.audienceScore : 0);
  const scoreText = scoreValue > 0 ? formatScore(scoreValue, locale) : "";

  const categories = facts.categories.filter((group) => group.shown.length > 0);
  const directors = creditsWithJob(media?.credits, DIRECTOR_JOBS);
  const writers = creditsWithJob(media?.credits, WRITER_JOBS);
  const crewIDs = new Set([...directors, ...writers].map((person) => person.entityID));
  const cast = castGroups(media?.credits)
    .flatMap((group) => group.credits)
    .filter((person) => !crewIDs.has(person.entityID))
    .slice(0, CAST_PREVIEW_LIMIT);

  const entityText =
    !isMedia && entityInfo
      ? textOverview(entitySummary(entityInfo), heroFields(entityInfo, facts.year))
      : null;
  const entityPeopleGroups = useMemo(
    () => (!isMedia && entityInfo ? heroGroups(entityInfo.relatedEntities).people : []),
    [isMedia, entityInfo],
  );
  const childContainerSummary = useMemo(() => {
    if (isMedia || !entityInfo?.relatedEntities) return [];
    const hasDirected = entityInfo.relatedEntities.some((group) => group.direction !== undefined);
    return entityInfo.relatedEntities
      .filter(
        (group) =>
          group.archetype === "container" &&
          group.items.length > 0 &&
          (hasDirected ? group.direction === "child" : group.kind !== entityInfo.kind),
      )
      .map((group) => {
        const label =
          group.items.length === 1
            ? displayString(group.kindDisplayName, locale) || group.kind
            : groupHeading(group, locale);
        return {
          key: `${group.kind}:${group.direction ?? ""}`,
          text: `${group.items.length} ${label}`,
        };
      });
  }, [isMedia, entityInfo, locale]);
  const entitySubtitle = !isMedia ? displayString(item.subtitle, locale).trim() : "";
  const fallbackTotalText =
    !isMedia &&
    childContainerSummary.length === 0 &&
    !entitySubtitle &&
    item.engagement?.totalCount &&
    item.engagement.totalCount > 0 &&
    !state.finished
      ? t("entityDetailItemCount", { count: item.engagement.totalCount })
      : "";

  // textOverview has already decoded the entity's text; a second pass would drop
  // escaped markup that is meant to be read.
  const mediaSummary = media?.summary?.trim();
  const overview =
    !mediaSummary && entityText?.overview
      ? entityText.overview.replace(/\s+/g, " ")
      : plainTextLine(mediaSummary || item.summary?.trim() || "");

  const mergedSlots = {
    ...item.artworkSlots,
    ...entityInfo?.artworkSlots,
    ...media?.artworkSlots,
  };
  const artItem = { ...item, artworkSlots: mergedSlots };
  const artURL =
    artworkSlotURL(artItem, "backdrop") ||
    artworkSlotURL(artItem, "poster") ||
    artworkSlotURL(item, "thumb");

  const fullPagePath = isMedia
    ? mediaPath(item.mediaClass === "image" ? "view" : "media", item.id)
    : `/entity/${encodeURIComponent(item.id)}`;

  const seenWatchedRef = useRef<{ id: string; value: boolean } | null>(null);
  const handleInspectorWatched = useCallback(
    (watched: boolean) => {
      const prev = seenWatchedRef.current;
      seenWatchedRef.current = { id: item.id, value: watched };
      if (prev && prev.id === item.id && prev.value !== watched) {
        onWatchedChange(item.id, watched);
      }
    },
    [item.id, onWatchedChange],
  );

  const hasMetaItems = Boolean(
    yearText ||
      durationText ||
      ratingText ||
      scoreText ||
      state.finished ||
      state.remainingCount !== undefined ||
      childContainerSummary.length > 0 ||
      (entitySubtitle && entitySubtitle !== yearText) ||
      fallbackTotalText ||
      progress !== undefined ||
      streamBadges.length > 0,
  );

  return (
    <aside className="bf-master-detail-inspector" aria-label={t("entityBrowseInspectorLabel")}>
      {artURL && (
        <div className="bf-inspector-art">
          <img src={artworkBucketURL(artURL, "w640")} alt="" />
          {progress !== undefined && (
            <span className="bf-card-progress" aria-hidden="true">
              <span style={{ width: `${progress}%` }} />
            </span>
          )}
        </div>
      )}

      <div className="bf-inspector-body">
        <header className="bf-inspector-header">
          <h3 className="bf-inspector-title" dir="auto">
            {media?.title || entityInfo?.title || item.title}
          </h3>
          {hasMetaItems && (
            <ul className="bf-detail-meta" aria-label={t("mediaDetailFacts")}>
              {yearText && <li key="year">{yearText}</li>}
              {durationText && <li key="runtime">{durationText}</li>}
              {ratingText && (
                <li key="rating" data-variant="rating">
                  {ratingText}
                </li>
              )}
              {scoreText && (
                <li key="score" data-variant="score">
                  ★ {scoreText}
                </li>
              )}
              {state.finished && <li key="watched">{t("entityDetailWatched")}</li>}
              {state.remainingCount !== undefined && (
                <li key="remaining">{t("cardUnplayed", { count: state.remainingCount })}</li>
              )}
              {childContainerSummary.map((entry) => (
                <li key={entry.key}>{entry.text}</li>
              ))}
              {childContainerSummary.length === 0 &&
                entitySubtitle &&
                entitySubtitle !== yearText && <li key="subtitle">{entitySubtitle}</li>}
              {fallbackTotalText && <li key="total">{fallbackTotalText}</li>}
              {progress !== undefined && (
                <li key="progress">{t("mediaDetailProgress", { percent: progress })}</li>
              )}
              {streamBadges.map((badge) => (
                <li key={badge.key} data-variant="stream">
                  {badge.text}
                </li>
              ))}
            </ul>
          )}
        </header>

        <div className="bf-inspector-actions">
          {isMedia ? (
            !item.locked && (
              <button
                type="button"
                className={`${buttonVariants({ size: "default" })} bf-detail-play`}
                onClick={onPlay}
                onPointerEnter={preloadPlayer}
                onFocus={preloadPlayer}
              >
                <Play aria-hidden="true" />
                {progress !== undefined ? t("mediaDetailResume") : t("play")}
              </button>
            )
          ) : (
            <Link
              to={fullPagePath}
              state={fullPageState}
              className={`${buttonVariants({ size: "default" })} bf-detail-play no-underline`}
            >
              {t("cardOpen")}
            </Link>
          )}
          <ItemActions
            target={itemTargetFor(item)}
            isAudio={(media?.mediaClass ?? item.mediaClass) === "audio"}
            favorite={isMedia}
            favorited={media?.favorited}
            hideTitle={media?.title || entityInfo?.title || item.title}
            watchActions={
              isMedia || (entityInfo ? entityOffersWatchActions(entityInfo.archetype) : true)
            }
            onWatched={handleInspectorWatched}
            className="bf-inspector-item-actions"
          />
          {isMedia && (
            <Link to={fullPagePath} state={fullPageState} className="bf-inspector-full-link">
              {t("entityBrowseOpenFullPage")}
            </Link>
          )}
        </div>

        {overview && <p className="bf-inspector-overview">{overview}</p>}

        {categories.length > 0 && (
          <ul className="bf-detail-facts">
            {categories.flatMap((group) =>
              group.shown.map((credit) => (
                <li
                  key={`${group.kind}:${credit.entityID || credit.title}`}
                  className="bf-detail-fact"
                  data-variant={credit.entityID ? "link" : undefined}
                >
                  {credit.entityID ? (
                    <Link to={`/entity/${encodeURIComponent(credit.entityID)}`}>
                      {credit.title}
                    </Link>
                  ) : (
                    credit.title
                  )}
                </li>
              )),
            )}
          </ul>
        )}

        {(directors.length > 0 ||
          writers.length > 0 ||
          cast.length > 0 ||
          (entityText && entityText.fields.length > 0) ||
          entityPeopleGroups.length > 0) && (
          <dl className="bf-detail-crew bf-inspector-crew">
            {directors.length > 0 && (
              <div>
                <dt>{t("mediaDetailDirectors", { count: directors.length })}</dt>
                <dd>
                  {directors.map((person, index) => (
                    <span key={person.entityID}>
                      {index > 0 && ", "}
                      <Link to={`/entity/${encodeURIComponent(person.entityID)}`}>
                        {person.title}
                      </Link>
                    </span>
                  ))}
                </dd>
              </div>
            )}
            {writers.length > 0 && (
              <div>
                <dt>{t("mediaDetailWriters", { count: writers.length })}</dt>
                <dd>
                  {writers.map((person, index) => (
                    <span key={person.entityID}>
                      {index > 0 && ", "}
                      <Link to={`/entity/${encodeURIComponent(person.entityID)}`}>
                        {person.title}
                      </Link>
                    </span>
                  ))}
                </dd>
              </div>
            )}
            {cast.length > 0 && (
              <div>
                <dt>{t("mediaDetailCast")}</dt>
                <dd>
                  {cast.map((person, index) => (
                    <span key={person.entityID}>
                      {index > 0 && ", "}
                      <Link to={`/entity/${encodeURIComponent(person.entityID)}`}>
                        {person.title}
                      </Link>
                    </span>
                  ))}
                </dd>
              </div>
            )}
            {entityText?.fields.map((field, i) => (
              <div key={`${field.name}-${i}`}>
                <dt>{displayString(field.label, locale)}</dt>
                <dd>{fieldDisplayValue(field, locale)}</dd>
              </div>
            ))}
            {entityPeopleGroups.map((group) => (
              <div key={`${group.kind}:${group.direction ?? ""}`}>
                <dt>{groupHeading(group, locale)}</dt>
                <dd>
                  {group.items.slice(0, CAST_PREVIEW_LIMIT).map((person, index) => (
                    <span key={person.id}>
                      {index > 0 && ", "}
                      <Link to={`/entity/${encodeURIComponent(person.id)}`}>{person.title}</Link>
                    </span>
                  ))}
                </dd>
              </div>
            ))}
          </dl>
        )}
      </div>
    </aside>
  );
}
