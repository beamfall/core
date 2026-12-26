import { ChevronRight, Folder, ListTree, Rows3 } from "lucide-react";
import {
  type CSSProperties,
  type ReactNode,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { Link, useSearchParams } from "react-router";
import { AppShell } from "@/components/chrome/AppShell";
import { Button } from "@/components/ui/button";
import { ActionTooltip } from "@/components/ui/tooltip";
import type { SourceItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import type { StringKey } from "@/strings";
import { useEngagementEpoch } from "../actions";
import { FolderPaneResizer } from "../components/FolderPaneResizer";
import { FolderWatchPane } from "../components/FolderWatchPane";
import { LibraryDisplayToggle, useLibraryViewMode } from "../components/LibraryDisplayToggle";
import { LibraryFolderList, type OpenFolderPage } from "../components/LibraryFolderList";
import { LibraryFolderTree } from "../components/LibraryFolderTree";
import { LibraryHeader } from "../components/LibraryPivots";
import { MediaItemCard } from "../components/MediaItemCard";
import { PosterSizeControl } from "../components/PosterSizeControl";
import { VideoClickSelect } from "../components/VideoClickSelect";
import { ViewerActions } from "../components/ViewerActions";
import { repeatedTitles, showsYear } from "../lib/cardTitles";
import {
  type FolderPaneMode,
  readFolderPaneMode,
  readFolderPaneWidth,
  writeFolderPaneMode,
  writeFolderPaneWidth,
} from "../lib/folderPane";
import { type LibraryViewMode, libraryViewClass } from "../lib/libraryBrowse";
import {
  fetchLibraryFolder,
  folderPath,
  folderSearch,
  LIBRARY_FOLDER_PAGE,
} from "../lib/libraryFolders";
import {
  clickQueue,
  isVideoItem,
  playsOnClick,
  readVideoClick,
  readWatchLayout,
  writeVideoClick,
  writeWatchLayout,
} from "../lib/libraryWatch";
import { useLibraryChoice } from "../lib/useLibraryChoice";
import { navTitleState, newStartID, playQueueOf } from "../lib/watchQueue";
import { usePlayerHost, type WatchEntry } from "../player/PlayerHost";
import { useSourceQueue } from "../player/SourceQueue";

const PANE_MODES = [
  { mode: "tree", label: "libraryFoldersPaneTree", Icon: ListTree },
  { mode: "list", label: "libraryFoldersPaneList", Icon: Rows3 },
] as const satisfies readonly { mode: FolderPaneMode; label: StringKey; Icon: typeof ListTree }[];

// Library folder view (/n/:nodeId/all?view=folders, CORE-2359): the Library's
// roots, then the subfolders and Media of the open folder, one level at a time.
// Each folder is a link, so Back walks up the way the viewer came down and a
// folder can be shared like any other view. It is one of the Library's views
// (LibraryViews, CORE-2362), so the view switcher sits under its heading. The
// folder tree sits beside the open folder, stacked above it on narrow screens
// (CORE-3853).
export function LibraryFolders({
  libraryID,
  nodeID,
  heading,
  switcher,
}: {
  libraryID: string;
  nodeID: string;
  heading: string;
  /** The Library's view switcher, shown under the heading. */
  switcher?: ReactNode;
}) {
  const t = useT();
  const [searchParams] = useSearchParams();
  const path = folderPath(searchParams);
  const [page, setPage] = useState<(OpenFolderPage & { start: number }) | null>(null);
  const [failed, setFailed] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [retryTick, setRetryTick] = useState(0);
  const [viewMode, chooseViewMode] = useLibraryViewMode(libraryID);
  const [videoClick, chooseVideoClick] = useLibraryChoice(
    libraryID,
    readVideoClick,
    writeVideoClick,
  );
  const [watching, chooseWatching] = useLibraryChoice(libraryID, readWatchLayout, writeWatchLayout);
  // What the watch layout plays. It outlives a step to another folder, but not
  // the layout or the Library it was started in (CORE-4977).
  const [started, setStarted] = useState<{ libraryID: string; entry: WatchEntry } | null>(null);
  const playing = watching && started?.libraryID === libraryID ? started.entry : null;
  const identity = useViewerIdentity();
  const host = usePlayerHost();
  const sources = useSourceQueue();
  const engagementEpoch = useEngagementEpoch();
  const paneId = useId();
  const [paneWidth, setPaneWidth] = useState(readFolderPaneWidth);
  const [paneMode, setPaneMode] = useState<FolderPaneMode>(readFolderPaneMode);
  const folderKey = `${libraryID}\n${path}\n${retryTick}`;
  const seenFolderKeyRef = useRef(folderKey);
  const pageRef = useRef<(OpenFolderPage & { start: number }) | null>(null);
  pageRef.current = page;
  const loadSeqRef = useRef(0);

  useEffect(() => {
    loadSeqRef.current += 1;
    const sameFolder = seenFolderKeyRef.current === folderKey;
    seenFolderKeyRef.current = folderKey;
    let start = sameFolder ? (pageRef.current?.start ?? 0) : 0;
    const loadedCount = sameFolder ? (pageRef.current?.items.length ?? 0) : 0;
    if (!sameFolder) {
      pageRef.current = null;
      setPage(null);
      setFailed(false);
    }
    const controller = new AbortController();
    (async () => {
      let first = await fetchLibraryFolder(
        { libraryID, path, limit: LIBRARY_FOLDER_PAGE, offset: start },
        controller.signal,
      );
      // A rescan may remove the last page while it is open.
      if (start > 0 && start >= first.total && !controller.signal.aborted) {
        start = 0;
        first = await fetchLibraryFolder(
          { libraryID, path, limit: LIBRARY_FOLDER_PAGE, offset: start },
          controller.signal,
        );
      }
      const items = [...first.items];
      const target = Math.min(loadedCount, first.total - start);
      while (items.length > 0 && items.length < target && !controller.signal.aborted) {
        const next = await fetchLibraryFolder(
          { libraryID, path, limit: LIBRARY_FOLDER_PAGE, offset: start + items.length },
          controller.signal,
        );
        if (next.items.length === 0) break;
        items.push(...next.items);
      }
      if (!controller.signal.aborted) {
        setPage({ ...first, items, start, epoch: engagementEpoch });
        setFailed(false);
      }
    })().catch(() => {
      if (!controller.signal.aborted && !pageRef.current) setFailed(true);
    });
    return () => controller.abort();
  }, [folderKey, libraryID, path, engagementEpoch]);

  async function loadMore(back = false) {
    if (!page) return;
    const loadSeq = loadSeqRef.current;
    setLoadingMore(true);
    try {
      const next = await fetchLibraryFolder({
        libraryID,
        path,
        limit: LIBRARY_FOLDER_PAGE,
        offset: back
          ? Math.max(0, page.start - LIBRARY_FOLDER_PAGE)
          : page.start + page.items.length,
      });
      if (loadSeq !== loadSeqRef.current) return;
      // The folder may have shrunk between the rendered count and this
      // click. Keep the current page visible until the first page arrives.
      if (!next.items.length) {
        const first = await fetchLibraryFolder({
          libraryID,
          path,
          limit: LIBRARY_FOLDER_PAGE,
          offset: 0,
        });
        if (loadSeq === loadSeqRef.current && first.path === page.path)
          setPage({ ...first, start: 0, epoch: page.epoch });
        return;
      }
      setPage((current) =>
        current && current.path === next.path
          ? back
            ? {
                ...next,
                epoch: current.epoch,
                start: Math.max(0, page.start - LIBRARY_FOLDER_PAGE),
              }
            : current.items.length >= LIBRARY_FOLDER_PAGE
              ? { ...next, epoch: current.epoch, start: page.start + page.items.length }
              : { ...current, total: next.total, items: [...current.items, ...next.items] }
          : current,
      );
    } catch {
      if (loadSeq === loadSeqRef.current) setFailed(true);
    } finally {
      setLoadingMore(false);
    }
  }

  const items = useMemo(() => page?.items ?? [], [page]);
  // The display controls stay up while the next folder loads, so a step
  // between two folders with Media does not shift the panes.
  const hadItemsRef = useRef(false);
  if (page || failed) hadItemsRef.current = items.length > 0;
  // The watch layout keeps them in every folder, so its player can be left.
  const showDisplay = hadItemsRef.current || watching;
  const queue = useMemo(() => playQueueOf(items), [items]);
  const videos = useMemo(() => playQueueOf(items.filter(isVideoItem)), [items]);
  const display: LibraryViewMode = watching ? "list" : viewMode;

  function setEntry(entry: WatchEntry) {
    setStarted({ libraryID, entry });
  }

  function chooseDisplay(next: LibraryViewMode) {
    setStarted(null);
    chooseWatching(false);
    chooseViewMode(next);
  }

  function watchHere(item: SourceItem) {
    // Music docked by the player host would play over the video.
    sources?.clear();
    host?.stop();
    setEntry({
      mediaId: item.id,
      search: "",
      state: {
        ...navTitleState(identity, item.title),
        // Whole, not a queueWindow: that cap keeps history entries small, and
        // this queue never enters one.
        queue: videos,
        queueIdentity: identity,
        explicitQueue: true,
        startID: newStartID(),
      },
    });
  }
  const repeated = useMemo(() => repeatedTitles(items), [items]);
  const crumbs = page?.crumbs ?? [];
  const openName = crumbs.at(-1)?.name ?? t("libraryFoldersAll");
  const empty = page !== null && page.folders.length === 0 && page.total === 0;
  // The open folder counts every Media at or below it, as its link in the
  // parent folder does: its own Media plus each subfolder's. page.total alone
  // counts only the Media directly in it, so a folder of folders (a
  // single-root Library opens straight into one) would read "0 items".
  const folderCount = page
    ? page.total + page.folders.reduce((sum, folder) => sum + folder.mediaCount, 0)
    : 0;

  return (
    <AppShell actions={<ViewerActions />}>
      <div className="flex flex-col gap-4">
        <LibraryHeader nodeID={nodeID} libraryID={libraryID} heading={heading} />

        <div className="bf-folder-toolbar">
          {switcher}
          {showDisplay && (
            <div className="bf-folder-display">
              {!watching && videos.length > 0 && (
                <VideoClickSelect
                  value={videoClick ?? (viewMode === "list" ? "play" : "details")}
                  onChange={chooseVideoClick}
                />
              )}
              {(display === "poster" || display === "thumbnail") && <PosterSizeControl />}
              <LibraryDisplayToggle
                mode={viewMode}
                onChange={chooseDisplay}
                watching={watching}
                onWatch={() => chooseWatching(true)}
              />
            </div>
          )}
        </div>

        <div className="bf-folder-view">
          <div
            className="bf-folder-split"
            style={{ "--bf-folder-pane-width": `${paneWidth}px` } as CSSProperties}
          >
            <aside id={paneId} className="bf-folder-tree-pane">
              <div className="bf-folder-pane-head">
                <span aria-hidden className="bf-folder-pane-title">
                  {t("libraryFoldersListLabel")}
                </span>
                <div
                  role="group"
                  aria-label={t("libraryFoldersPaneMode")}
                  className="bf-view-switch"
                >
                  {PANE_MODES.map(({ mode, label, Icon }) => (
                    <ActionTooltip key={mode} label={t(label)}>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        className="bf-chip bf-chip-square"
                        aria-label={t(label)}
                        aria-pressed={paneMode === mode}
                        onClick={() => {
                          setPaneMode(mode);
                          writeFolderPaneMode(mode);
                        }}
                      >
                        <Icon aria-hidden className="size-4" />
                      </Button>
                    </ActionTooltip>
                  ))}
                </div>
              </div>
              {paneMode === "tree" ? (
                <LibraryFolderTree
                  key={libraryID}
                  libraryID={libraryID}
                  // The server's cleaned path once the folder is read, so a
                  // hand-typed trailing slash still marks the node.
                  selectedPath={page?.path ?? path}
                  openPage={page}
                />
              ) : (
                <LibraryFolderList
                  key={libraryID}
                  libraryID={libraryID}
                  page={page}
                  selectedPath={page?.path ?? path}
                  failed={failed}
                />
              )}
            </aside>
            <FolderPaneResizer
              paneId={paneId}
              width={paneWidth}
              onChange={setPaneWidth}
              onCommit={writeFolderPaneWidth}
            />
            <div className="bf-folder-main">
              <div className={watching ? "bf-folder-watch" : undefined}>
                <div className="bf-folder-content">
                  <div className="bf-folder-head">
                    <nav aria-label={t("libraryFoldersPathLabel")}>
                      <ol className="bf-crumbs">
                        {/* The root list is a step back only when it lists more than one root. */}
                        {(page ? page.rootCount > 1 || !page.path : !path) && (
                          <Crumb
                            label={t("libraryFoldersAll")}
                            search={folderSearch()}
                            current={page ? !page.path : !path}
                          />
                        )}
                        {crumbs.map((crumb, index) => (
                          <Crumb
                            key={crumb.path}
                            label={crumb.name}
                            search={folderSearch(crumb.path)}
                            current={index === crumbs.length - 1}
                          />
                        ))}
                      </ol>
                    </nav>
                    <p role="status" className="bf-folder-total">
                      {page === null
                        ? failed
                          ? ""
                          : t("loading")
                        : page.path
                          ? t("libraryBrowseCount", { count: folderCount })
                          : ""}
                    </p>
                  </div>
                  {failed && (
                    <div role="alert" className="bf-empty flex flex-col gap-3">
                      <p className="text-sm text-[var(--text-secondary)]">
                        {t("libraryFoldersLoadFailed")}
                      </p>
                      <Button variant="outline" onClick={() => setRetryTick((tick) => tick + 1)}>
                        {t("jobRetryAction")}
                      </Button>
                    </div>
                  )}
                  {empty && !failed && (
                    <div role="status" className="bf-empty">
                      <p className="text-sm text-[var(--text-secondary)]">
                        {t("libraryFoldersEmpty")}
                      </p>
                    </div>
                  )}

                  {/* The one-level pane lists the subfolders, so point at it. */}
                  {page && paneMode === "list" && page.folders.length > 0 && page.total === 0 && (
                    <p className="bf-folder-hint">{t("libraryFoldersChoose")}</p>
                  )}

                  {page && paneMode === "tree" && page.folders.length > 0 && (
                    <ul aria-label={t("libraryFoldersListLabel")} className="bf-folder-list">
                      {page.folders.map((folder) => (
                        <li key={folder.path}>
                          <Link to={{ search: folderSearch(folder.path) }} className="bf-folder">
                            <Folder aria-hidden className="bf-folder-icon size-4 shrink-0" />
                            <span className="bf-folder-name">
                              <span>{folder.name}</span>
                            </span>
                            <span className="bf-folder-count">
                              {t("libraryBrowseCount", { count: folder.mediaCount })}
                            </span>
                            <ChevronRight
                              aria-hidden
                              className="bf-folder-chevron size-4 shrink-0"
                            />
                          </Link>
                        </li>
                      ))}
                    </ul>
                  )}

                  {items.length > 0 && page && (
                    <>
                      {page.start > 0 && (
                        <Button
                          variant="outline"
                          disabled={loadingMore}
                          onClick={() => void loadMore(true)}
                        >
                          {t("circleEarlier")}
                        </Button>
                      )}
                      {/* The server orders the folder's Media by their ordinals, then file name. */}
                      <ul aria-label={openName} className={libraryViewClass(display)}>
                        {items.map((item, index) => (
                          <MediaItemCard
                            key={item.id}
                            item={item}
                            queue={clickQueue(item, watching ? "play" : videoClick, queue, videos)}
                            posInSet={page.start + index + 1}
                            setSize={page.total}
                            showYear={showsYear(item, repeated)}
                            playOnActivate={playsOnClick(
                              item,
                              watching ? "play" : videoClick,
                              display === "list",
                            )}
                            display={display}
                            onPlay={
                              watching && isVideoItem(item) && !item.locked ? watchHere : undefined
                            }
                            current={playing?.mediaId === item.id}
                          />
                        ))}
                      </ul>
                    </>
                  )}
                  {page && page.start + items.length < page.total && (
                    <Button
                      variant="outline"
                      className="self-center"
                      disabled={loadingMore}
                      onClick={() => void loadMore()}
                    >
                      {t("libraryFoldersLoadMore")}
                    </Button>
                  )}
                </div>
                {watching && (
                  <FolderWatchPane
                    entry={playing}
                    onAdvance={setEntry}
                    onStop={() => setStarted(null)}
                  />
                )}
              </div>
            </div>
          </div>
        </div>
      </div>
    </AppShell>
  );
}

function Crumb({ label, search, current }: { label: string; search: string; current: boolean }) {
  return (
    <li>
      {current ? (
        <span aria-current="page" className="bf-crumb">
          {label}
        </span>
      ) : (
        <Link to={{ search }} className="bf-crumb">
          {label}
        </Link>
      )}
    </li>
  );
}
