import { ChevronRight, Folder } from "lucide-react";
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
import { Segmented } from "@/components/ui/segmented";
import { useT } from "@/lib/i18n";
import { useEngagementEpoch } from "../actions";
import { FolderPaneResizer } from "../components/FolderPaneResizer";
import { LibraryDisplayToggle, useLibraryViewMode } from "../components/LibraryDisplayToggle";
import { LibraryFolderList } from "../components/LibraryFolderList";
import { LibraryFolderTree } from "../components/LibraryFolderTree";
import { LibraryHeader } from "../components/LibraryPivots";
import { MediaItemCard } from "../components/MediaItemCard";
import { PosterSizeControl } from "../components/PosterSizeControl";
import { ViewerActions } from "../components/ViewerActions";
import { repeatedTitles, showsYear } from "../lib/cardTitles";
import {
  type FolderPaneMode,
  readFolderPaneMode,
  readFolderPaneWidth,
  writeFolderPaneMode,
  writeFolderPaneWidth,
} from "../lib/folderPane";
import { libraryViewClass } from "../lib/libraryBrowse";
import {
  fetchLibraryFolder,
  folderPath,
  folderSearch,
  LIBRARY_FOLDER_PAGE,
  type LibraryFolderPage,
} from "../lib/libraryFolders";
import { playQueueOf } from "../lib/watchQueue";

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
  const [page, setPage] = useState<LibraryFolderPage | null>(null);
  const [failed, setFailed] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [retryTick, setRetryTick] = useState(0);
  const [viewMode, chooseViewMode] = useLibraryViewMode(libraryID);
  const engagementEpoch = useEngagementEpoch();
  const paneId = useId();
  const [paneWidth, setPaneWidth] = useState(readFolderPaneWidth);
  const [paneMode, setPaneMode] = useState<FolderPaneMode>(readFolderPaneMode);
  const folderKey = `${libraryID}\n${path}\n${retryTick}`;
  const seenFolderKeyRef = useRef(folderKey);
  const pageRef = useRef<LibraryFolderPage | null>(null);
  pageRef.current = page;
  const loadSeqRef = useRef(0);

  useEffect(() => {
    loadSeqRef.current += 1;
    const sameFolder = seenFolderKeyRef.current === folderKey;
    seenFolderKeyRef.current = folderKey;
    const loadedCount = sameFolder ? (pageRef.current?.items.length ?? 0) : 0;
    if (!sameFolder) {
      pageRef.current = null;
      setPage(null);
      setFailed(false);
    }
    const controller = new AbortController();
    (async () => {
      const first = await fetchLibraryFolder(
        { libraryID, path, limit: LIBRARY_FOLDER_PAGE, offset: 0 },
        controller.signal,
      );
      const items = [...first.items];
      const target = Math.min(loadedCount, first.total);
      while (items.length > 0 && items.length < target && !controller.signal.aborted) {
        const next = await fetchLibraryFolder(
          { libraryID, path, limit: LIBRARY_FOLDER_PAGE, offset: items.length },
          controller.signal,
        );
        if (next.items.length === 0) break;
        items.push(...next.items);
      }
      if (!controller.signal.aborted) {
        setPage({ ...first, items });
        setFailed(false);
      }
    })().catch(() => {
      if (!controller.signal.aborted && !pageRef.current) setFailed(true);
    });
    return () => controller.abort();
  }, [folderKey, libraryID, path, engagementEpoch]);

  async function loadMore() {
    if (!page) return;
    const loadSeq = loadSeqRef.current;
    setLoadingMore(true);
    try {
      const next = await fetchLibraryFolder({
        libraryID,
        path,
        limit: LIBRARY_FOLDER_PAGE,
        offset: page.items.length,
      });
      if (loadSeq !== loadSeqRef.current) return;
      setPage((current) =>
        current && current.path === next.path
          ? { ...current, total: next.total, items: [...current.items, ...next.items] }
          : current,
      );
    } catch {
      if (loadSeq === loadSeqRef.current) setFailed(true);
    } finally {
      setLoadingMore(false);
    }
  }

  const items = useMemo(() => page?.items ?? [], [page]);
  const queue = useMemo(() => playQueueOf(items), [items]);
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
        <LibraryHeader
          nodeID={nodeID}
          libraryID={libraryID}
          heading={heading}
          aside={
            <p role="status" className="text-sm text-[var(--text-muted)]">
              {page === null
                ? failed
                  ? ""
                  : t("loading")
                : page.path
                  ? t("libraryBrowseCount", { count: folderCount })
                  : ""}
            </p>
          }
        />

        <div className="bf-folder-toolbar">
          {switcher}
          {switcher && <span aria-hidden="true" className="bf-folder-toolbar-sep" />}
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
        </div>

        <div
          className="bf-folder-split"
          style={{ "--bf-folder-pane-width": `${paneWidth}px` } as CSSProperties}
        >
          <aside id={paneId} className="bf-folder-tree-pane">
            <div className="bf-folder-pane-mode">
              <Segmented
                label={t("libraryFoldersPaneMode")}
                value={paneMode}
                options={[
                  { value: "tree", label: t("libraryFoldersPaneTree") },
                  { value: "list", label: t("libraryFoldersPaneList") },
                ]}
                onChange={(mode) => {
                  setPaneMode(mode);
                  writeFolderPaneMode(mode);
                }}
              />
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
              <LibraryFolderList page={page} failed={failed} />
            )}
          </aside>
          <FolderPaneResizer
            paneId={paneId}
            width={paneWidth}
            onChange={setPaneWidth}
            onCommit={writeFolderPaneWidth}
          />
          <div className="bf-folder-content">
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
                <p className="text-sm text-[var(--text-secondary)]">{t("libraryFoldersEmpty")}</p>
              </div>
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
                      <ChevronRight aria-hidden className="bf-folder-chevron size-4 shrink-0" />
                    </Link>
                  </li>
                ))}
              </ul>
            )}

            {items.length > 0 && page && (
              <>
                <div className="flex flex-wrap items-center gap-3">
                  <LibraryDisplayToggle mode={viewMode} onChange={chooseViewMode} />
                  {(viewMode === "poster" || viewMode === "thumbnail") && (
                    <PosterSizeControl className="ml-auto" />
                  )}
                </div>
                {/* The server orders the folder's Media by their ordinals, then file name. */}
                <ul aria-label={openName} className={libraryViewClass(viewMode)}>
                  {items.map((item, index) => (
                    <MediaItemCard
                      key={item.id}
                      item={item}
                      queue={queue}
                      posInSet={index + 1}
                      setSize={page.total}
                      showYear={showsYear(item, repeated)}
                      playOnActivate={viewMode === "list"}
                      display={viewMode}
                    />
                  ))}
                </ul>
              </>
            )}
            {page && items.length < page.total && (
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
