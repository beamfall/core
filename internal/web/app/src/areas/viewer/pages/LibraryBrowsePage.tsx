import { Play, Shuffle } from "lucide-react";
import {
  type ReactNode,
  startTransition,
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Navigate, useLocation, useNavigate, useParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { PageContainer } from "@/components/layout";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { displayString } from "@/lib/display";
import type { SourceItem } from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { findNodeBySlug, nodePath, nodeSlug } from "@/lib/nodePath";
import { useServerRecoveryEpoch } from "@/lib/serverConnection";
import { useSession, useViewerIdentity } from "@/lib/session";
import { useDelayedLoading } from "@/lib/useDelayedLoading";
import { SlideshowButton } from "../../slideshow/SlideshowButton";
import {
  HideWatchedToggle,
  hiddenKeyMoved,
  useEngagementEpoch,
  useHiddenKey,
  useHideWatched,
} from "../actions";
import { LibraryBrowseToolbar, LibrarySearchProvider } from "../components/LibraryBrowseToolbar";
import { LibraryDateRail } from "../components/LibraryDateRail";
import { LibraryDisplayToggle, useLibraryViewMode } from "../components/LibraryDisplayToggle";
import { LibraryLetterRail } from "../components/LibraryLetterRail";
import { LibraryHeader } from "../components/LibraryPivots";
import { MediaItemCard } from "../components/MediaItemCard";
import { PhotoCullSession } from "../components/PhotoCullSession";
import { PosterSizeControl } from "../components/PosterSizeControl";
import { LETTER_RAIL_MIN_ITEMS, useLetterJump } from "../components/useLetterJump";
import { useVirtualGrid, VIRTUAL_GRID_MIN_ITEMS } from "../components/useVirtualGrid";
import { VideoClickSelect } from "../components/VideoClickSelect";
import { ViewerActions } from "../components/ViewerActions";
import { trimPages } from "../lib/browseWindow";
import { repeatedTitles, showsYear } from "../lib/cardTitles";
import { isKaraokeLibrary } from "../lib/karaoke";
import {
  browseFollowsEngagement,
  browseStateParams,
  DEFAULT_BROWSE_STATE,
  isAudioOnly,
  LIBRARY_BROWSE_PAGE,
  type LibraryBrowseState,
  type LibraryItemsDate,
  type LibraryItemsFacets,
  type LibraryItemsLetter,
  type LibraryItemsPage,
  type LibraryViewMode,
  libraryViewClass,
  parseBrowseState,
  TIMELINE_BROWSE_STATE,
} from "../lib/libraryBrowse";
import { LIBRARY_VIEW_PARAM } from "../lib/libraryViews";
import {
  clickQueue,
  isVideoItem,
  playsOnClick,
  readVideoClick,
  writeVideoClick,
} from "../lib/libraryWatch";
import { mediaPath } from "../lib/mediaAddress";
import { offersCulling } from "../lib/photoCull";
import { startPlayQueue } from "../lib/playQueue";
import { readLibraryPage } from "../lib/sourceCatalog";
import { useTimelineField } from "../lib/timeline";
import { useLibraryChoice } from "../lib/useLibraryChoice";
import {
  RequestedSearchParamsProvider,
  useRequestedSearchParams,
} from "../lib/useRequestedSearchParams";
import { type VideoOffsets, videoGrid } from "../lib/videoCopies";
import { navTitleState, type PlayQueueItem, playQueueOf } from "../lib/watchQueue";
import { LibraryViews } from "./LibraryViews";

// A wide viewport shows more cards than the See All cap allows for.
const BROWSE_MAX_RENDERED = 240;

const EMPTY_FACETS: LibraryItemsFacets = { groupings: [], decades: [], qualities: [] };
// Library browse (/n/:nodeId/all, CORE-1190): every item of one Library the
// profile may see, counted, sorted and filtered by the server (libraryItems)
// and windowed here. Sort and filters live in the URL so a view can be linked
// and survives Back; the grid/list choice is remembered per library. It is
// the Media view of the Library's views (LibraryViews, CORE-2362).
export function LibraryBrowsePage() {
  const t = useT();
  const { nodeId } = useParams();
  const location = useLocation();
  const { manifest, loading } = useSession();

  if (loading && !manifest) {
    return (
      <AppShell actions={<ViewerActions />}>
        <PageContainer width="full">
          <p className="text-sm text-[var(--text-muted)]">{t("loading")}</p>
        </PageContainer>
      </AppShell>
    );
  }
  const node = findNodeBySlug(
    (manifest?.navigation || []).filter((entry) => entry.view === "layout"),
    nodeId,
  );
  if (!node?.libraryID) {
    return <Navigate to={node ? nodePath(node.id, "", node.libraryID) : "/"} replace />;
  }
  // An old link names the node by its raw ID (CORE-2322).
  if (nodeId !== nodeSlug(node.id, node.libraryID)) {
    return (
      <Navigate
        to={{ pathname: nodePath(node.id, "/all", node.libraryID), search: location.search }}
        replace
      />
    );
  }
  // A karaoke Library has no Library pivot (CORE-3362): a remembered or bare
  // "/all" opens the Songbook. A filtered link still opens the full browse.
  if (!location.search && isKaraokeLibrary(manifest, node.libraryID)) {
    return <Navigate to={nodePath(node.id, "", node.libraryID)} replace />;
  }
  const { libraryID } = node;
  return (
    <RequestedSearchParamsProvider key={libraryID}>
      <LibrarySearchProvider>
        <LibraryViews
          libraryID={libraryID}
          nodeID={node.id}
          title={node.title}
          media={(switcher) => (
            <LibraryBrowse
              libraryID={libraryID}
              nodeID={node.id}
              title={node.title}
              switcher={switcher}
            />
          )}
        />
      </LibrarySearchProvider>
    </RequestedSearchParamsProvider>
  );
}

function LibraryBrowse({
  libraryID,
  nodeID,
  title,
  switcher,
}: {
  libraryID: string;
  nodeID: string;
  title: Parameters<typeof displayString>[0];
  /** The Library's view switcher, shown in the browse toolbar. */
  switcher?: ReactNode;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const navigate = useNavigate();
  const identity = useViewerIdentity();
  const { session } = useSession();
  const { searchParams, requestedParams, requestParams } = useRequestedSearchParams();
  // A Library with a date to lay out (photos) opens on its Timeline, newest
  // first (CORE-2985); that default stays out of the URL like any other.
  const timelineField = useTimelineField(libraryID);
  const { manifest } = useSession();
  const plugin = manifest?.libraries?.find((l) => l.id === libraryID)?.pluginID;
  const gallery = plugin === "photos";
  const defaults = timelineField ? TIMELINE_BROWSE_STATE : DEFAULT_BROWSE_STATE;
  const state = useMemo(() => parseBrowseState(searchParams, defaults), [searchParams, defaults]);
  const requested = useMemo(
    () => parseBrowseState(requestedParams, defaults),
    [requestedParams, defaults],
  );
  const stateKey = browseStateParams(state, defaults).toString();
  const heading = displayString(title, displayLocale);

  const [viewMode, chooseViewMode] = useLibraryViewMode(libraryID);
  const [chosenClick, chooseVideoClick] = useLibraryChoice(
    libraryID,
    readVideoClick,
    writeVideoClick,
  );
  // A photo gallery's videos are clips of its viewer, so it has no choice to make.
  const videoClick = gallery ? null : chosenClick;

  const [count, setCount] = useState<{ key: string; total: number } | null>(null);
  const [facets, setFacets] = useState<LibraryItemsFacets>(EMPTY_FACETS);
  const [rawLetters, setLetters] = useState<LibraryItemsLetter[]>([]);
  const [rawDates, setDates] = useState<LibraryItemsDate[]>([]);
  const [failed, setFailed] = useState(false);
  const [starting, setStarting] = useState(false);
  const [refetching, setRefetching] = useState(false);
  // Keep the previous cards while refreshing, but never use a previous zero to
  // announce that the new search has no results.
  const total =
    count?.total === 0 && (count.key !== stateKey || refetching) ? null : (count?.total ?? null);
  // Pages arrive out of order as the window moves; the map is keyed by page
  // index and `loadedTick` re-renders when one lands.
  const pagesRef = useRef(new Map<number, SourceItem[]>());
  const duplicateOffsets = useRef<VideoOffsets | undefined>(undefined);
  const pendingRef = useRef(new Set<number>());
  const pendingResetRef = useRef(false);
  const generationRef = useRef(0);
  const [loadedTick, setLoadedTick] = useState(0);
  // Decided by the first page loaded and kept for this library, so the browse
  // bar does not change shape as filters reload pages (CORE-2327).
  const [audioOnly, setAudioOnly] = useState<boolean | null>(null);
  const [retryTick, setRetryTick] = useState(0);
  const showInitialSkeleton = useDelayedLoading(total === null && !failed);

  const visiblePages = useRef({ first: 0, last: 0 });
  const applyPage = useCallback(
    (pageIndex: number, page: LibraryItemsPage) => {
      const { first, last } = visiblePages.current;
      if (pageIndex !== 0 && (pageIndex < first - 1 || pageIndex > last + 1)) return;
      pagesRef.current.set(pageIndex, page.items);
      if (pageIndex !== 0) trimPages(pagesRef.current, first, last);
      setAudioOnly(
        (decided) => decided ?? (page.items.length > 0 ? isAudioOnly(page.items) : null),
      );
      setCount({ key: stateKey, total: page.total });
      if (pageIndex === 0) {
        setFacets(page.facets);
        setLetters(page.letters);
        setDates(page.dates);
      }
      setLoadedTick((tick) => tick + 1);
    },
    [stateKey],
  );

  const loadPage = useCallback(
    (pageIndex: number) => {
      if (pendingResetRef.current && pageIndex > 0) return;
      if (
        (!pendingResetRef.current && pagesRef.current.has(pageIndex)) ||
        pendingRef.current.has(pageIndex)
      ) {
        return;
      }
      const generation = generationRef.current;
      pendingRef.current.add(pageIndex);
      readLibraryPage({
        libraryID,
        state,
        timelineField,
        limit: LIBRARY_BROWSE_PAGE,
        offset: pageIndex * LIBRARY_BROWSE_PAGE,
      })
        .then((page) => {
          if (generation !== generationRef.current) return;
          pendingRef.current.delete(pageIndex);
          if (pendingResetRef.current && pageIndex === 0) {
            pagesRef.current = new Map();
            duplicateOffsets.current = undefined;
            pendingResetRef.current = false;
            setRefetching(false);
          }
          applyPage(pageIndex, page);
        })
        .catch(() => {
          if (generation !== generationRef.current) return;
          pendingRef.current.delete(pageIndex);
          if (pendingResetRef.current) {
            pendingResetRef.current = false;
            setRefetching(false);
          }
          setFailed(true);
        });
    },
    // `state` is derived from stateKey; keying on the string keeps loadPage
    // stable across unrelated renders.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [applyPage, libraryID, stateKey, timelineField],
  );

  // A new query (or a retry) keeps previously loaded items visible at opacity-60
  // while the new first page fetches, instead of collapsing the grid to skeletons.
  useEffect(() => {
    generationRef.current += 1;
    pendingRef.current = new Set();
    setFailed(false);
    if (pagesRef.current.size > 0) {
      pendingResetRef.current = true;
      setRefetching(true);
    } else {
      pendingResetRef.current = false;
      setRefetching(false);
      setCount(null);
      setLetters([]);
      setDates([]);
    }
    loadPage(0);
  }, [loadPage, retryTick]);

  // Watched state and the Profile's own ratings can change under a query that
  // sorts or filters by them. The cached pages are then stale: drop them and
  // reload the window in place, keeping the count so the scroll position holds.
  const engagementEpoch = useEngagementEpoch();
  const seenEpochRef = useRef(engagementEpoch);
  const recoveryEpoch = useServerRecoveryEpoch();
  const seenRecoveryEpochRef = useRef(recoveryEpoch);
  const [refreshTick, setRefreshTick] = useState(0);
  // The last refresh came from an engagement change alone, so the culling session can keep its
  // photos when that change was only the echo of its own rating write.
  const [refreshEngagementOnly, setRefreshEngagementOnly] = useState(false);
  // Turning Hide watched on or off changes what a read with no watch filter
  // returns, so that read starts over too.
  const hideWatched = useHideWatched();
  const seenHideRef = useRef(hideWatched.version);
  const hiddenKey = useHiddenKey();
  const seenHiddenKeyRef = useRef<string | null>(null);
  const unfiltered = state.watch === "";
  const followsEngagement = browseFollowsEngagement(state, hideWatched.on === true);
  useEffect(() => {
    const toggled = seenHideRef.current !== hideWatched.version;
    const epochMoved = seenEpochRef.current !== engagementEpoch;
    const hid = hiddenKeyMoved(seenHiddenKeyRef, hiddenKey, epochMoved);
    if (!epochMoved && !toggled && !hid) return;
    seenEpochRef.current = engagementEpoch;
    seenHideRef.current = hideWatched.version;
    // A search in progress still owns the previous page cache. Restart it
    // through loadPage so its replacement also finishes the pending reset.
    if (!pendingResetRef.current && !followsEngagement && !hid && !(toggled && unfiltered)) {
      // Order and membership hold, but the cards' watched marks and progress
      // are stale: re-read the loaded and in-flight pages and swap them in place.
      generationRef.current += 1;
      const generation = generationRef.current;
      const pageIndexes = new Set([...pagesRef.current.keys(), ...pendingRef.current]);
      for (const pageIndex of pageIndexes) {
        readLibraryPage({
          libraryID,
          state,
          timelineField,
          limit: LIBRARY_BROWSE_PAGE,
          offset: pageIndex * LIBRARY_BROWSE_PAGE,
        })
          .then((page) => {
            if (generation !== generationRef.current) return;
            pendingRef.current.delete(pageIndex);
            applyPage(pageIndex, page);
          })
          // Loaded cards keep what they showed; an initial read surfaces its error.
          .catch(() => {
            if (generation !== generationRef.current) return;
            pendingRef.current.delete(pageIndex);
            if (!pagesRef.current.has(pageIndex)) setFailed(true);
          });
      }
      return;
    }
    generationRef.current += 1;
    pagesRef.current = new Map();
    duplicateOffsets.current = undefined;
    pendingRef.current = new Set();
    // The first page carries the count, so an empty result can gain an item.
    loadPage(0);
    setRefreshEngagementOnly(epochMoved && !toggled && !hid);
    setRefreshTick((tick) => tick + 1);
  }, [engagementEpoch, hideWatched.version, hiddenKey, followsEngagement, unfiltered, loadPage]);

  useEffect(() => {
    if (seenRecoveryEpochRef.current === recoveryEpoch) return;
    seenRecoveryEpochRef.current = recoveryEpoch;
    if (!failed) return;
    generationRef.current += 1;
    pagesRef.current = new Map();
    duplicateOffsets.current = undefined;
    pendingRef.current = new Set();
    setFailed(false);
    loadPage(0);
    setRefreshEngagementOnly(false);
    setRefreshTick((tick) => tick + 1);
  }, [recoveryEpoch, failed, loadPage]);

  const grid = useMemo(
    () => videoGrid(pagesRef.current, LIBRARY_BROWSE_PAGE, duplicateOffsets.current),
    [loadedTick],
  );
  useEffect(() => {
    duplicateOffsets.current = grid.offsets;
  }, [grid]);
  const letters = useMemo(() => grid.rail(rawLetters), [grid, rawLetters]);
  const dates = useMemo(() => grid.rail(rawDates), [grid, rawDates]);
  const itemCount = Math.max(0, (total ?? 0) - grid.removed);
  const listRef = useRef<HTMLUListElement | null>(null);
  // The list and table views draw one item per row.
  const rowColumns = viewMode === "list" || viewMode === "table" ? 1 : undefined;
  const gridWindow = useVirtualGrid({
    gridRef: listRef,
    itemCount,
    enabled: itemCount > VIRTUAL_GRID_MIN_ITEMS,
    columns: rowColumns,
    layout: viewMode,
    maxItems: BROWSE_MAX_RENDERED,
    aspectRatio:
      viewMode === "thumbnail" ? 16 / 9 : viewMode === "poster" && audioOnly ? 1 : undefined,
  });
  const start = gridWindow?.startIndex ?? 0;
  const end = gridWindow?.endIndex ?? Math.min(itemCount, LIBRARY_BROWSE_PAGE);

  useEffect(() => {
    if (end <= start) return;
    const first = Math.floor(grid.raw(start) / LIBRARY_BROWSE_PAGE);
    const last = Math.floor(grid.raw(end - 1) / LIBRARY_BROWSE_PAGE);
    visiblePages.current = { first, last };
    trimPages(pagesRef.current, first, last);
    for (let pageIndex = first; pageIndex <= last; pageIndex += 1) loadPage(pageIndex);
    // refreshTick re-runs this after an engagement change emptied the cache.
  }, [start, end, loadPage, refreshTick, grid]);

  const showLetterRail =
    state.sort === "title" && letters.length > 0 && itemCount > LETTER_RAIL_MIN_ITEMS;
  const { jumpTo, currentLetter } = useLetterJump({
    listRef,
    letters,
    enabled: showLetterRail,
    columns: rowColumns,
    titleAt: (index) => grid.at(index)?.title,
    loadedTick,
    resultKey: `${stateKey}:${retryTick}`,
  });

  // The Timeline's date rail (CORE-2985) reuses the letter jump with each
  // month as an entry: the server reports where every month starts.
  const showDateRail =
    state.sort === "timeline" && dates.length > 0 && itemCount > LETTER_RAIL_MIN_ITEMS;
  const monthEntries = useMemo(
    () => dates.map((date) => ({ letter: date.key, offset: date.offset, count: date.count })),
    [dates],
  );
  const dateJump = useLetterJump({
    listRef,
    letters: monthEntries,
    enabled: showDateRail,
    columns: rowColumns,
    titleAt: () => undefined,
    loadedTick,
    resultKey: `${stateKey}:${retryTick}`,
  });
  const currentMonth = Math.max(
    0,
    dates.findIndex((date) => date.key === dateJump.currentLetter),
  );

  function update(patch: Partial<LibraryBrowseState>) {
    const params = browseStateParams({ ...requested, ...patch }, defaults);
    const view = requestedParams.get(LIBRARY_VIEW_PARAM);
    if (view) params.set(LIBRARY_VIEW_PARAM, view);
    requestParams(params);
  }

  // Leaving the page, or changing library, drops a Play all still loading:
  // a slow start must not pull the viewer into the player from elsewhere.
  const leavingRef = useRef(new AbortController());
  useEffect(() => {
    const leaving = new AbortController();
    leavingRef.current = leaving;
    return () => leaving.abort();
  }, [libraryID]);

  async function play(shuffle: boolean) {
    setStarting(true);
    try {
      const first = await startPlayQueue(
        { libraryID, state, timelineField, shuffleSeed: shuffle ? newSeed() : undefined },
        leavingRef.current.signal,
      );
      // The player reads its heading from navigation state.
      if (first) {
        navigate(mediaPath("watch", first.id), {
          state: navTitleState(identity, first.title),
        });
      }
    } catch {
      setFailed(true);
    } finally {
      setStarting(false);
    }
  }

  // A card hands the player the loaded items around it as its queue
  // (CORE-1143): the run of contiguous loaded pages, so Previous and Next
  // never skip over a page that has not arrived yet.
  interface RunQueue {
    all: PlayQueueItem[];
    videos: PlayQueueItem[];
  }
  const runQueues = new Map<number, RunQueue>();
  const queueForPage = (pageIndex: number): RunQueue => {
    const known = runQueues.get(pageIndex);
    if (known) return known;
    const pages = pagesRef.current;
    let first = pageIndex;
    while (pages.has(first - 1)) first -= 1;
    let last = pageIndex;
    while (pages.has(last + 1)) last += 1;
    const items: SourceItem[] = [];
    for (let p = first; p <= last; p += 1) {
      pages.get(p)?.forEach((_, i) => {
        const card = grid.cards.get(p * LIBRARY_BROWSE_PAGE + i);
        if (card) items.push(card);
      });
    }
    const queue = { all: playQueueOf(items), videos: playQueueOf(items.filter(isVideoItem)) };
    for (let p = first; p <= last; p += 1) runQueues.set(p, queue);
    return queue;
  };

  // Titles repeated across the loaded pages show their year (CORE-2320).
  const deferredLoadedTick = useDeferredValue(loadedTick);
  const loadedItems = useMemo(
    () => [...pagesRef.current.values()].flat(),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [deferredLoadedTick],
  );
  const repeated = useMemo(() => repeatedTitles(loadedItems), [loadedItems]);
  // Sticky per Library, so the control does not come and go as filters reload pages.
  const [videoLibraryID, setVideoLibraryID] = useState("");
  const listsVideo = loadedItems.some(isVideoItem);
  useEffect(() => {
    if (listsVideo) setVideoLibraryID(libraryID);
  }, [listsVideo, libraryID]);
  const clickOffered = !gallery && videoLibraryID === libraryID;

  // Photo culling (CORE-4759) is a mode of a photo gallery's grid, off by default. It needs a
  // Profile-bound session, since flags are kept per Profile.
  // Whether the gallery lists photos sticks once seen, so a page reload under an engagement
  // change (which empties the loaded pages) does not end a culling session.
  const cullProfileID = session?.profileID ?? "";
  const [listsPhotos, setListsPhotos] = useState(false);
  const pageListsPhotos = offersCulling(loadedItems);
  useEffect(() => {
    if (pageListsPhotos) setListsPhotos(true);
  }, [pageListsPhotos]);
  const cullOffered =
    !!cullProfileID && (viewMode === "thumbnail" || viewMode === "poster") && listsPhotos;
  const [culling, setCulling] = useState(false);
  const cullingOn = culling && cullOffered;

  const cells = [];
  for (let index = start; index < end; index += 1) {
    const pageIndex = Math.floor(grid.raw(index) / LIBRARY_BROWSE_PAGE);
    const item = grid.at(index);
    const queues = item && queueForPage(pageIndex);
    cells.push(
      item && queues ? (
        <MediaItemCard
          key={item.id}
          item={item}
          queue={clickQueue(item, videoClick, queues.all, queues.videos)}
          posInSet={index + 1}
          setSize={itemCount}
          playOnActivate={playsOnClick(item, videoClick, viewMode === "list")}
          showYear={showsYear(item, repeated)}
          display={viewMode}
          priority={index < 6}
        />
      ) : (
        <PendingCard key={`pending-${index}`} display={viewMode} square={audioOnly === true} />
      ),
    );
  }

  return (
    <AppShell actions={<ViewerActions />}>
      <PageContainer width="full" className="gap-5">
        <LibraryHeader
          nodeID={nodeID}
          libraryID={libraryID}
          heading={heading}
          aside={
            <>
              <p role="status" className="text-sm text-[var(--text-muted)]">
                {total === null
                  ? failed
                    ? ""
                    : t("loading")
                  : t("libraryBrowseCount", { count: itemCount })}
              </p>
              <div className="flex w-full flex-wrap items-center gap-2 sm:ml-auto sm:w-auto">
                {gallery && (
                  <SlideshowButton source={{ kind: "all-items", libraryID }} items={loadedItems} />
                )}
                <Button
                  variant={gallery ? "outline" : "default"}
                  disabled={!itemCount || starting}
                  onClick={() => void play(false)}
                >
                  <Play aria-hidden fill="currentColor" />
                  {t("libraryBrowsePlayAll")}
                </Button>
                {plugin !== "audiobook" && (
                  <Button
                    variant="outline"
                    disabled={!itemCount || starting}
                    onClick={() => void play(true)}
                  >
                    <Shuffle aria-hidden />
                    {t("libraryBrowseShuffle")}
                  </Button>
                )}
                {!gallery && (
                  <SlideshowButton source={{ kind: "all-items", libraryID }} items={loadedItems} />
                )}
              </div>
            </>
          }
        />
        <LibraryBrowseToolbar
          state={requested}
          facets={facets}
          emptyState={total === 0 && !failed ? { state } : undefined}
          audioOnly={audioOnly}
          onUpdate={update}
          libraryName={heading}
          timeline={!!timelineField}
          leading={switcher}
          trailing={
            <>
              {/* App-wide (CORE-2893), so offered in every view mode; List sizes its thumbnails by it too. */}
              <PosterSizeControl />
              {clickOffered && (
                <VideoClickSelect
                  value={videoClick ?? (viewMode === "list" ? "play" : "details")}
                  onChange={chooseVideoClick}
                />
              )}
              <LibraryDisplayToggle
                mode={viewMode}
                onChange={(next) => startTransition(() => chooseViewMode(next))}
              />
              <HideWatchedToggle />
              {cullOffered && (
                <Button
                  variant="outline"
                  aria-pressed={cullingOn}
                  onClick={() => setCulling((on) => !on)}
                >
                  {t("photoCullModeToggle")}
                </Button>
              )}
            </>
          }
        />

        {cullingOn && (
          <PhotoCullSession
            key={`${identity}|${libraryID}`}
            libraryID={libraryID}
            request={{ state, timelineField }}
            queryKey={stateKey}
            profileID={cullProfileID}
            revealed={session?.revealed === true}
            engagementEpoch={engagementEpoch}
            membershipEpoch={refreshTick}
            membershipEngagementOnly={refreshEngagementOnly}
            onExit={() => setCulling(false)}
          />
        )}

        {failed && (
          <div role="alert" className="bf-empty flex flex-col gap-3">
            <p className="text-sm text-[var(--text-secondary)]">{t("libraryBrowseLoadFailed")}</p>
            <Button variant="outline" onClick={() => setRetryTick((tick) => tick + 1)}>
              {t("jobRetryAction")}
            </Button>
          </div>
        )}

        {showInitialSkeleton && (
          <div aria-hidden className="bf-grid">
            {Array.from({ length: 12 }).map((_, i) => (
              <Skeleton key={i} className="bf-shimmer aspect-[2/3] w-full" />
            ))}
          </div>
        )}

        <div className="flex items-start gap-2" hidden={cullingOn}>
          <ul
            ref={listRef}
            data-gallery={gallery || undefined}
            aria-label={heading}
            aria-busy={total === null || refetching}
            className={`min-w-0 flex-1 transition-opacity ${libraryViewClass(viewMode)}${refetching ? " opacity-60" : ""}`}
          >
            {gridWindow && gridWindow.topPad > 0 && <Spacer height={gridWindow.topPad} />}
            {cells}
            {gridWindow && gridWindow.bottomPad > 0 && <Spacer height={gridWindow.bottomPad} />}
          </ul>
          {showLetterRail && (
            <LibraryLetterRail letters={letters} current={currentLetter} onJump={jumpTo} />
          )}
          {showDateRail && (
            <LibraryDateRail dates={dates} current={currentMonth} onJump={dateJump.jumpTo} />
          )}
        </div>
      </PageContainer>
    </AppShell>
  );
}

function Spacer({ height }: { height: number }) {
  return (
    <li
      aria-hidden
      role="presentation"
      className="bf-grid-spacer list-none"
      style={{ gridColumn: "1 / -1", height: `${height}px`, flex: "none" }}
    />
  );
}

// Holds the place (and the measured height) of an item whose page has not
// arrived yet; never focusable and hidden from assistive tech.
function PendingCard({ display, square }: { display: LibraryViewMode; square: boolean }) {
  const posterClass =
    display === "thumbnail"
      ? "bf-poster bf-poster-wide"
      : square
        ? "bf-poster bf-poster-square"
        : "bf-poster";
  return (
    <li className="list-none" aria-hidden="true" data-pending="true">
      <div className="bf-card" style={{ pointerEvents: "none" }}>
        {display !== "table" && <div className={posterClass} />}
        <div className="bf-card-copy">
          <span className="bf-card-title">&nbsp;</span>
        </div>
      </div>
    </li>
  );
}

function newSeed(): string {
  if (typeof crypto !== "undefined" && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID();
  }
  return String(Date.now());
}
