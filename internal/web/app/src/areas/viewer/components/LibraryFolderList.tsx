import { CornerLeftUp, Folder } from "lucide-react";
import { useEffect, useRef } from "react";
import { Link } from "react-router";
import { useT } from "@/lib/i18n";
import { folderSearch, type LibraryFolderPage } from "../lib/libraryFolders";

// The Folders view's left pane in list mode (CORE-3853): one level at a time,
// as Finder's column. It lists the open folder's subfolders with a step up to
// its parent; choosing one opens it, so the Media beside it follow and the
// list moves down into it. Everything comes from the open folder's own read.
export function LibraryFolderList({
  page,
  failed,
}: {
  page: LibraryFolderPage | null;
  /** The open folder's read failed; the content beside the pane says so and offers Retry. */
  failed: boolean;
}) {
  const t = useT();
  const navRef = useRef<HTMLElement>(null);
  const steppedRef = useRef(false);

  // A step replaces the link that held focus, so focus returns to the list for
  // the next one, unless the viewer has moved it elsewhere meanwhile.
  useEffect(() => {
    if (!page || !steppedRef.current) return;
    steppedRef.current = false;
    if (!document.activeElement || document.activeElement === document.body)
      navRef.current?.focus({ preventScroll: true });
  }, [page]);

  function onStep() {
    steppedRef.current = true;
  }

  if (!page && failed) return null;
  if (!page) return <p className="bf-folder-tree-note">{t("loading")}</p>;

  const crumbs = page.crumbs;
  // The parent is the crumb above the open folder; above a root it is the
  // root list, a step only when it lists more than one root.
  const parent =
    crumbs.length >= 2
      ? {
          name: crumbs[crumbs.length - 2].name,
          search: folderSearch(crumbs[crumbs.length - 2].path),
        }
      : crumbs.length === 1 && page.rootCount > 1
        ? { name: t("libraryFoldersAll"), search: folderSearch() }
        : null;

  return (
    <nav
      ref={navRef}
      tabIndex={-1}
      aria-label={t("libraryFoldersListLabel")}
      className="bf-folder-tree"
    >
      {parent && (
        <Link
          to={{ search: parent.search }}
          onClick={onStep}
          className="bf-folder-node bf-folder-up"
          aria-label={t("libraryFoldersUpTo", { name: parent.name })}
        >
          <CornerLeftUp aria-hidden className="size-4 shrink-0" />
          <span className="bf-folder-node-name">{parent.name}</span>
        </Link>
      )}
      {crumbs.length > 0 && (
        <p aria-current="page" className="bf-folder-node bf-folder-here">
          <Folder aria-hidden className="bf-folder-icon size-4 shrink-0" />
          <span className="bf-folder-node-name">{crumbs[crumbs.length - 1].name}</span>
        </p>
      )}
      {page.folders.length === 0 ? (
        <p className="bf-folder-tree-note">{t("libraryFoldersNoSubfolders")}</p>
      ) : (
        <ul className="bf-folder-tree" style={{ paddingInlineStart: crumbs.length > 0 ? 16 : 0 }}>
          {page.folders.map((folder) => (
            <li key={folder.path}>
              <Link
                to={{ search: folderSearch(folder.path) }}
                onClick={onStep}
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
