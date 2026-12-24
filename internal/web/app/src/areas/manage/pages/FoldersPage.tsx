import { ChevronDown, Folder, Settings2 } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import {
  RescanAllButton,
  RescanButton,
  RescanStatus,
  startRescan,
  useRescanState,
} from "@/components/beamfall/LibraryRescan";
import { SourceHealthNote } from "@/components/beamfall/SourceHealthNote";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  ManageSection,
  PathPickerField,
  StatusChip,
} from "@/components/beamfall/workbench";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Tree } from "@/components/ui/tree";
import { displayString } from "@/lib/display";
import {
  createManagedFolder,
  deleteManagedPath,
  fetchFolderTree,
  fetchLibraries,
  fetchLibraryTypes,
  fetchPlugins,
  moveManagedPath,
  renameManagedPath,
  restoreManagedPath,
} from "@/lib/graphql";
import type {
  FolderEntryInfo,
  LibraryInfo,
  LibraryTypeInfo,
  ManagedTrashInfo,
  PluginSummary,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { libraryIcon } from "@/lib/libraryIcons";
import { type libraryControls, libraryRows, pluginIcon } from "@/lib/libraryTypes";

// Human-readable file size for a folder-tree leaf's meta column. Binary units,
// one significant decimal — matches the manage-folder-tree mockup's `.meta`.
function formatNodeSize(bytes: number): string {
  if (bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const exp = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const value = bytes / 1024 ** exp;
  const text = exp === 0 ? String(value) : value.toFixed(1);
  return `${text} ${units[exp]}`;
}

// Works on the files inside each file Library. Setting a Library up, its folders
// included, belongs to library settings, so saved folders are read-only here.
export function FoldersPage({ renameEnabled }: { renameEnabled: boolean }) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [plugins, setPlugins] = useState<PluginSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [typesFailed, setTypesFailed] = useState(false);
  const [types, setTypes] = useState<LibraryTypeInfo[]>([]);
  const request = useRef(0);

  const load = useCallback(async () => {
    const current = ++request.current;
    setLoadFailed(false);
    setLoading(true);
    try {
      const [libs, plugs, declared] = await Promise.all([
        fetchLibraries(),
        fetchPlugins(),
        fetchLibraryTypes().catch(() => null),
      ]);
      if (request.current !== current) return;
      // The types say which libraries hold files. A failed list must not strand
      // the libraries, so keep any last successful one until retry.
      setTypesFailed(declared === null);
      if (declared) setTypes(declared);
      setLibraries(libs);
      setPlugins(plugs);
    } catch {
      if (request.current === current) setLoadFailed(true);
    } finally {
      if (request.current === current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const { rows, scannable } = libraryRows(
    libraries,
    typesFailed && !types.length ? null : types,
    plugins,
    false,
    true,
  );
  const renderRow = ({ library, controls, plugin }: (typeof rows)[number]) => (
    <LibraryRow
      key={library.id}
      library={library}
      controls={controls}
      pluginLabel={displayString(plugin?.displayName, displayLocale)}
      renameEnabled={renameEnabled}
      defaultOpen={rows.length === 1}
    />
  );
  const listStyle =
    "divide-y divide-[var(--border-hairline)] border-y border-[var(--border-hairline)]";

  return (
    <ManageSection>
      <div className="flex flex-wrap items-center gap-2 pb-3">
        {typesFailed && <ErrorState message="libraryTypesFailed" onRetry={() => void load()} />}
        {scannable.length > 0 && <RescanAllButton libraries={scannable} />}
        <Link
          to="/console/libraries"
          className="inline-flex min-h-8 items-center gap-2 text-dense text-[var(--text-secondary)] hover:underline sm:ms-auto"
        >
          <Settings2 className="size-4 shrink-0" aria-hidden />
          {t("manageLibConsoleLink")}
        </Link>
      </div>
      {loading && !libraries.length ? (
        <Skeleton aria-hidden="true" data-library-skeleton className="my-3 h-48 rounded-xl" />
      ) : loadFailed ? (
        <ErrorState message="convertLibrariesUnavailable" onRetry={() => void load()} />
      ) : rows.length ? (
        <div className={listStyle}>{rows.map(renderRow)}</div>
      ) : (
        <EmptyLine message={t("manageFilesEmpty")} />
      )}
    </ManageSection>
  );
}

function LibraryRow({
  library,
  controls,
  pluginLabel,
  renameEnabled,
  defaultOpen,
}: {
  library: LibraryInfo;
  controls: ReturnType<typeof libraryControls>;
  pluginLabel: string;
  renameEnabled: boolean;
  defaultOpen: boolean;
}) {
  const t = useT();
  const savedRootsKey = controls.folders ? (library.roots ?? []).join("\n") : "";
  // A library with no folder opens to say where to add one.
  const [expanded, setExpanded] = useState(defaultOpen || (controls.required && !savedRootsKey));
  const [tree, setTree] = useState<FolderEntryInfo | null>(null);
  const [currentBrowsePath, setCurrentBrowsePath] = useState<string | undefined>(undefined);
  const [selectedPath, setSelectedPath] = useState("");
  const [selectedKind, setSelectedKind] = useState<"folder" | "file">("folder");
  const [folderName, setFolderName] = useState("");
  const [renameTo, setRenameTo] = useState("");
  const [moveDestination, setMoveDestination] = useState("");
  const [lastTrash, setLastTrash] = useState<ManagedTrashInfo | null>(null);
  const [busy, setBusy] = useState(false);
  const [cardError, setCardError] = useState("");
  const treeRequest = useRef(0);
  const selectedPathRef = useRef(selectedPath);
  selectedPathRef.current = selectedPath;
  const rescanPhase = useRescanState(library.id).phase;
  const scanBusy = rescanPhase === "starting" || rescanPhase === "scanning";

  useEffect(() => {
    // A saved root change invalidates disk targets even while the row is folded.
    setTree(null);
    setSelectedPath("");
    setCurrentBrowsePath(undefined);
  }, [savedRootsKey]);

  const loadTree = useCallback(async () => {
    if (!savedRootsKey.trim()) return;
    const request = ++treeRequest.current;
    try {
      const next = await fetchFolderTree(library.id, currentBrowsePath, 2);
      if (request !== treeRequest.current) return;
      setTree(next);
      const firstRoot = next.children?.find((entry) => entry.kind === "folder");
      if (!selectedPathRef.current && firstRoot) {
        setSelectedPath(firstRoot.path);
        setSelectedKind("folder");
      }
    } catch {
      if (request === treeRequest.current) setTree(null);
    }
  }, [library.id, currentBrowsePath, savedRootsKey]);

  useEffect(() => {
    if (!expanded) return;
    void loadTree();
    return () => {
      // The next opening or browse path owns its own response.
      treeRequest.current++;
    };
  }, [expanded, loadTree]);

  const onScan = async () => {
    const path = selectedPath.trim();
    if (!path) {
      setCardError(t("selectFolderToScan"));
      return;
    }
    if (selectedKind !== "folder") {
      setCardError(t("selectFolderToScan"));
      return;
    }
    setCardError("");
    // The tracker drives the status chip below, like a full rescan (CORE-2012).
    if ((await startRescan(library.id, [path])) === "refused") setCardError(t("scanNeedsUnlock"));
  };

  const parentForCreate = selectedKind === "folder" ? selectedPath : dirname(selectedPath);

  const onCreateFolder = async () => {
    const name = folderName.trim();
    if (!parentForCreate || !name) return;
    setBusy(true);
    setCardError("");
    try {
      const created = await createManagedFolder(library.id, parentForCreate, name);
      setFolderName("");
      setSelectedPath(created.path);
      setSelectedKind(created.kind);
      await loadTree();
    } catch (err) {
      setCardError(err instanceof Error ? err.message : t("managedFileOperationFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onRename = async () => {
    const name = renameTo.trim();
    if (!renameEnabled || !selectedPath || !name) return;
    setBusy(true);
    setCardError("");
    try {
      const renamed = await renameManagedPath(library.id, selectedPath, name);
      setRenameTo("");
      setSelectedPath(renamed.path);
      setSelectedKind(renamed.kind);
      await loadTree();
    } catch (err) {
      setCardError(err instanceof Error ? err.message : t("managedFileOperationFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onMove = async () => {
    const destination = moveDestination.trim();
    if (!selectedPath || !destination) return;
    setBusy(true);
    setCardError("");
    try {
      const moved = await moveManagedPath(library.id, selectedPath, destination);
      setMoveDestination("");
      setSelectedPath(moved.path);
      setSelectedKind(moved.kind);
      await loadTree();
    } catch (err) {
      setCardError(err instanceof Error ? err.message : t("managedFileOperationFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onDelete = async () => {
    if (!selectedPath) return;
    setBusy(true);
    setCardError("");
    try {
      const trash = await deleteManagedPath(library.id, selectedPath);
      setLastTrash(trash);
      setSelectedPath(dirname(trash.originalPath));
      setSelectedKind("folder");
      await loadTree();
    } catch (err) {
      setCardError(err instanceof Error ? err.message : t("managedFileOperationFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onRestore = async () => {
    if (!lastTrash) return;
    setBusy(true);
    setCardError("");
    try {
      const restored = await restoreManagedPath(library.id, lastTrash.trashID);
      setSelectedPath(restored.path);
      setSelectedKind(restored.kind);
      setLastTrash(null);
      await loadTree();
    } catch (err) {
      setCardError(err instanceof Error ? err.message : t("managedFileOperationFailed"));
    } finally {
      setBusy(false);
    }
  };

  const savedRoots = controls.folders ? (library.roots ?? []) : [];
  const actionRow = "flex min-w-0 gap-2";
  const Icon =
    libraryIcon(library.icon) ?? (library.pluginID ? pluginIcon(library.pluginID) : Folder);
  const panelID = `library-options-${library.id}`;
  return (
    <article className="min-w-0 py-2">
      <header className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <h3 aria-label={library.title} className="min-w-0 flex-[1_1_15rem]">
          <Button
            type="button"
            variant="ghost"
            aria-expanded={expanded}
            aria-controls={panelID}
            className="group h-auto w-full justify-start gap-3 whitespace-normal px-1 py-2 text-start has-[>svg]:px-1"
            onClick={() => setExpanded(!expanded)}
          >
            <ChevronDown
              aria-hidden
              className="size-4 shrink-0 -rotate-90 text-muted-foreground group-aria-expanded:rotate-0 rtl:rotate-90"
            />
            <Icon aria-hidden className="size-5! shrink-0 text-[var(--text-secondary)]" />
            <span className="grid min-w-0 gap-0.5">
              <span className="text-[15px] font-semibold text-[var(--text-primary)] [overflow-wrap:anywhere]">
                {library.title}
              </span>
              <span
                className="min-w-0 text-xs font-normal text-muted-foreground [overflow-wrap:anywhere]"
                title={savedRoots.join("\n")}
              >
                {!controls.scan
                  ? pluginLabel
                  : savedRoots.length === 1
                    ? savedRoots[0]
                    : t("libraryFolderCount", { count: savedRoots.length })}
              </span>
            </span>
          </Button>
        </h3>
        <div className="flex max-w-full flex-wrap items-center gap-x-5 gap-y-2 py-1 max-sm:w-full max-sm:justify-between">
          {controls.scan && (
            <RescanButton variant="outline" libraryID={library.id} roots={savedRoots} />
          )}
        </div>
      </header>
      <div className="space-y-1 empty:hidden sm:ms-16">
        {controls.scan && <RescanStatus libraryID={library.id} hasRoots={savedRoots.length > 0} />}
        <SourceHealthNote sourceHealth={library.sourceHealth} />
        <ErrorLine message={cardError} />
      </div>
      <div
        id={panelID}
        hidden={!expanded}
        className="my-2 min-w-0 rounded-lg bg-[var(--bg-surface)] p-3 sm:p-4"
      >
        <div className="grid gap-1 pb-3 text-xs">
          {savedRoots.length > 0 && (
            <ul aria-label={t("libraryRoots")} className="grid gap-1">
              {savedRoots.map((root) => (
                <li key={root} className="break-all font-mono">
                  {root}
                </li>
              ))}
            </ul>
          )}
          <p className="text-[var(--text-muted)]">
            {savedRoots.length > 0 && `${t("foldersSetupHint")} `}
            <Link
              to={`/console/libraries#folders-${library.id}`}
              className="underline underline-offset-2"
            >
              {t("foldersSetupLink")}
            </Link>
          </p>
        </div>
        {savedRoots.length > 0 && (
          <section
            aria-label={t("libraryFileTools")}
            className="border-t border-[var(--border-hairline)] pt-3"
          >
            <p className="pb-3 text-xs text-[var(--text-muted)]">{t("libraryFileToolsHint")}</p>
            <div className="manage-folder-tools">
              {/* Disk operations refresh the folder they started in. Keep that target stable until the refresh completes. */}
              <div className="flex min-w-0 flex-col gap-1.5" inert={busy}>
                {currentBrowsePath && (
                  <div className="flex items-center gap-2 text-xs">
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      disabled={busy}
                      onClick={() => setCurrentBrowsePath(undefined)}
                    >
                      {t("back")}
                    </Button>
                    <span className="min-w-0 flex-1 break-all font-mono text-muted-foreground">
                      {currentBrowsePath}
                    </span>
                  </div>
                )}
                {tree ? (
                  <Tree.Root className="manage-folder-tree" aria-label={t("folderTree")}>
                    <FolderTree
                      entry={tree}
                      depth={0}
                      selectedPath={selectedPath}
                      onSelect={(entry) => {
                        if (busy) return;
                        setSelectedPath(entry.path);
                        setSelectedKind(entry.kind);
                      }}
                      onDrill={(entry) => {
                        if (!busy && entry.kind === "folder") setCurrentBrowsePath(entry.path);
                      }}
                    />
                  </Tree.Root>
                ) : (
                  <div className="manage-folder-tree" role="status" aria-label={t("folderTree")}>
                    <p className="text-xs text-[var(--text-muted)]">{t("folderTreeEmpty")}</p>
                  </div>
                )}
              </div>
              <div className="manage-folder-controls">
                <div className="manage-folder-selected">
                  <span className="manage-folder-selected-label">{t("selected")}</span>
                  <span className="manage-folder-selected-path">
                    {selectedPath || t("noFolderSelected")}
                  </span>
                  {selectedPath && (
                    <StatusChip tone={selectedKind === "folder" ? "green" : "neutral"}>
                      {t(selectedKind === "folder" ? "folderKindFolder" : "folderKindFile")}
                    </StatusChip>
                  )}
                  {selectedKind === "folder" &&
                    selectedPath &&
                    selectedPath !== currentBrowsePath && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="shrink-0"
                        disabled={busy}
                        onClick={() => setCurrentBrowsePath(selectedPath)}
                      >
                        {t("open")}
                      </Button>
                    )}
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="shrink-0"
                    disabled={busy || scanBusy || selectedKind !== "folder" || !selectedPath}
                    onClick={onScan}
                  >
                    {scanBusy ? t("rescanScanning") : t("scanOneFolder")}
                  </Button>
                </div>
                <div className={actionRow}>
                  <Input
                    aria-label={t("newFolderName")}
                    placeholder={t("newFolderName")}
                    autoComplete="off"
                    spellCheck={false}
                    value={folderName}
                    onChange={(e) => setFolderName(e.target.value)}
                    className="min-w-0 flex-1"
                  />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="w-28 shrink-0"
                    disabled={busy || !parentForCreate || !folderName.trim()}
                    onClick={onCreateFolder}
                  >
                    {t("createFolder")}
                  </Button>
                </div>
                <div className={actionRow}>
                  <Input
                    aria-label={t("renameTo")}
                    placeholder={t("renameTo")}
                    autoComplete="off"
                    spellCheck={false}
                    value={renameTo}
                    onChange={(e) => setRenameTo(e.target.value)}
                    className="min-w-0 flex-1"
                  />
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="w-28 shrink-0"
                    disabled={!renameEnabled || busy || !selectedPath || !renameTo.trim()}
                    onClick={onRename}
                  >
                    {t("rename")}
                  </Button>
                </div>
                <PathPickerField
                  id={`move-${library.id}`}
                  label={t("destinationFolder")}
                  role="incomingFolder"
                  value={moveDestination}
                  libraryID={library.id}
                  placeholder={t("destinationFolder")}
                  onChange={setMoveDestination}
                  inputClassName="min-w-0 flex-1"
                  actions={
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="w-28 shrink-0"
                      disabled={busy || !selectedPath || !moveDestination.trim()}
                      onClick={onMove}
                    >
                      {t("move")}
                    </Button>
                  }
                />
                <div className="flex flex-wrap justify-end gap-2 border-t border-[var(--border-hairline)] pt-3">
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={busy || !lastTrash}
                    onClick={onRestore}
                  >
                    {t("restore")}
                  </Button>
                  <AlertDialog>
                    <AlertDialogTrigger asChild>
                      <Button
                        type="button"
                        variant="danger"
                        size="sm"
                        disabled={busy || !selectedPath}
                      >
                        {t("delete")}
                      </Button>
                    </AlertDialogTrigger>
                    <AlertDialogContent>
                      <AlertDialogHeader>
                        <AlertDialogTitle>{t("delete")}</AlertDialogTitle>
                        <AlertDialogDescription>
                          {t("confirmDeleteManagedPath")}
                        </AlertDialogDescription>
                      </AlertDialogHeader>
                      <AlertDialogFooter>
                        <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                        <AlertDialogAction onClick={onDelete}>{t("delete")}</AlertDialogAction>
                      </AlertDialogFooter>
                    </AlertDialogContent>
                  </AlertDialog>
                </div>
              </div>
            </div>
          </section>
        )}
      </div>
    </article>
  );
}

// FolderTree renders the bounded server folder tree to the manage-folder-tree
// mockup's node structure: each node is a flat `.node.depth-N` treeitem (files
// also carry `.file`) with a leading glyph (▸ folder / · file), the name, and a
// right-aligned `.meta` (folder child count / file size) — not a nested
// indented button. The synthetic root (no path) renders no row, only children;
// its real-root children render at depth 0.
function FolderTree({
  entry,
  depth,
  selectedPath,
  onSelect,
  onDrill,
}: {
  entry: FolderEntryInfo;
  depth: number;
  selectedPath: string;
  onSelect: (entry: FolderEntryInfo) => void;
  onDrill: (entry: FolderEntryInfo) => void;
}) {
  const t = useT();
  const isSyntheticRoot = !entry.path;
  const isFolder = entry.kind === "folder";
  // The server's tree is depth-bounded and omits children it did not read, so
  // an absent list means the count is unknown, not zero (CORE-1140): such a
  // folder shows no count rather than a false "0 items".
  const loaded = entry.children;
  const childCount = loaded?.length ?? 0;
  const meta = isFolder
    ? loaded
      ? t("folderItemCount", { count: childCount })
      : ""
    : formatNodeSize(entry.size);

  return (
    <>
      {!isSyntheticRoot && (
        <Tree.Item
          aria-selected={entry.path === selectedPath}
          aria-expanded={isFolder && childCount > 0 ? true : undefined}
          aria-level={depth + 1}
          className={`manage-folder-node depth-${depth}${isFolder ? "" : " file"}`}
          onClick={() => onSelect(entry)}
          onDoubleClick={() => onDrill(entry)}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " ") {
              e.preventDefault();
              onSelect(entry);
            }
          }}
        >
          <span className="manage-folder-glyph" aria-hidden>
            {isFolder ? "▸" : "·"}
          </span>
          <span className="manage-folder-name">{entry.name}</span>
          <span className="manage-folder-meta">{meta}</span>
        </Tree.Item>
      )}
      {entry.children?.map((child) => (
        <FolderTree
          key={child.path}
          entry={child}
          depth={isSyntheticRoot ? 0 : depth + 1}
          selectedPath={selectedPath}
          onSelect={onSelect}
          onDrill={onDrill}
        />
      ))}
    </>
  );
}

function dirname(path: string) {
  const trimmed = path.replace(/\/+$/, "");
  const index = trimmed.lastIndexOf("/");
  return index > 0 ? trimmed.slice(0, index) : trimmed;
}
