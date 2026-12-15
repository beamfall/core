import { ArrowLeft, CalendarDays, LayoutGrid } from "lucide-react";
import {
  type ReactNode,
  startTransition,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, useLocation, useNavigate } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { PageContainer, PageHeader } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { getIdentityEpochSignal, isAuthRejection } from "@/lib/api";
import { displayString } from "@/lib/display";
import type { HomeMediaView, LibrarySummary, SourceItem } from "@/lib/graphql/types";
import { fetchHomeLibraries, type HomeLibrary } from "@/lib/graphql/viewer";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { HOME_NODE_ID, nodePath } from "@/lib/nodePath";
import { useSession, useViewerIdentity } from "@/lib/session";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import { clearViewerCache } from "@/lib/viewerCache";
import { useEngagementEpoch } from "../actions";
import { AirCalendar, defaultCalendarLibraryID } from "../components/AirCalendar";
import { GridControls } from "../components/GridControls";
import { invalidateHomeRecentCache, reconcileHomeRecentCache } from "../components/HomeRecent";
import { MediaItemCard } from "../components/MediaItemCard";
import { useVirtualGrid, VIRTUAL_GRID_MIN_ITEMS } from "../components/useVirtualGrid";
import { ViewerActions } from "../components/ViewerActions";
import { repeatedTitles, showsYear } from "../lib/cardTitles";
import {
  groupByContainer,
  groupsNewByContainer,
  groupsShelfByContainer,
  useMultiItemContainers,
  withContainerPoster,
} from "../lib/containerGroups";
import { gridLayoutID, useGridChoices } from "../lib/gridChoices";
import {
  fetchSectionItems,
  findHomeRecentSection,
  isGridSourceRejection,
  MAX_RENDERED_SECTIONS,
  SECTION_KINDS,
  SEEALL_PAGE,
  type SectionFetchContext,
} from "../lib/sections";
import type { HomeLibrarySeeAllState, SeeAllContext } from "../lib/seeall";
import { playQueueOf, sectionQueue } from "../lib/watchQueue";
import "./media-detail.css";

type ResolvedSeeAllContext = SeeAllContext & { homeLibraryShelf?: true };
type PageContext = ResolvedSeeAllContext & { grid?: SectionFetchContext["grid"] };

// See All (/seeall/:sourceId), ported from the vanilla openSeeAll /
// loadSeeAllPage (app.js). Renders one Source as a full grid, paged 60 at a
// time through the same Section card path as browse (so a result activates
// identically — Media plays, entities open detail). Load More disappears when a
// page comes back short (the Source is exhausted). The Source context rides
// react-router navigation state; a direct visit without it degrades to a Back
// affordance (the vanilla view is reachable only from a shelf).
export function SeeAllPage() {
  const location = useLocation();
  const identity = useViewerIdentity();
  const { manifest } = useSession();
  const state = location.state as SeeAllContext | HomeLibrarySeeAllState | null;
  const ctx = useMemo<ResolvedSeeAllContext | null>(() => {
    if (!state) return null;
    if ("section" in state) {
      if (state.layoutID) {
        // A history entry can outlive the manifest that published the grid.
        const section = manifest?.layouts
          .find(({ id }) => id === state.layoutID)
          ?.sections.find(({ id }) => id === state.section.id);
        if (!section || !gridLayoutID(section, state.layoutID, state.libraryID)) return null;
        if (!manifest?.libraries.some(({ id }) => id === state.libraryID)) return null;
        return { ...state, section };
      }
      // Older generated library shelves put their synthetic Section in history.
      const legacyLibraryShelf =
        state.home &&
        state.libraryID &&
        state.section.source?.kind === "recently-added" &&
        state.section.id.endsWith(`:${state.libraryID}`);
      if (!legacyLibraryShelf) return state;
    }
    const layoutNodes = manifest?.navigation.filter(({ view }) => view === "layout");
    const home = layoutNodes?.find(({ id }) => id === HOME_NODE_ID);
    if (!home) return null;
    const layout = manifest?.layouts.find(({ id }) => id === home.layoutID);
    const sections = layout?.sections.filter(({ kind }) => SECTION_KINDS.has(kind)) ?? [];
    const section = findHomeRecentSection(sections.slice(0, MAX_RENDERED_SECTIONS));
    return section
      ? {
          section,
          libraryID: state.libraryID,
          entityID: "",
          returnTo: home === layoutNodes?.[0] ? "/" : nodePath(home.id, "", home.libraryID),
          home: true,
          homeLibraryShelf: true,
        }
      : null;
  }, [manifest, state]);
  const { choices, setChoices } = useGridChoices(identity, ctx?.layoutID, ctx?.section);
  const pageContext = useMemo<PageContext | null>(
    () => (ctx?.layoutID ? { ...ctx, grid: { layoutID: ctx.layoutID, ...choices } } : ctx),
    [ctx, choices],
  );
  const mediaView = manifest?.layouts.find(({ focus }) => focus)?.focus?.mediaView ?? "all";
  return (
    <SeeAllResults
      key={JSON.stringify([location.key, identity, Boolean(ctx)])}
      ctx={pageContext}
      identity={identity}
      manifestRevision={manifest?.generatedAt}
      libraries={manifest?.libraries ?? []}
      mediaView={mediaView}
      controls={
        ctx?.layoutID && (
          <GridControls
            section={ctx.section}
            choices={choices}
            onChange={(next) => startTransition(() => setChoices(next))}
          />
        )
      }
    />
  );
}

async function fetchPage(
  ctx: PageContext,
  identity: string | null,
  offset: number,
  signal?: AbortSignal,
) {
  let libraryTitle: HomeLibrary["title"] | undefined;
  if (ctx.homeLibraryShelf) {
    // Core applies Home visibility to aggregate reads; a scoped feed can
    // return a library that was hidden after the viewer opened its shelf.
    const libraries = await fetchHomeLibraries(signal);
    signal?.throwIfAborted();
    if (libraries === null) {
      invalidateHomeRecentCache(identity);
      return null;
    }
    const visible = libraries.filter(({ showOnHome }) => showOnHome !== false);
    reconcileHomeRecentCache(identity, visible);
    const library = visible.find(({ id }) => id === ctx.libraryID);
    if (!library) return null;
    libraryTitle = library.title;
  }
  signal?.throwIfAborted();
  const items = await fetchSectionItems(
    ctx.section,
    {
      libraryID: ctx.libraryID,
      entityID: ctx.entityID,
      home: ctx.home,
      ...(!ctx.home ? { homeFocus: true } : {}),
      ...(ctx.grid ? { grid: ctx.grid } : {}),
      paging: { limit: SEEALL_PAGE, offset },
    },
    signal,
  );
  return { items, libraryTitle };
}

function SeeAllResults({
  ctx,
  identity,
  manifestRevision,
  libraries,
  mediaView,
  controls,
}: {
  ctx: PageContext | null;
  identity: string | null;
  manifestRevision?: string;
  libraries: readonly LibrarySummary[];
  mediaView: HomeMediaView;
  controls: ReactNode;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const navigate = useNavigate();
  const isRecentlyAired =
    ctx?.section.source?.kind === "recently-aired" || ctx?.section.id === "recently-aired";
  const [viewMode, setViewMode] = useState<"grid" | "calendar">("grid");

  const [result, setResult] = useState({ items: [] as SourceItem[], mediaView, manifestRevision });
  const current = result.mediaView === mediaView && result.manifestRevision === manifestRevision;
  const loaded = useMemo(() => (current ? result.items : []), [current, result.items]);
  const [libraryTitle, setLibraryTitle] = useState<HomeLibrary["title"]>();
  const [hasMore, setHasMore] = useState(true);
  const [busy, setBusy] = useState(false);
  const [refetching, setRefetching] = useState(false);
  const [failed, setFailed] = useState(false);
  const offsetRef = useRef(0);
  const gridKey = JSON.stringify(ctx?.grid ?? null);
  const prevGridKeyRef = useRef(gridKey);
  const hasLoadedRef = useRef(false);
  hasLoadedRef.current = loaded.length > 0;
  // Bumped by every reset or reload, so a response from before it is dropped.
  const generationRef = useRef(0);
  const engagementEpoch = useEngagementEpoch();
  const seenEpochRef = useRef(engagementEpoch);
  // A new-items shelf's See All folds the same way the shelf does (CORE-2823),
  // over everything paged in so far, so a container split across pages still
  // reads as one card; on an entity page it does not fold, as the shelf does not.
  // Continue Watching draws its items with their container's poster, as its shelf does.
  const foldSeeAll = Boolean(ctx && !ctx.entityID && groupsShelfByContainer(ctx.section));
  const multiItemContainers = useMultiItemContainers(loaded, foldSeeAll);
  const items = useMemo(() => {
    if (!ctx) return loaded;
    if (ctx.section.source?.kind === "continue-watching") return loaded.map(withContainerPoster);
    if (!foldSeeAll) return loaded;
    const countLabel = groupsNewByContainer(ctx.section)
      ? (count: number) => t("cardNewCount", { count })
      : () => "";
    return groupByContainer(loaded, countLabel, {
      multiItemContainers,
      preserveSubtitle:
        ctx.section.source?.kind === "recently-aired" ||
        ctx.section.source?.kind === "family-enjoying",
    });
  }, [ctx, foldSeeAll, loaded, multiItemContainers, t]);
  const gridRef = useRef<HTMLUListElement | null>(null);
  const gridWindow = useVirtualGrid({
    gridRef,
    itemCount: items.length,
    enabled: items.length > VIRTUAL_GRID_MIN_ITEMS,
    variableRows: items,
  });
  const start = gridWindow?.startIndex ?? 0;
  const end = gridWindow?.endIndex ?? items.length;
  const visibleItems = gridWindow ? items.slice(start, end) : items;
  // The same queue rule as the shelf (sectionQueue): a per-container Source's
  // cards play alone here too.
  const sourceKind = ctx?.section.source?.kind;
  const queue = useMemo(() => sectionQueue(sourceKind, items), [sourceKind, items]);
  const repeated = useMemo(() => repeatedTitles(items), [items]);

  const clearResults = useCallback(
    (authRejected = false) => {
      if (authRejected && ctx?.homeLibraryShelf) invalidateHomeRecentCache(identity);
      if (authRejected && ctx?.grid) clearViewerCache();
      setResult({ items: [], mediaView, manifestRevision });
      setLibraryTitle(undefined);
      offsetRef.current = 0;
      setHasMore(false);
    },
    [ctx?.homeLibraryShelf, ctx?.grid, identity, mediaView, manifestRevision],
  );

  const loadPage = useCallback(async () => {
    if (!ctx) return;
    const generation = generationRef.current;
    const signal = getIdentityEpochSignal();
    setBusy(true);
    try {
      const page = await fetchPage(ctx, identity, offsetRef.current, signal);
      if (generationRef.current !== generation || signal?.aborted) return;
      if (page) {
        setResult((prev) => ({
          items:
            prev.mediaView === mediaView && prev.manifestRevision === manifestRevision
              ? [...prev.items, ...page.items]
              : page.items,
          mediaView,
          manifestRevision,
        }));
        setLibraryTitle(page.libraryTitle);
        offsetRef.current += page.items.length;
        setHasMore(page.items.length >= SEEALL_PAGE);
      } else {
        clearResults();
      }
      setFailed(false);
    } catch (error) {
      if (generationRef.current === generation && !signal?.aborted) {
        if (isAuthRejection(error) || (ctx.grid && isGridSourceRejection(error))) {
          clearResults(true);
        }
        setFailed(true);
      }
    } finally {
      if (generationRef.current === generation) setBusy(false);
    }
  }, [ctx, identity, mediaView, manifestRevision, clearResults]);

  // Reads the span already shown again and swaps it in whole, so a list that
  // changed underneath (an item left the watchlist) neither keeps the old rows
  // nor pages on from a stale offset.
  const reloadShown = useCallback(async () => {
    if (!ctx) return;
    const generation = ++generationRef.current;
    const signal = getIdentityEpochSignal();
    const want = Math.max(offsetRef.current, SEEALL_PAGE);
    const next: SourceItem[] = [];
    let nextLibraryTitle: HomeLibrary["title"] | undefined;
    let more = true;
    setBusy(true);
    try {
      while (more && next.length < want) {
        const page = await fetchPage(ctx, identity, next.length, signal);
        if (generationRef.current !== generation || signal?.aborted) return;
        if (!page) {
          clearResults();
          setFailed(false);
          return;
        }
        next.push(...page.items);
        nextLibraryTitle = page.libraryTitle;
        more = page.items.length >= SEEALL_PAGE;
      }
      setResult({ items: next, mediaView, manifestRevision });
      setLibraryTitle(nextLibraryTitle);
      offsetRef.current = next.length;
      setHasMore(more);
      setFailed(false);
    } catch (error) {
      if (generationRef.current === generation && !signal?.aborted) {
        if (isAuthRejection(error) || (ctx.grid && isGridSourceRejection(error))) {
          clearResults(true);
        }
        setFailed(true);
      }
      // Keep what is shown; the next change or Load More tries again.
    } finally {
      if (generationRef.current === generation) {
        setBusy(false);
        setRefetching(false);
      }
    }
  }, [ctx, identity, mediaView, manifestRevision, clearResults]);

  useEffect(() => {
    if (prevGridKeyRef.current !== gridKey) {
      prevGridKeyRef.current = gridKey;
      offsetRef.current = 0;
      if (hasLoadedRef.current) {
        setRefetching(true);
        void reloadShown();
        return () => {
          generationRef.current += 1;
        };
      }
    }
    if (offsetRef.current > 0) void reloadShown();
    else void loadPage();
    return () => {
      generationRef.current += 1;
    };
  }, [loadPage, reloadShown, gridKey]);

  useEffect(() => {
    if (seenEpochRef.current === engagementEpoch) return;
    seenEpochRef.current = engagementEpoch;
    void reloadShown();
  }, [engagementEpoch, reloadShown]);

  const firstPageLoading = (busy || (!current && !failed)) && items.length === 0;
  const showSkeleton = useDelayedLoading(firstPageLoading);
  const loadFailed = !busy && failed && items.length === 0;
  const empty = current && !busy && !failed && !hasMore && items.length === 0;
  const title = ctx?.homeLibraryShelf ? (current ? libraryTitle : undefined) : ctx?.section.title;

  function goBack() {
    navigate(ctx?.returnTo || "/");
  }

  if (!ctx) {
    return (
      <AppShell actions={<ViewerActions />}>
        <PageContainer width="full" className="gap-3">
          <PageHeader
            back={
              <button type="button" className="bf-detail-back" onClick={() => navigate("/")}>
                <ArrowLeft aria-hidden />
                {t("back")}
              </button>
            }
          />
          <div className="bf-empty flex flex-col gap-2" role="status">
            <p className="text-sm text-[var(--text-secondary)]">{t("libraryEmptyLead")}</p>
          </div>
        </PageContainer>
      </AppShell>
    );
  }

  const showCalendar = isRecentlyAired && viewMode === "calendar";

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full">
        <PageHeader
          back={
            <button type="button" className="bf-detail-back" onClick={goBack}>
              <ArrowLeft aria-hidden />
              {t("back")}
            </button>
          }
          title={title ? displayString(title, displayLocale) : undefined}
          actions={
            isRecentlyAired ? (
              <div className="flex flex-wrap items-center gap-2">
                <div
                  className="inline-flex items-center rounded-lg border border-[var(--border-control-quiet)] bg-[var(--control-bg)] p-0.5"
                  role="tablist"
                  aria-label="Recently Aired view"
                >
                  <button
                    type="button"
                    role="tab"
                    aria-selected={viewMode === "grid"}
                    onClick={() => setViewMode("grid")}
                    className={
                      "inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors " +
                      (viewMode === "grid"
                        ? "bg-[var(--bg-raised)] text-[var(--text-primary)] shadow-xs"
                        : "text-[var(--text-secondary)] hover:text-[var(--text-primary)]")
                    }
                  >
                    <LayoutGrid className="size-3.5" aria-hidden />
                    {t("calendarViewGrid")}
                  </button>
                  <button
                    type="button"
                    role="tab"
                    aria-selected={viewMode === "calendar"}
                    onClick={() => setViewMode("calendar")}
                    className={
                      "inline-flex items-center gap-1.5 rounded-md px-2.5 py-1 text-xs font-medium transition-colors " +
                      (viewMode === "calendar"
                        ? "bg-[var(--bg-raised)] text-[var(--text-primary)] shadow-xs"
                        : "text-[var(--text-secondary)] hover:text-[var(--text-primary)]")
                    }
                  >
                    <CalendarDays className="size-3.5" aria-hidden />
                    {t("calendarViewCalendar")}
                  </button>
                </div>
                <Link
                  to="/calendar"
                  className="inline-flex items-center gap-1.5 rounded-lg border border-[var(--border-control-quiet)] bg-[var(--control-bg)] px-2.5 py-1.5 text-xs font-medium text-[var(--text-secondary)] no-underline transition-colors hover:bg-[var(--control-bg-hover)] hover:text-[var(--text-primary)]"
                >
                  <CalendarDays className="size-3.5" aria-hidden />
                  {t("calendarOpenFull")}
                </Link>
              </div>
            ) : undefined
          }
        />
        {showCalendar ? (
          <AirCalendar
            libraries={libraries}
            defaultLibraryID={defaultCalendarLibraryID(libraries, displayLocale)}
          />
        ) : (
          <>
            {controls}
            {firstPageLoading && (
              <div aria-busy="true" className="bf-grid">
                <span className="sr-only">{t("loading")}</span>
                {showSkeleton &&
                  Array.from({ length: 12 }).map((_, i) => (
                    <Skeleton key={i} aria-hidden className="bf-shimmer aspect-[2/3] w-full" />
                  ))}
              </div>
            )}
            {loadFailed && (
              <div role="alert" className="bf-empty flex flex-col gap-3">
                <p className="text-sm text-[var(--text-secondary)]">{t("seeAllLoadFailed")}</p>
                <Button variant="outline" className="self-start" onClick={reloadShown}>
                  {t("jobRetryAction")}
                </Button>
              </div>
            )}
            {empty && (
              <div className="bf-empty flex flex-col gap-2" role="status">
                <p className="text-sm text-[var(--text-secondary)]">{t("libraryEmptyTitle")}</p>
              </div>
            )}
            <ul
              ref={gridRef}
              aria-busy={refetching || undefined}
              className={`bf-grid transition-opacity${refetching ? " opacity-60" : ""}`}
              style={items.length === 0 ? { display: "none" } : undefined}
            >
              {gridWindow && gridWindow.topPad > 0 && (
                <li
                  aria-hidden
                  role="presentation"
                  className="bf-grid-spacer"
                  style={{ gridColumn: "1 / -1", height: `${gridWindow.topPad}px` }}
                />
              )}
              {visibleItems.map((item, offset) => {
                const index = start + offset;
                return (
                  <MediaItemCard
                    key={`${item.id}-${index}`}
                    item={item}
                    posInSet={index + 1}
                    setSize={items.length}
                    queue={queue ?? playQueueOf([item])}
                    showYear={showsYear(item, repeated)}
                    intrinsicArtwork={ctx.home}
                    priority={index < 6}
                  />
                );
              })}
              {gridWindow && gridWindow.bottomPad > 0 && (
                <li
                  aria-hidden
                  role="presentation"
                  className="bf-grid-spacer"
                  style={{ gridColumn: "1 / -1", height: `${gridWindow.bottomPad}px` }}
                />
              )}
            </ul>
            {hasMore && items.length > 0 && (
              <div className="flex justify-center">
                <Button onClick={loadPage} disabled={busy}>
                  {t("loadMore")}
                </Button>
              </div>
            )}
          </>
        )}
      </PageContainer>
    </AppShell>
  );
}
