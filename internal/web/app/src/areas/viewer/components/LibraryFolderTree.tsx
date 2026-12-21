import { ChevronRight, Folder } from "lucide-react";
import {
  type CSSProperties,
  type KeyboardEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { Tree } from "@/components/ui/tree";
import { useT } from "@/lib/i18n";
import { useEngagementEpoch } from "../actions";
import { scrollRowIntoPane } from "../lib/folderPane";
import {
  fetchLibraryFolder,
  folderSearch,
  type LibraryFolderEntry,
  type LibraryFolderPage,
} from "../lib/libraryFolders";

// The tree reads only each folder's subfolders, so it asks for one Media.
const TREE_READ_LIMIT = 1;
// Children are keyed by their parent's path; the roots sit under "".
const ROOTS = "";

type Children = Record<string, LibraryFolderEntry[]>;

// LibraryFolderTree is the left pane of the Folders view (CORE-3853): the
// Library's folders as an ARIA tree beside the open folder. It starts at the
// roots, or at the single root expanded, and reads a folder's subfolders only
// when it is expanded. The open folder's own read (`openPage`) seeds its
// children, and its crumbs expand every ancestor, so a shared link opens with
// the path to the folder already showing. Choosing a folder navigates, keeping
// it in the URL as the breadcrumbs and folder links do.
//
// The parent keys it by Library, so a new Library starts a new tree and reads
// still in flight for the old one land on an unmounted tree.
export function LibraryFolderTree({
  libraryID,
  selectedPath,
  openPage,
}: {
  libraryID: string;
  /** The open folder's path from the URL; "" at the roots. */
  selectedPath: string;
  /** The open folder's read, or null while it loads. */
  openPage: LibraryFolderPage | null;
}) {
  const t = useT();
  const navigate = useNavigate();
  const [children, setChildren] = useState<Children>({});
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set());
  const [rootsFailed, setRootsFailed] = useState(false);
  const [rootsTick, setRootsTick] = useState(0);
  // Hiding or restoring Media changes which folders the server lists and their
  // counts, so the tree re-reads what it shows when the epoch moves.
  const engagementEpoch = useEngagementEpoch();
  const readEpoch = useRef(engagementEpoch);
  const rootsKnown = useRef(false);
  // Folders read, or being read, since the epoch last moved.
  const requested = useRef(new Set<string>());
  // The open folder whose ancestors were last expanded: a re-read of the same
  // folder (Load more, an engagement refresh) leaves the tree as the viewer set it.
  const revealed = useRef<string | null>(null);

  const remember = useCallback((path: string, folders: LibraryFolderEntry[]) => {
    requested.current.add(path);
    setChildren((current) => ({ ...current, [path]: folders }));
  }, []);

  const setOpen = useCallback((path: string, open: boolean) => {
    setExpanded((current) => {
      if (current.has(path) === open) return current;
      const next = new Set(current);
      if (open) next.add(path);
      else next.delete(path);
      return next;
    });
  }, []);

  // The roots. A Library with one root answers with that root already open:
  // show it as the single top node, expanded, with its subfolders under it. A
  // re-read leaves it as the viewer set it, and keeps the old roots if it fails.
  useEffect(() => {
    const controller = new AbortController();
    setRootsFailed(false);
    fetchLibraryFolder(
      { libraryID, path: ROOTS, limit: TREE_READ_LIMIT, offset: 0 },
      controller.signal,
    )
      .then((page) => {
        if (controller.signal.aborted) return;
        const first = !rootsKnown.current;
        rootsKnown.current = true;
        if (page.path) {
          const name = page.crumbs.at(-1)?.name ?? page.path;
          const mediaCount =
            page.total + page.folders.reduce((sum, folder) => sum + folder.mediaCount, 0);
          remember(ROOTS, [{ path: page.path, name, mediaCount }]);
          remember(page.path, page.folders);
          if (first) setExpanded((current) => new Set(current).add(page.path));
        } else {
          remember(ROOTS, page.folders);
        }
      })
      .catch(() => {
        if (!controller.signal.aborted && !rootsKnown.current) setRootsFailed(true);
      });
    return () => controller.abort();
  }, [libraryID, remember, rootsTick, engagementEpoch]);

  // The open folder's read already lists its subfolders, and its crumbs name
  // every ancestor: expand them all so the open folder is in view. The root list
  // forgets the last one, so going Back to it expands them again.
  useEffect(() => {
    if (!openPage) return;
    if (!openPage.path) {
      revealed.current = null;
      return;
    }
    remember(openPage.path, openPage.folders);
    if (revealed.current === openPage.path) return;
    revealed.current = openPage.path;
    setExpanded((current) => {
      const next = new Set(current);
      for (const crumb of openPage.crumbs) next.add(crumb.path);
      return next;
    });
  }, [openPage, remember]);

  // Read the subfolders of every expanded folder, once each per epoch. The reads
  // are not aborted when another one lands (that re-runs this effect), but one
  // from an earlier epoch is ignored. When the epoch moves, expanded folders keep
  // their old rows until the new read lands; collapsed ones are forgotten and
  // read again when expanded. A failed first read collapses the folder rather
  // than retrying in a loop, and a failed re-read keeps the old rows; expanding
  // the folder again asks again.
  useEffect(() => {
    if (readEpoch.current !== engagementEpoch) {
      readEpoch.current = engagementEpoch;
      requested.current.clear();
      setChildren((current) =>
        Object.fromEntries(
          Object.entries(current).filter(([path]) => path === ROOTS || expanded.has(path)),
        ),
      );
    }
    for (const path of expanded) {
      if (requested.current.has(path)) continue;
      requested.current.add(path);
      const known = children[path] !== undefined;
      fetchLibraryFolder({ libraryID, path, limit: TREE_READ_LIMIT, offset: 0 })
        .then((page) => {
          if (readEpoch.current === engagementEpoch) remember(path, page.folders);
        })
        .catch(() => {
          if (readEpoch.current !== engagementEpoch) return;
          requested.current.delete(path);
          if (!known) setOpen(path, false);
        });
    }
  }, [expanded, children, libraryID, remember, setOpen, engagementEpoch]);

  // Bring the open folder's row into view once per opening, as soon as its
  // ancestors' reads (`children`, `expanded`) have drawn it. Focus stays put.
  const treeRef = useRef<HTMLDivElement>(null);
  const placed = useRef({ path: "", done: false });
  useLayoutEffect(() => {
    if (placed.current.path !== selectedPath) placed.current = { path: selectedPath, done: false };
    if (placed.current.done) return;
    const pane = treeRef.current?.parentElement;
    const row = treeRef.current?.querySelector('[aria-selected="true"]');
    if (!pane || !row) return;
    placed.current.done = true;
    scrollRowIntoPane(pane, row);
  }, [selectedPath, children, expanded]);

  function choose(path: string) {
    setOpen(path, true);
    if (path !== selectedPath) navigate({ search: folderSearch(path) });
  }

  const roots = children[ROOTS];
  if (rootsFailed) {
    return (
      <div role="alert" className="bf-folder-tree-note">
        <p>{t("libraryFoldersLoadFailed")}</p>
        <Button variant="outline" size="sm" onClick={() => setRootsTick((tick) => tick + 1)}>
          {t("jobRetryAction")}
        </Button>
      </div>
    );
  }
  if (!roots) {
    return <p className="bf-folder-tree-note">{t("loading")}</p>;
  }

  const rows: { folder: LibraryFolderEntry; level: number }[] = [];
  const walk = (folders: LibraryFolderEntry[], level: number) => {
    for (const folder of folders) {
      rows.push({ folder, level });
      const below = children[folder.path];
      if (expanded.has(folder.path) && below) walk(below, level + 1);
    }
  };
  walk(roots, 1);

  return (
    <div ref={treeRef}>
      <Tree.Root aria-label={t("libraryFoldersTreeLabel")} className="bf-folder-tree">
        {rows.map(({ folder, level }) => {
          const known = children[folder.path];
          // A folder is a leaf once its read finds no subfolders; until then it
          // may hold some, so it offers to expand.
          const leaf = known !== undefined && known.length === 0;
          const open = !leaf && expanded.has(folder.path);
          const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
            if (event.key === "Enter" || event.key === " ") {
              event.preventDefault();
              choose(folder.path);
            } else if (event.key === "ArrowRight" && !leaf && !open) {
              // Expand in place; the tree moves into the children on the next press.
              event.preventDefault();
              event.stopPropagation();
              setOpen(folder.path, true);
            } else if (event.key === "ArrowLeft" && open) {
              // Collapse in place; the tree moves to the parent on the next press.
              event.preventDefault();
              event.stopPropagation();
              setOpen(folder.path, false);
            }
          };
          return (
            <Tree.Item
              key={folder.path}
              aria-label={`${folder.name}, ${t("libraryBrowseCount", { count: folder.mediaCount })}`}
              aria-level={level}
              aria-selected={folder.path === selectedPath}
              aria-expanded={leaf ? undefined : open}
              className="bf-folder-node"
              style={{ "--bf-folder-depth": level - 1 } as CSSProperties}
              onClick={() => choose(folder.path)}
              onKeyDown={onKeyDown}
            >
              <span
                aria-hidden
                className="bf-folder-node-toggle"
                data-open={open || undefined}
                data-leaf={leaf || undefined}
                onClick={(event) => {
                  if (leaf) return;
                  event.stopPropagation();
                  setOpen(folder.path, !open);
                }}
              >
                <ChevronRight className="size-3.5" />
              </span>
              <Folder aria-hidden className="bf-folder-icon size-4 shrink-0" />
              <span className="bf-folder-node-name">{folder.name}</span>
              <span aria-hidden className="bf-folder-node-count">
                {folder.mediaCount}
              </span>
            </Tree.Item>
          );
        })}
      </Tree.Root>
    </div>
  );
}
