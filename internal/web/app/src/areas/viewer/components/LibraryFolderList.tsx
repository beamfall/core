import { CornerLeftUp, Folder } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { ActionTooltip } from "@/components/ui/tooltip";
import { useT } from "@/lib/i18n";
import { useEngagementEpoch } from "../actions";
import {
  fetchLibraryFolder,
  folderSearch,
  type LibraryFolderEntry,
  type LibraryFolderPage,
} from "../lib/libraryFolders";

interface Column {
  /** The folder whose subfolders are listed; "" for the root list. */
  path: string;
  /** Its ancestors and itself, outermost first. */
  crumbs: LibraryFolderPage["crumbs"];
  folders: LibraryFolderEntry[];
  rootCount: number;
  epoch: number;
}

// The Folders view's left pane in list mode (CORE-3853): one level at a time,
// as a Finder column. It lists the open folder's subfolders. A folder without
// any stays in its parent's list, marked as open, so the pane never runs empty
// and its siblings are one click away. The last list stays up while the next
// folder loads.
//
// The parent keys it by Library.
export function LibraryFolderList({
  libraryID,
  page,
  selectedPath,
  failed,
}: {
  libraryID: string;
  page: LibraryFolderPage | null;
  /** The open folder's path, known before its read lands. */
  selectedPath: string;
  /** The open folder's read failed; the content beside the pane says so and offers Retry. */
  failed: boolean;
}) {
  const t = useT();
  const epoch = useEngagementEpoch();
  const navRef = useRef<HTMLElement>(null);
  const steppedRef = useRef(false);
  const [column, setColumn] = useState<Column | null>(null);
  const columnRef = useRef(column);
  columnRef.current = column;

  useEffect(() => {
    if (!page) return;
    const own: Column = { ...page, epoch };
    const above = page.crumbs.slice(0, -1);
    const hasParent = above.length > 0 || (page.crumbs.length === 1 && page.rootCount > 1);
    if (page.folders.length > 0 || !hasParent) {
      setColumn(own);
      return;
    }
    const parentPath = above.at(-1)?.path ?? "";
    const shown = columnRef.current;
    if (shown?.path === parentPath && shown.epoch === epoch) {
      steppedRef.current = false;
      return;
    }
    const controller = new AbortController();
    // Only the subfolders are wanted, so ask for one Media.
    fetchLibraryFolder({ libraryID, path: parentPath, limit: 1, offset: 0 }, controller.signal)
      .then((parent) => {
        if (!controller.signal.aborted) setColumn({ ...parent, epoch });
      })
      .catch(() => {
        // Without its siblings the folder still has its own (empty) level.
        if (!controller.signal.aborted && columnRef.current?.path !== parentPath) setColumn(own);
      });
    return () => controller.abort();
  }, [page, libraryID, epoch]);

  // A step replaces the link that held focus, so focus returns to the list for
  // the next one, unless the viewer has moved it elsewhere meanwhile.
  useEffect(() => {
    if (!column || !steppedRef.current) return;
    steppedRef.current = false;
    if (!document.activeElement || document.activeElement === document.body)
      navRef.current?.focus({ preventScroll: true });
  }, [column]);

  function onStep() {
    steppedRef.current = true;
  }

  if (!column) return failed ? null : <p className="bf-folder-tree-note">{t("loading")}</p>;

  const { crumbs, folders } = column;
  const above = crumbs.at(-2);
  // Above a root is the root list, a step only when it lists more than one.
  const up = above
    ? { name: above.name, search: folderSearch(above.path) }
    : crumbs.length === 1 && column.rootCount > 1
      ? { name: t("libraryFoldersAll"), search: folderSearch() }
      : null;
  const upLabel = up ? t("libraryFoldersUpTo", { name: up.name }) : "";

  return (
    <nav
      ref={navRef}
      tabIndex={-1}
      aria-label={t("libraryFoldersListLabel")}
      className="bf-folder-tree"
    >
      <div className="bf-folder-level">
        {up && (
          <ActionTooltip label={upLabel}>
            <Link
              to={{ search: up.search }}
              onClick={onStep}
              className="bf-folder-up"
              aria-label={upLabel}
            >
              <CornerLeftUp aria-hidden className="size-4" />
            </Link>
          </ActionTooltip>
        )}
        <Link
          to={{ search: folderSearch(column.path || undefined) }}
          onClick={onStep}
          aria-current={column.path === selectedPath ? "page" : undefined}
          className="bf-folder-node bf-folder-level-name"
        >
          <span className="bf-folder-node-name">
            {crumbs.at(-1)?.name ?? t("libraryFoldersAll")}
          </span>
        </Link>
      </div>
      {folders.length === 0 ? (
        <p className="bf-folder-tree-note">{t("libraryFoldersNoSubfolders")}</p>
      ) : (
        <ul className="bf-folder-tree">
          {folders.map((folder) => (
            <li key={folder.path}>
              <Link
                to={{ search: folderSearch(folder.path) }}
                onClick={onStep}
                aria-current={folder.path === selectedPath ? "page" : undefined}
                className="bf-folder-node"
                aria-label={`${folder.name}, ${t("libraryBrowseCount", { count: folder.mediaCount })}`}
              >
                <Folder aria-hidden className="bf-folder-icon size-4 shrink-0" />
                <span className="bf-folder-node-name">{folder.name}</span>
                <span aria-hidden className="bf-folder-node-count">
                  {folder.mediaCount}
                </span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </nav>
  );
}
