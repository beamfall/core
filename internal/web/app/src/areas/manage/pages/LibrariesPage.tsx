import { ChevronDown, Folder, Plus, Settings2 } from "lucide-react";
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
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Tree } from "@/components/ui/tree";
import { isBeamfallAppStoreHost } from "@/lib/beamfallHost";
import { displayString } from "@/lib/display";
import {
  createLibrary,
  createManagedFolder,
  deleteManagedPath,
  fetchFolderTree,
  fetchLibraries,
  fetchLibraryTypes,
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
  LibraryTypeInfo,
  ManagedTrashInfo,
  PluginSummary,
} from "@/lib/graphql/types";
import { useDisplayLocale, useT } from "@/lib/i18n";
import { libraryIcon } from "@/lib/libraryIcons";
import { isRemoteType, type libraryControls, libraryRows, pluginIcon } from "@/lib/libraryTypes";
import { requestManifestRefresh } from "@/lib/manifestRefresh";
import { SourceHealthNote } from "./SourceHealthNote";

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

// Typed creation uses the Console wizard so each plugin supplies its setup fields.
export function LibrariesPage({
  renameEnabled,
  sourcesOnly = false,
}: {
  renameEnabled: boolean;
  sourcesOnly?: boolean;
}) {
  const t = useT();
  const displayLocale = useDisplayLocale();
  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [plugins, setPlugins] = useState<PluginSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  const [creating, setCreating] = useState(false);
  const [createOpen, setCreateOpen] = useState(false);
  const [createError, setCreateError] = useState("");
  const [newTitle, setNewTitle] = useState("");
  const [typesFailed, setTypesFailed] = useState(false);
  const [types, setTypes] = useState<LibraryTypeInfo[]>([]);

  // Keep only saves made while the newest list request is in flight.
  const pendingRoots = useRef<Map<string, string[]> | null>(null);

  const load = useCallback(async () => {
    const confirmed = new Map<string, string[]>();
    pendingRoots.current = confirmed;
    setLoadFailed(false);
    setError("");
    setLoading(true);
    try {
      const [libs, plugs, declared] = await Promise.all([
        fetchLibraries(),
        fetchPlugins(),
        fetchLibraryTypes().catch(() => null),
      ]);
      if (pendingRoots.current !== confirmed) return;
      // A failed setup catalog must not strand existing libraries or offer
      // untyped creation. Keep any last successful declarations until retry.
      setTypesFailed(declared === null);
      if (declared) setTypes(declared);
      // The snapshot may predate a save confirmed while this load was pending.
      setLibraries(
        libs.map((lib) => {
          const roots = confirmed.get(lib.id);
          return roots ? { ...lib, roots } : lib;
        }),
      );
      setPlugins(plugs);
    } catch (err) {
      if (pendingRoots.current === confirmed) setLoadFailed(true);
    } finally {
      if (pendingRoots.current === confirmed) {
        pendingRoots.current = null;
        setLoading(false);
      }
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
    pendingRoots.current?.set(libraryID, roots);
    setLibraries((prev) => prev.map((l) => (l.id === libraryID ? { ...l, roots } : l)));
  }, []);

  const onCreate = async () => {
    const title = newTitle.trim();
    if (!title || creating) return;
    setCreating(true);
    setCreateError("");
    try {
      await createLibrary(title, null);
      requestManifestRefresh();
      setNewTitle("");
      setCreateOpen(false);
      await load();
    } catch (err) {
      setCreateError(err instanceof Error ? err.message : t("couldNotCreateLibrary"));
    } finally {
      setCreating(false);
    }
  };

  const { rows, scannable } = libraryRows(
    libraries,
    typesFailed && !types.length ? null : types,
    plugins,
    sourcesOnly,
  );
  const renderRow = ({ library, controls, plugin }: (typeof rows)[number]) => (
    <LibraryRow
      key={library.id}
      library={library}
      controls={controls}
      pluginLabel={displayString(plugin?.displayName, displayLocale)}
      renameEnabled={renameEnabled}
      onTogglePreview={onTogglePreview}
      onRootsSaved={onRootsSaved}
      onDeleted={() => void load()}
    />
  );
  const listStyle =
    "divide-y divide-[var(--border-hairline)] border-y border-[var(--border-hairline)]";

  return (
    <ManageSection>
      <div className="flex flex-wrap items-center gap-2 pb-3">
        {typesFailed ? (
          <ErrorState message="libraryTypesFailed" onRetry={() => void load()} />
        ) : sourcesOnly || types.length > 0 ? (
          types.some((type) => isRemoteType(type) === sourcesOnly) && (
            <Button asChild size="sm">
              <Link
                to={sourcesOnly ? "/console/sources#add-source" : "/console/libraries#add-library"}
              >
                <Plus aria-hidden />
                {t(sourcesOnly ? "addLibrarySource" : "createLibrary")}
              </Link>
            </Button>
          )
        ) : (
          <Dialog
            open={createOpen}
            onOpenChange={(open) => {
              if (!creating) {
                setCreateOpen(open);
                setCreateError("");
              }
            }}
          >
            <DialogTrigger asChild>
              <Button type="button" size="sm" disabled={loading || loadFailed}>
                <Plus aria-hidden />
                {t("createLibrary")}
              </Button>
            </DialogTrigger>
            <DialogContent showCloseButton={!creating}>
              <DialogHeader>
                <DialogTitle>{t("createLibrary")}</DialogTitle>
              </DialogHeader>
              <form
                className="grid min-w-0 gap-4"
                onSubmit={(event) => {
                  event.preventDefault();
                  void onCreate();
                }}
              >
                <ManageField id="library-title" label={t("title")}>
                  <Input
                    id="library-title"
                    value={newTitle}
                    disabled={creating}
                    autoComplete="off"
                    spellCheck={false}
                    onChange={(e) => setNewTitle(e.target.value)}
                  />
                </ManageField>
                <ErrorLine message={createError} />
                <DialogFooter>
                  <DialogClose
                    disabled={creating}
                    render={<Button type="button" variant="outline" />}
                  >
                    {t("cancel")}
                  </DialogClose>
                  <Button type="submit" disabled={creating || !newTitle.trim()}>
                    {creating ? t("createLibraryBusy") : t("createLibrary")}
                  </Button>
                </DialogFooter>
              </form>
            </DialogContent>
          </Dialog>
        )}
        {!sourcesOnly && scannable.length > 0 && <RescanAllButton libraries={scannable} />}
        {!sourcesOnly && (
          <Link
            to="/console/libraries"
            className="inline-flex min-h-8 items-center gap-2 sm:ms-auto text-dense text-[var(--text-secondary)] hover:underline"
          >
            <Settings2 className="size-4 shrink-0" aria-hidden />
            {t("manageLibConsoleLink")}
          </Link>
        )}
      </div>
      <ErrorLine message={error} />
      <div data-setting="manage.libraries.list">
        {loading && !libraries.length ? (
          <Skeleton aria-hidden="true" data-library-skeleton className="my-3 h-48 rounded-xl" />
        ) : loadFailed ? (
          <ErrorState message="convertLibrariesUnavailable" onRetry={() => void load()} />
        ) : rows.length ? (
          <div className={listStyle}>{rows.map(renderRow)}</div>
        ) : (
          <EmptyLine message={t(sourcesOnly ? "manageSourcesEmpty" : "manageFilesEmpty")} />
        )}
      </div>
      {!sourcesOnly && (
        <p className="pt-3 text-xs text-muted-foreground">{t("manageLibConsoleNote")}</p>
      )}
    </ManageSection>
  );
}

function LibraryRow({
  library,
  controls,
  pluginLabel,
  renameEnabled,
  onTogglePreview,
  onRootsSaved,
  onDeleted,
}: {
  library: LibraryInfo;
  controls: ReturnType<typeof libraryControls>;
  pluginLabel: string;
  renameEnabled: boolean;
  onTogglePreview: (lib: LibraryInfo, enabled: boolean) => Promise<void>;
  onRootsSaved: (libraryID: string, roots: string[]) => void;
  onDeleted: () => void;
}) {
  const t = useT();
  const savedRootsKey = controls.folders ? (library.roots ?? []).join("\n") : "";
  const [expanded, setExpanded] = useState(controls.required && !savedRootsKey);
  const [filesOpen, setFilesOpen] = useState(false);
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
  const treeRequest = useRef(0);
  const selectedPathRef = useRef(selectedPath);
  selectedPathRef.current = selectedPath;
  const rescanPhase = useRescanState(library.id).phase;
  const scanBusy = rescanPhase === "starting" || rescanPhase === "scanning";

  useEffect(() => {
    setRootsText(savedRootsKey);
    // A saved root change invalidates disk targets even while the tools are folded.
    setTree(null);
    setSelectedPath("");
    setCurrentBrowsePath(undefined);
    if (!savedRootsKey) setFilesOpen(false);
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
    if (!expanded || !filesOpen) return;
    void loadTree();
    return () => {
      // The next opening or browse path owns its own response.
      treeRequest.current++;
    };
  }, [expanded, filesOpen, loadTree]);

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

  const savedRoots = controls.folders ? (library.roots ?? []) : [];
  const atLimit = controls.max > 0 && rootsList.length >= controls.max;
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
      {atLimit ? (
        <Button type="button" size="sm" disabled={busy || !rootsDirty} onClick={onSaveRoots}>
          {t("save")}
        </Button>
      ) : (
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
      )}
    </div>
  );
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
            aria-label={library.title}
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
                {controls.live
                  ? t(isBeamfallAppStoreHost() ? "liveSourceHeading" : "liveSourcePlaylist")
                  : !controls.scan
                    ? pluginLabel || t("librarySourceAndOptions")
                    : savedRoots.length === 1
                      ? savedRoots[0]
                      : t("libraryFolderCount", { count: savedRoots.length })}
              </span>
            </span>
          </Button>
        </h3>
        <div className="flex max-w-full flex-wrap items-center gap-x-5 gap-y-2 py-1 max-sm:w-full max-sm:justify-between">
          {controls.live && !isBeamfallAppStoreHost() && (
            <Button asChild size="sm" variant="outline">
              <Link to={`/console/sources#source-${library.id}`}>
                <Settings2 aria-hidden />
                {t("liveSourceHeading")}
              </Link>
            </Button>
          )}
          {controls.clips && (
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
          {controls.scan && (
            <RescanButton variant="outline" libraryID={library.id} roots={savedRoots} />
          )}
        </div>
      </header>
      <div className="space-y-1 empty:hidden sm:ms-16">
        {controls.scan && <RescanStatus libraryID={library.id} hasRoots={savedRoots.length > 0} />}
        <SourceHealthNote sourceHealth={library.sourceHealth} />
        {rootsDirty && (
          <p className="text-xs text-[var(--accent-fg)]" role="status">
            {t("manageUnsavedChanges")}
          </p>
        )}
        <ErrorLine message={cardError} />
      </div>
      <div
        id={panelID}
        hidden={!expanded}
        className="my-2 min-w-0 rounded-lg bg-[var(--bg-surface)] p-3 sm:p-4"
      >
        {controls.folders && rootsEditor}
        {savedRoots.length > 0 && (
          // Creating, renaming, moving and deleting change files on disk, not
          // the Library's setup, so they sit closed under their own name.
          <details
            className="group mt-3 border-t border-[var(--border-hairline)]"
            onToggle={(event) => setFilesOpen(event.currentTarget.open)}
          >
            <summary className="cursor-pointer py-2.5 text-dense font-semibold">
              {t("libraryFileTools")}
            </summary>
            <p className="pb-3 text-xs text-[var(--text-muted)]">{t("libraryFileToolsHint")}</p>
            <div className="manage-folder-tools pb-3">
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
          </details>
        )}
        <footer className="flex justify-end not-first:mt-2 not-first:border-t not-first:border-[var(--border-hairline)] not-first:pt-3">
          <DeleteLibraryButton library={library} onDeleted={onDeleted} />
        </footer>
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
