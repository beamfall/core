import { useCallback, useEffect, useRef, useState } from "react";
import { Link } from "react-router";
import { DeleteLibraryButton } from "@/components/beamfall/LibraryDelete";
import {
  RescanAllButton,
  RescanButton,
  RescanStatus,
  startRescan,
  useRescanState,
} from "@/components/beamfall/LibraryRescan";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  HelpTip,
  ManageField,
  ManageInlineForm,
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Tree } from "@/components/ui/tree";
import { displayString } from "@/lib/display";
import {
  createLibrary,
  createManagedFolder,
  deleteManagedPath,
  fetchFolderTree,
  fetchLibraries,
  fetchPlugins,
  moveManagedPath,
  renameManagedPath,
  restoreManagedPath,
  setLibraryPreviewClips,
  setLibraryRoots,
} from "@/lib/graphql";
import type {
  FolderEntryInfo,
  LibraryInfo,
  ManagedTrashInfo,
  PluginSummary,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import { useSession } from "@/lib/session";
import { SourceHealthNote } from "./SourceHealthNote";

const NONE = "__none__";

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

// Libraries: roots / preview-clips / scan per Library, plus Create Library with
// an optional plugin binding. Ported from app.js refreshManagerLibraries +
// renderManageLibraries + loadPluginOptions + create-library-form. Server is the
// authority; every toggle echoes the confirmed state and reverts on failure.
export function LibrariesPage({ renameEnabled }: { renameEnabled: boolean }) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const { manifest } = useSession();
  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [plugins, setPlugins] = useState<PluginSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  const [createError, setCreateError] = useState("");
  const [newTitle, setNewTitle] = useState("");
  const [newPlugin, setNewPlugin] = useState(NONE);

  const load = useCallback(async () => {
    setLoadFailed(false);
    setError("");
    setLoading(true);
    try {
      const [libs, plugs] = await Promise.all([fetchLibraries(), fetchPlugins()]);
      setLibraries(libs);
      setPlugins(plugs);
    } catch (err) {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  const onTogglePreview = async (lib: LibraryInfo, enabled: boolean) => {
    setError("");
    try {
      const updated = await setLibraryPreviewClips(lib.id, enabled);
      setLibraries((prev) =>
        prev.map((l) => (l.id === lib.id ? { ...l, previewClips: updated.previewClips } : l)),
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : t("couldNotUpdateLibrary"));
    }
  };

  // The rescan controls read saved roots from this list, so a save has to land
  // here: otherwise a library's first folder stays unscannable until reload.
  const onRootsSaved = useCallback((libraryID: string, roots: string[]) => {
    setLibraries((prev) => prev.map((l) => (l.id === libraryID ? { ...l, roots } : l)));
  }, []);

  const onCreate = async () => {
    const title = newTitle.trim();
    if (!title) return;
    setCreateError("");
    try {
      await createLibrary(title, newPlugin === NONE ? null : newPlugin);
      requestManifestRefresh();
      setNewTitle("");
      setNewPlugin(NONE);
      await load();
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : t("couldNotCreateLibrary"));
    }
  };

  return (
    <div className="space-y-4">
      <ManageSection actions={<RescanAllButton libraries={libraries} />}>
        {/* The other library settings live in the Server console (CORE-2445):
            say so here rather than leave people hunting for them. */}
        <p className="mb-3 text-sm text-muted-foreground">
          {t("manageLibConsoleNote")}{" "}
          <Link to="/console/libraries" className="underline underline-offset-2">
            {t("manageLibConsoleLink")}
          </Link>
        </p>
        <div data-setting="manage.libraries.list">
          {!loading && libraries.length === 0 ? (
            <EmptyLine message={t("libraryEmptyTitle")} />
          ) : (
            <div className="flex flex-col gap-4">
              {loading ? (
                <Skeleton aria-hidden="true" data-library-skeleton className="h-48 rounded-xl" />
              ) : (
                libraries.map((lib) => (
                  <LibraryRow
                    key={lib.id}
                    library={lib}
                    supportsPreviewClips={
                      manifest?.libraries?.find((item) => item.id === lib.id)
                        ?.supportsPreviewClips !== false
                    }
                    renameEnabled={renameEnabled}
                    onTogglePreview={onTogglePreview}
                    onRootsSaved={onRootsSaved}
                    onDeleted={() => void load()}
                  />
                ))
              )}
            </div>
          )}
        </div>
        {loadFailed && (
          <ErrorState message="convertLibrariesUnavailable" onRetry={() => void load()} />
        )}
        <ErrorLine message={error} />
      </ManageSection>

      <ManageSection title={t("createLibrary")}>
        <ManageInlineForm>
          <ManageField id="library-title" label={t("title")}>
            <Input
              id="library-title"
              value={newTitle}
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setNewTitle(e.target.value)}
            />
          </ManageField>
          <ManageField id="library-plugin" label={t("plugin")}>
            <Select value={newPlugin} onValueChange={setNewPlugin}>
              <SelectTrigger id="library-plugin" className="w-56">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={NONE}>{t("none")}</SelectItem>
                {plugins.map((p) => (
                  <SelectItem key={p.id} value={p.id}>
                    {displayString(p.displayName, displayLocale)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </ManageField>
          <Button type="button" onClick={onCreate} disabled={!newTitle.trim()}>
            {t("createLibrary")}
          </Button>
        </ManageInlineForm>
        <ErrorLine message={createError} />
      </ManageSection>
    </div>
  );
}

function LibraryRow({
  library,
  supportsPreviewClips,
  renameEnabled,
  onTogglePreview,
  onRootsSaved,
  onDeleted,
}: {
  library: LibraryInfo;
  supportsPreviewClips: boolean;
  renameEnabled: boolean;
  onTogglePreview: (lib: LibraryInfo, enabled: boolean) => Promise<void>;
  onRootsSaved: (libraryID: string, roots: string[]) => void;
  onDeleted: () => void;
}) {
  const t = useT();
  const savedRootsKey = (library.roots ?? []).join("\n");
  const [rootsText, setRootsText] = useState(savedRootsKey);
  const [newRoot, setNewRoot] = useState("");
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
  const selectedPathRef = useRef(selectedPath);
  selectedPathRef.current = selectedPath;
  const rescanPhase = useRescanState(library.id).phase;
  const scanBusy = rescanPhase === "starting" || rescanPhase === "scanning";

  useEffect(() => {
    setRootsText(savedRootsKey);
  }, [savedRootsKey]);

  const loadTree = useCallback(async () => {
    if (!savedRootsKey.trim()) {
      setTree(null);
      setSelectedPath("");
      return;
    }
    try {
      const next = await fetchFolderTree(library.id, currentBrowsePath, 2);
      setTree(next);
      const firstRoot = next.children?.find((entry) => entry.kind === "folder");
      if (!selectedPathRef.current && firstRoot) {
        setSelectedPath(firstRoot.path);
        setSelectedKind("folder");
      }
    } catch {
      setTree(null);
    }
  }, [library.id, currentBrowsePath, savedRootsKey]);

  useEffect(() => {
    void loadTree();
  }, [loadTree]);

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

  const rootsList = rootsText
    .split(/\n+/)
    .map((v) => v.trim())
    .filter(Boolean);
  const rootsDirty = rootsText !== savedRootsKey || Boolean(newRoot.trim());

  const onSaveRoots = async () => {
    setBusy(true);
    setCardError("");
    // A path typed into the picker but not yet staged is saved too, so Save
    // never silently drops what the field shows (CORE-2077).
    const nextRoots = [...new Set([...rootsList, newRoot.trim()].filter(Boolean))];
    try {
      const updated = await setLibraryRoots(library.id, nextRoots);
      setRootsText(updated.roots.join("\n"));
      setNewRoot("");
      onRootsSaved(library.id, updated.roots);
    } catch (err) {
      setCardError(err instanceof Error ? err.message : t("couldNotUpdateRoots"));
    } finally {
      setBusy(false);
    }
  };

  const onAddRoot = () => {
    const root = newRoot.trim();
    if (!root || rootsList.includes(root)) return;
    setRootsText([...rootsList, root].join("\n"));
    setNewRoot("");
  };

  const onRemoveRoot = (root: string) => {
    setRootsText(rootsList.filter((item) => item !== root).join("\n"));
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

  const savedRoots = library.roots ?? [];
  const actionRow = "flex min-w-0 gap-2";
  const rootsEditor = (
    <div className="space-y-2 pb-1">
      {rootsList.length > 0 && (
        <ul className="flex flex-col gap-1">
          {rootsList.map((root) => (
            <li
              key={root}
              className="flex min-w-0 items-center gap-2 rounded-md border border-[var(--border-hairline)] px-2 py-1"
            >
              <span className="min-w-0 flex-1 break-all font-mono text-xs">{root}</span>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                disabled={busy}
                onClick={() => onRemoveRoot(root)}
              >
                {t("remove")}
              </Button>
            </li>
          ))}
        </ul>
      )}
      <PathPickerField
        id={`roots-${library.id}`}
        label={t("libraryRoots")}
        role="libraryRoot"
        value={newRoot}
        libraryID={library.id}
        placeholder={t("rootsPlaceholder")}
        onChange={setNewRoot}
        inputClassName="min-w-0 flex-1 basis-48"
        actions={
          <>
            <Button
              type="button"
              variant="outline"
              size="sm"
              disabled={busy || !newRoot.trim()}
              onClick={onAddRoot}
            >
              {t("stagePathPickerRoot")}
            </Button>
            <Button type="button" size="sm" disabled={busy || !rootsDirty} onClick={onSaveRoots}>
              {t("save")}
            </Button>
          </>
        }
      />
      {rootsDirty && (
        <p className="text-xs text-muted-foreground" role="status">
          {t("manageUnsavedChanges")}
        </p>
      )}
      <SourceHealthNote sourceHealth={library.sourceHealth} />
    </div>
  );
  return (
    <article className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-surface)] p-4">
      <header className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-[1_1_12rem]">
          <h3 className="break-words text-[15px] font-semibold">{library.title}</h3>
          <p className="text-xs text-muted-foreground">
            {t("libraryFolderCount", { count: savedRoots.length })}
          </p>
        </div>
        {supportsPreviewClips && (
          <span className="bf-label-with-tip" data-setting="manage.libraries.previewClips">
            <label className="flex items-center gap-2 text-xs text-muted-foreground">
              <Switch
                aria-label={t("previewClips")}
                checked={library.previewClips !== false}
                onCheckedChange={(checked) => onTogglePreview(library, checked)}
              />
              {t("previewClips")}
            </label>
            <HelpTip label={t("previewClips")} text="manageLibPreviewClipsHelp" />
          </span>
        )}
        <RescanButton libraryID={library.id} roots={savedRoots} />
      </header>
      <div className="mt-2">
        <RescanStatus libraryID={library.id} hasRoots={savedRoots.length > 0} />
      </div>

      {/* The Library's folders lead the card: they are what a Library is set
          up with, and an empty one has nothing else to show (CORE-2077). */}
      <section className="mt-4 border-t border-[var(--border-hairline)] pt-3">
        {rootsEditor}
      </section>
      {savedRoots.length > 0 && (
        // Creating, renaming, moving and deleting change files on disk, not
        // the Library's setup, so they sit closed under their own name.
        <details className="group mt-4 border-t border-[var(--border-hairline)]">
          <summary className="cursor-pointer py-2.5 text-dense font-semibold">
            {t("libraryFileTools")}
          </summary>
          <p className="pb-3 text-xs text-[var(--text-muted)]">{t("libraryFileToolsHint")}</p>
          <div className="manage-folder-tools pb-3">
            <div className="flex min-w-0 flex-col gap-1.5">
              {currentBrowsePath && (
                <div className="flex items-center gap-2 text-xs">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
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
                      setSelectedPath(entry.path);
                      setSelectedKind(entry.kind);
                    }}
                    onDrill={(entry) => {
                      if (entry.kind === "folder") setCurrentBrowsePath(entry.path);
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
        </details>
      )}
      <ErrorLine message={cardError} />
      <footer className="mt-4 flex justify-end border-t border-[var(--border-hairline)] pt-3">
        <DeleteLibraryButton library={library} onDeleted={onDeleted} />
      </footer>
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
