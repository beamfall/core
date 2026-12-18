import { type Ref, useEffect, useMemo, useRef, useState } from "react";
import { itemMatchesLens, useExperienceLens } from "@/components/chrome/experienceLens";
import { Skeleton } from "@/components/ui/skeleton";
import { isAuthRejection } from "@/lib/api";
import type { FieldFilters, HomeMediaView, Section, SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import {
  clearViewerCache,
  isViewerCacheFresh,
  readViewerCache,
  viewerCacheEntries,
  writeViewerCache,
} from "@/lib/viewerCache";
import {
  continueWatchingKeepsOut,
  continueWatchingReadSeq,
  useContinueWatchingRemoved,
} from "../actions/continueWatching";
import { useEngagementEpoch } from "../actions/engagementSync";
import {
  foldNewShelf,
  groupsNewByContainer,
  groupsShelfByContainer,
  useMultiItemContainers,
  withContainerPoster,
} from "../lib/containerGroups";
import { useGridChoices } from "../lib/gridChoices";
import {
  fetchSectionItems,
  isGridSourceRejection,
  type SectionFetchContext,
} from "../lib/sections";
import { GridControls } from "./GridControls";
import { Hero } from "./Hero";
import { SectionView, type SeeAllTarget } from "./SectionView";

export const SECTION_LOAD_TIMEOUT_MS = 15000;

/** "failed" is a network/timeout failure with nothing cached: hidden like
 * "empty", but reported separately so the Layout never mistakes an unreachable
 * server for an empty library. */
export type SectionHydrationState = "loading" | "empty" | "failed" | "visible";

const SECTION_CACHE_PREFIX = "section:";

/** The viewer-cache key for one hydrated slot (scoped by identity in viewerCache). */
export function sectionCacheKey(
  section: Section,
  libraryID: string,
  entityID: string,
  extraFilters: FieldFilters | null | undefined,
  home = false,
  libraryIDs?: string[],
  grid?: SectionFetchContext["grid"],
  mediaView: HomeMediaView = "all",
  heroLayoutID?: string,
): string {
  const parts: unknown[] = [section, libraryID, entityID, extraFilters || null, home];
  if (libraryIDs !== undefined) parts.push(libraryIDs);
  if (grid) parts.push(grid);
  if (mediaView !== "all") parts.push(mediaView);
  if (heroLayoutID) parts.push({ heroLayoutID });
  return SECTION_CACHE_PREFIX + JSON.stringify(parts);
}

// The write sequence, engagement epoch, and lens each fetched item list was
// read under (CORE-2017), keyed by the list itself, so the viewer cache
// restores a list and its read metadata together. A list with no entry
// (seeded elsewhere) counts as read before any removal and always revalidates.
const itemsCacheMeta = new WeakMap<
  readonly SourceItem[],
  { readSeq: number; engagementEpoch: number; lensID: string }
>();

function readSeqOf(items: readonly SourceItem[] | null): number {
  return (items && itemsCacheMeta.get(items)?.readSeq) ?? -1;
}

/** An item already hydrated into some section for this identity, if any. */
export function findCachedSectionItem(identity: string | null, id: string): SourceItem | undefined {
  for (const [key, value] of viewerCacheEntries(identity)) {
    if (!key.startsWith(SECTION_CACHE_PREFIX)) continue;
    const match = (value as SourceItem[]).find((item) => item.id === id);
    if (match) return match;
  }
  return undefined;
}

// Hydrates one Section into a slot, ported from the vanilla hydrateSection
// (app.js): skeleton first (never focusable), content on arrival, collapse to
// nothing when empty (ADR-0014). A re-fetch (a filter-bar chip flip changing
// extraFilters) supersedes and aborts any in-flight older fetch, so the
// freshest selection always wins.
//
// Items already loaded for the bound identity render straight from the
// identity-scoped viewer cache (no skeleton) and are revalidated behind them.
// A failed revalidation keeps the cached items and raises the connection-lost
// notice; an authorization rejection drops the cache instead.
export function HydratedSection({
  section,
  libraryStyle,
  spotlight,
  gridLayoutID,
  heroLayoutID,
  libraryID,
  libraryIDs,
  entityID,
  home = false,
  mediaView = "all",
  extraFilters,
  seeAll,
  onConnectionLost,
  onHydrationStateChange,
  navigationID,
  eager = false,
}: {
  section: Section;
  libraryStyle?: import("./LibraryStage").LibraryKind;
  spotlight?: boolean;
  gridLayoutID?: string;
  /** The Library Layout of a hero Section, for its addressed read (CORE-0219). */
  heroLayoutID?: string;
  libraryID: string;
  /** Optional multi-library Experience Lens scope (when on unfiltered Home). */
  libraryIDs?: string[];
  entityID: string;
  /** Hydrating Home: Libraries hidden from Home stay out (CORE-2360). */
  home?: boolean;
  mediaView?: HomeMediaView;
  /** A filter-bar selection routed to this (target) section; null when none. */
  extraFilters?: FieldFilters | null;
  seeAll?: SeeAllTarget;
  onConnectionLost?: () => void;
  onHydrationStateChange?: (state: SectionHydrationState) => void;
  navigationID?: string;
  /** Fetch immediately instead of waiting for viewport intersection (first 2 above-the-fold sections). */
  eager?: boolean;
}) {
  const identity = useViewerIdentity();
  const t = useT();
  const { activeLens } = useExperienceLens();
  // Watched, watchlist and rating changes (here or on another client) revalidate
  // the section behind the items already shown.
  const engagementEpoch = useEngagementEpoch();
  const { choices, setChoices } = useGridChoices(identity, gridLayoutID, section);
  const grid = gridLayoutID ? { layoutID: gridLayoutID, ...choices } : undefined;
  const cacheKey = sectionCacheKey(
    section,
    libraryID,
    entityID,
    extraFilters,
    home,
    libraryIDs,
    grid,
    mediaView,
    heroLayoutID,
  );
  const sectionScopeKey = JSON.stringify([
    section.id,
    libraryID,
    entityID,
    home,
    mediaView,
    heroLayoutID ?? "",
  ]);
  const [result, setResult] = useState(() => ({
    cacheKey,
    sectionScopeKey,
    identity,
    items: readViewerCache<SourceItem[]>(identity, cacheKey) ?? null,
    failed: false,
  }));
  const exactMatch = result.cacheKey === cacheKey && result.identity === identity;
  const sameScopePrevious =
    !exactMatch &&
    result.identity === identity &&
    result.sectionScopeKey === sectionScopeKey &&
    result.items !== null;
  const resultInScope = !grid || exactMatch || sameScopePrevious;
  const items = resultInScope ? result.items : null;
  const stale = sameScopePrevious;
  // Cards removed from Continue Watching here leave the row at once, and stay
  // out until this row holds a read that started after the removal's write
  // (CORE-2017).
  const continueRow = section.source?.kind === "continue-watching";
  const removed = useContinueWatchingRemoved();
  const [inView, setInView] = useState(() => eager || typeof IntersectionObserver === "undefined");
  const sectionRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (eager || inView) return;
    if (typeof IntersectionObserver === "undefined") {
      setInView(true);
      return;
    }
    const element = sectionRef.current;
    if (!element) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setInView(true);
          observer.disconnect();
        }
      },
      { rootMargin: "400px 0px" },
    );
    observer.observe(element);
    return () => observer.disconnect();
  }, [eager, inView]);

  useEffect(() => {
    let alive = true;
    const controller = new AbortController();
    const cached = readViewerCache<SourceItem[]>(identity, cacheKey);
    const setItems = (items: SourceItem[] | null, failed = false) =>
      setResult({ cacheKey, sectionScopeKey, identity, items, failed });
    const keepPreviousOnFilterChange =
      cached === undefined &&
      result.cacheKey !== cacheKey &&
      result.identity === identity &&
      result.sectionScopeKey === sectionScopeKey &&
      result.items !== null;
    if (cached !== undefined) {
      setItems(cached);
    } else if (!keepPreviousOnFilterChange) {
      setItems(null);
    }
    if (!eager && !inView) {
      onHydrationStateChange?.(
        cached?.length || keepPreviousOnFilterChange ? "visible" : "loading",
      );
      return;
    }
    const readSeq = continueWatchingReadSeq();
    const cachedMeta = cached ? itemsCacheMeta.get(cached) : undefined;
    if (
      cached?.length &&
      isViewerCacheFresh(identity, cacheKey) &&
      cachedMeta &&
      cachedMeta.readSeq === readSeq &&
      cachedMeta.engagementEpoch === engagementEpoch &&
      cachedMeta.lensID === activeLens.id
    ) {
      onHydrationStateChange?.("visible");
      return;
    }
    // A cached empty Section stays hidden but reports "loading" until the
    // server confirms it: it may have filled since (a Profile started something
    // that Continue Watching now holds), and the Layout must not act on a stale
    // "empty" (CORE-2825).
    onHydrationStateChange?.(cached?.length || keepPreviousOnFilterChange ? "visible" : "loading");
    const abandon = () => {
      alive = false;
      window.clearTimeout(timeout);
      controller.abort();
    };
    const fail = () => {
      onConnectionLost?.();
      if (cached?.length) return;
      setItems([], true);
      onHydrationStateChange?.("failed");
    };
    const timeout = window.setTimeout(() => {
      if (!alive) return;
      abandon();
      fail();
    }, SECTION_LOAD_TIMEOUT_MS);
    fetchSectionItems(
      section,
      {
        libraryID,
        entityID,
        extraFilters,
        home,
        ...(libraryIDs !== undefined ? { libraryIDs } : {}),
        ...(grid ? { grid } : {}),
        ...(heroLayoutID ? { heroLayoutID } : {}),
      },
      controller.signal,
    )
      .then((raw) => {
        if (!alive) return;
        const next =
          !libraryID && libraryIDs !== undefined
            ? raw.filter((item) => itemMatchesLens(item, activeLens))
            : raw;
        window.clearTimeout(timeout);
        itemsCacheMeta.set(next, { readSeq, engagementEpoch, lensID: activeLens.id });
        writeViewerCache(identity, cacheKey, next);
        setItems(next);
        onHydrationStateChange?.(grid || next.length ? "visible" : "empty");
      })
      .catch((err: unknown) => {
        if (!alive) return;
        window.clearTimeout(timeout);
        if (isAuthRejection(err)) {
          clearViewerCache();
          setItems([], true);
          onHydrationStateChange?.("empty");
          onConnectionLost?.();
          return;
        }
        if (grid && isGridSourceRejection(err)) {
          // A sealed or inaccessible Library may have cached rows under other choices.
          clearViewerCache();
          setItems([], true);
          onHydrationStateChange?.("failed");
          onConnectionLost?.();
          return;
        }
        fail();
      });
    return abandon;
    // cacheKey serializes the request scope and choices into a stable dependency.
    // The Section object stays a dependency so a reloaded Layout gets a fresh
    // hydration report as its cached content is revalidated.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [identity, section, cacheKey, engagementEpoch, eager, inView]);

  // Discovery shelves fold multi-item containers (CORE-2524); a container's own
  // page lists its items as they are.
  const foldShelf = !entityID && groupsShelfByContainer(section);
  const kept = useMemo(() => {
    const readSeq = readSeqOf(items);
    return items && continueRow && removed.size
      ? items.filter((item) => !continueWatchingKeepsOut(removed, item.id, readSeq))
      : items;
  }, [items, continueRow, removed]);
  const multiItemContainers = useMultiItemContainers(kept, Boolean(kept && foldShelf));
  const shown = useMemo(() => {
    if (kept && continueRow) return kept.map(withContainerPoster);
    if (!kept || !foldShelf) return kept;
    const countLabel = groupsNewByContainer(section)
      ? (count: number) => t("cardNewCount", { count })
      : () => "";
    return foldNewShelf(kept, countLabel, { multiItemContainers });
  }, [kept, continueRow, foldShelf, section, multiItemContainers, t]);
  // A row emptied by removals reads as empty to the Layout, as a served empty
  // row does, and as visible again when an Undo brings a card back.
  const removedAll = Boolean(items?.length) && shown?.length === 0;
  const reportRemoved = useRef(false);
  useEffect(() => {
    if (!continueRow || reportRemoved.current === removedAll) return;
    reportRemoved.current = removedAll;
    onHydrationStateChange?.(grid || shown?.length ? "visible" : "empty");
    // onHydrationStateChange is a fresh closure per Layout render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [continueRow, removedAll]);

  if (shown === null && !grid) {
    return (
      <SectionSkeleton
        sectionRef={sectionRef as Ref<HTMLDivElement>}
        hero={section.kind === "hero"}
      />
    );
  }
  if (!shown?.length && (!grid || (resultInScope && result.failed))) {
    return null; // empty sections are hidden (ADR-0014)
  }
  if (section.kind === "hero" && shown?.length) {
    return <Hero section={section} item={shown[0]} navigationID={navigationID} />;
  }
  return (
    <SectionView
      section={section}
      items={shown ?? []}
      libraryStyle={libraryStyle}
      spotlight={spotlight && !stale}
      seeAll={seeAll}
      navigationID={navigationID}
      showPlayButton={Boolean(entityID) && section.source?.kind === "entity-media"}
      nameContainer={!entityID}
      intrinsicArtwork={home}
      sectionRef={sectionRef}
      priorityCount={eager ? 6 : 0}
      busy={stale}
      controls={grid && <GridControls section={section} choices={choices} onChange={setChoices} />}
      gridStatus={
        grid && !shown?.length
          ? t(shown === null ? "loading" : "libraryBrowseNoMatches")
          : undefined
      }
    />
  );
}

// Skeleton placeholder, ported from buildSkeleton (app.js): never focusable,
// aria-hidden. The placeholder tone (bf-shimmer) is a static fill in CSS,
// matching the design system's "skeletons fade to content, never focusable"
// rule. It reuses the real hero and shelf classes, so the frame, card width,
// gap and copy height match and the layout does not shift when content arrives.
export function SectionSkeleton({
  hero,
  sectionRef,
}: {
  hero: boolean;
  sectionRef?: Ref<HTMLDivElement>;
}) {
  if (hero) {
    return (
      <div ref={sectionRef} aria-hidden className="bf-section">
        <Skeleton className="bf-hero bf-shimmer" />
      </div>
    );
  }
  return (
    <div ref={sectionRef} aria-hidden className="bf-section flex flex-col gap-3">
      <Skeleton className="bf-shimmer mb-1 h-7 w-44" />
      <div className="bf-shelf overflow-hidden">
        {Array.from({ length: 7 }).map((_, i) => (
          <div key={i} className="bf-card shrink-0">
            <Skeleton className="bf-shimmer aspect-[2/3] w-full" />
            <div className="bf-card-copy">
              <Skeleton className="h-[19px] w-3/4 bg-[var(--bg-surface)]" />
              <Skeleton className="h-[18px] w-1/3 bg-[var(--bg-surface)]" />
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}
