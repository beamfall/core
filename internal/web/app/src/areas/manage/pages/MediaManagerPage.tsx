import {
  ArrowLeftRight,
  CheckSquare,
  ChevronDown,
  ChevronRight,
  Folder,
  FolderOpen,
  FolderPlus,
  Grid,
  ImagePlus,
  Keyboard,
  List,
  Lock,
  Move,
  Pencil,
  RotateCcw,
  SlidersHorizontal,
  Sparkles,
  Tag,
  Trash2,
  Unlock,
  Upload,
} from "lucide-react";
import {
  type DragEvent,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { useSearchParams } from "react-router";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  ManageSection,
  ManageTable,
  StatusBadge,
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
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { uploadMediaArtwork } from "@/lib/api";
import { isRelativePreviewURL } from "@/lib/artworkCandidate";
import {
  type CullMark,
  type CullMarkScope,
  type CullMarks,
  readCullMarks,
  setCullMark,
} from "@/lib/cullMarks";
import {
  applyFilePlan,
  applyParseFilenames,
  assignTag,
  auditLibraryDiskHygiene,
  type CollisionPolicy,
  createManagedFolder,
  createTag,
  type DiskHygieneAuditInfo,
  editMediaMetadata,
  type FileManagementPolicyInfo,
  type FilePlanPreviewInfo,
  fetchArtworkCandidates,
  fetchFileManagementPolicy,
  fetchFolderMetadata,
  fetchLibraries,
  fetchMediaManagerFolderTree,
  fetchMediaManagerItems,
  fetchMediaMetadata,
  fetchRecentBatches,
  fetchTagAssignments,
  fetchTags,
  type ManagedFolderNodeInfo,
  type MediaManagerFilter,
  type MediaManagerItemInfo,
  pinArtworkCandidate,
  previewFilePlan,
  previewParseFilenames,
  type RecentBatchInfo,
  restoreMedia,
  setFileManagementPolicy,
  setFolderMetadata,
  setMediaFieldLock,
  trashMedia,
  unassignTag,
  undoBatch,
  uploadFolderArtwork,
} from "@/lib/graphql";
import type {
  ArtworkCandidate,
  FileManagementSpec,
  LibraryInfo,
  MediaMetadataInfo,
  TagInfo,
} from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { photoCullServerScope } from "@/lib/photoCullStore";
import { SessionContext } from "@/lib/sessionContext";
import type { StringKey } from "@/strings";
import { DualTruthInspector } from "../components/filemanager/DualTruthInspector";
import { FilePlanDiffModal } from "../components/filemanager/FilePlanDiffModal";
import {
  type ParsePreview,
  TemplateBuilderDrawer,
  type TemplateDrawerTab,
} from "../components/filemanager/TemplateBuilderDrawer";
import { UndoHistoryBar } from "../components/filemanager/UndoHistoryBar";
import { fileKindLabel } from "../lib/fileKinds";
import {
  commitMediaUploads,
  forgetMediaUpload,
  type MediaUploadConflict,
  openMediaUpload,
  sendMediaUpload,
} from "../lib/mediaUpload";
import {
  collectDroppedFiles,
  computeLocalSmartDestination,
  type MediaUploadPlan,
  planMediaUploads,
  type UploadPlacementKind,
  type UploadPlacementMode,
} from "../lib/smartUploadPlanner";
import { separateTagFormats } from "../lib/tagFormats";
import { undoProblems } from "../lib/undoProblems";

type InspectorTarget =
  | { kind: "item"; mediaID: string }
  | { kind: "folder"; libraryID: string; folderPath: string }
  | null;

interface SmartUploadRow {
  clientID: string;
  libraryID: string;
  file: File;
  relativeDir: string;
  destination: string;
  placementKind: UploadPlacementKind;
  conflict: boolean;
  conflictChoice: MediaUploadConflict;
  sent: number;
  status: "queued" | "uploading" | "placed" | "failed";
  error?: string;
}

let uploadClientSeq = 0;

interface FilterTabDef {
  id: MediaManagerFilter;
  labelKey: StringKey;
  storageOnly?: boolean;
}

const CLEANUP_FILTERS: FilterTabDef[] = [
  { id: "all", labelKey: "mediaManagerFilterAll" },
  { id: "unmatched", labelKey: "mediaManagerFilterUnmatched" },
  { id: "missing-artwork", labelKey: "mediaManagerFilterMissingArtwork" },
  { id: "tag-drift", labelKey: "fileWorkTagDrift", storageOnly: true },
  { id: "non-standard-paths", labelKey: "fileWorkNonStandard", storageOnly: true },
  { id: "duplicates", labelKey: "healthDuplicate", storageOnly: true },
  { id: "trash", labelKey: "mediaManagerFilterTrash", storageOnly: true },
];

const ARTWORK_SLOTS: { slot: string; lock: string; label: StringKey }[] = [
  { slot: "poster", lock: "artworkPoster", label: "artworkSlotPoster" },
  { slot: "backdrop", lock: "artworkBackdrop", label: "artworkSlotBackdrop" },
  { slot: "thumb", lock: "artworkThumb", label: "artworkSlotThumb" },
];

const FOLDER_LOCKABLE_FIELDS = ["title", "sortTitle", "summary", "year", "tags", "cover"] as const;

function flattenFolders(node: ManagedFolderNodeInfo | null): ManagedFolderNodeInfo[] {
  if (!node) return [];
  const out: ManagedFolderNodeInfo[] = [];
  if (node.path) out.push(node);
  for (const child of node.children ?? []) {
    out.push(...flattenFolders(child));
  }
  return out;
}

function formatBytes(bytes: number): string {
  if (bytes <= 0) return "—";
  if (bytes >= 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${bytes} B`;
}

function placementLabelKey(kind: UploadPlacementKind): StringKey {
  switch (kind) {
    case "matched":
      return "mediaManagerUploaderPlacementMatched";
    case "title-year":
      return "mediaManagerUploaderPlacementTitleYear";
    case "sequence":
      return "mediaManagerUploaderPlacementSequence";
    default:
      return "mediaManagerUploaderPlacementFolder";
  }
}

const ITEMS_PAGE = 120;
// The most the server returns in one page.
const ITEMS_MAX = 500;
// Tailwind's xl: the width where the folders, list and inspector sit side by side.
const THREE_PANE_QUERY = "(min-width: 80rem)";

function parentPath(path: string) {
  return path.slice(0, Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\")) + 1);
}

function CullBadges({ mark }: { mark?: CullMark }) {
  const t = useT();
  if (!mark) return null;
  return (
    <>
      {mark.flag === "pick" && <StatusBadge state="green">{t("fileWorkPicked")}</StatusBadge>}
      {mark.flag === "reject" && <StatusBadge state="red">{t("fileWorkRejected")}</StatusBadge>}
      {mark.rating > 0 && <StatusBadge state="neutral">{"★".repeat(mark.rating)}</StatusBadge>}
    </>
  );
}

export function MediaManagerPage() {
  const t = useT();
  const session = useContext(SessionContext)?.session;
  const profileID = session?.profileID ?? "";
  const revealed = session?.revealed ?? false;
  const [searchParams] = useSearchParams();
  const initialFilter = ((): MediaManagerFilter => {
    const f = searchParams.get("filter");
    switch (f) {
      case "unmatched":
      case "missing-artwork":
      case "tag-drift":
      case "non-standard-paths":
      case "duplicates":
      case "trash":
        return f;
      default:
        return "all";
    }
  })();
  const initialTool = ((): TemplateDrawerTab | null => {
    const tool = searchParams.get("tool");
    switch (tool) {
      case "tag-to-file":
      case "file-to-tag":
      case "find-replace":
        return tool;
      case "organize":
        return "tag-to-file";
      default:
        return null;
    }
  })();
  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [libraryID, setLibraryID] = useState("");
  const [tree, setTree] = useState<ManagedFolderNodeInfo | null>(null);
  const [expandedFolders, setExpandedFolders] = useState<ReadonlySet<string>>(() => new Set());
  const [selectedFolder, setSelectedFolder] = useState("");
  const [includeSubfolders, setIncludeSubfolders] = useState(true);
  const [filter, setFilter] = useState<MediaManagerFilter>(initialFilter);
  const [search, setSearch] = useState("");
  const [viewMode, setViewMode] = useState<"grid" | "table">("grid");
  const [items, setItems] = useState<MediaManagerItemInfo[]>([]);
  const [totalItems, setTotalItems] = useState(0);
  const [loadingTree, setLoadingTree] = useState(false);
  const [loadingItems, setLoadingItems] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [pickedPaths, setSelectedPaths] = useState<ReadonlySet<string>>(() => new Set());
  // Only files on screen count as selected, so the count, a move and a trash all mean the same files.
  // While a list loads, items still holds the previous one, so nothing is selected.
  const selectedPaths = useMemo(
    () =>
      new Set(
        (loadingItems ? [] : items)
          .map((item) => item.filePath)
          .filter((path) => pickedPaths.has(path)),
      ),
    [items, loadingItems, pickedPaths],
  );
  const [inspector, setInspector] = useState<InspectorTarget>(null);

  // Create/rename folder state
  const [creatingFolderUnder, setCreatingFolderUnder] = useState<string | null>(null);
  const [newFolderName, setNewFolderName] = useState("");
  const [renamingFolderPath, setRenamingFolderPath] = useState<string | null>(null);
  const [renamingFolderValue, setRenamingFolderValue] = useState("");

  // Inline item file rename
  const [renamingItemID, setRenamingItemID] = useState<string | null>(null);
  const [renamingItemValue, setRenamingItemValue] = useState("");

  // Move preview dialog state
  const [moveDialogOpen, setMoveDialogOpen] = useState(false);
  const [moveSourcePaths, setMoveSourcePaths] = useState<string[]>([]);
  const [moveDestLibraryID, setMoveDestLibraryID] = useState("");
  const [moveDestFolder, setMoveDestFolder] = useState("");
  const [moveDestFolders, setMoveDestFolders] = useState<ManagedFolderNodeInfo[]>([]);
  const destinationRequest = useRef(0);
  const [dropTargetFolder, setDropTargetFolder] = useState<string | null>(null);

  // Smart Drop-Zone Uploader state
  const [uploaderOpen, setUploaderOpen] = useState(false);
  const [uploaderDragging, setUploaderDragging] = useState(false);
  const [uploadMode, setUploadMode] = useState<UploadPlacementMode>("auto");
  const [uploadTargetFolder, setUploadTargetFolder] = useState("");
  const [allUploadRows, setUploadRows] = useState<SmartUploadRow[]>([]);
  // Destinations belong to the library the files were dropped on; its queue waits there.
  const uploadRows = useMemo(
    () => allUploadRows.filter((row) => row.libraryID === libraryID),
    [allUploadRows, libraryID],
  );
  const [uploadBusy, setUploadBusy] = useState(false);
  const itemsRequest = useRef(0);
  const [nextOffset, setNextOffset] = useState(0);
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreFailed, setMoreFailed] = useState(false);
  const [itemsFailed, setItemsFailed] = useState(false);

  // ADR-0258 Workbench state: Undo history, disk hygiene, policy, cull mode, drawer, plan modal
  const [recentBatches, setRecentBatches] = useState<RecentBatchInfo[]>([]);
  const [undoingBatchID, setUndoingBatchID] = useState<string | null>(null);
  const [hygieneAudit, setHygieneAudit] = useState<DiskHygieneAuditInfo | null>(null);
  // The audit on screen is from before the last change; another one is running.
  const [auditStale, setAuditStale] = useState(false);
  // Libraries being audited, and whether something changed there since the audit started.
  const audits = useRef(new Map<string, boolean>());
  const [filePolicy, setFilePolicy] = useState<FileManagementPolicyInfo | null>(null);
  const [cullMode, setCullMode] = useState(false);
  const cullScope = useMemo<CullMarkScope>(
    () => ({ server: photoCullServerScope(), profileID, libraryID, revealed }),
    [profileID, libraryID, revealed],
  );
  const [cullMap, setCullMap] = useState<CullMarks>({});
  useLayoutEffect(() => setCullMap(readCullMarks(cullScope)), [cullScope]);
  // Where culling is in the list; it outlives the inspected item, which an action may remove.
  const cullIndex = useRef(0);
  // Bumped when an action may have changed the inspected item's stored values.
  const [inspectorRevision, setInspectorRevision] = useState(0);
  // Run when such an action settles, failed or not: the server may have done it, or part of it,
  // and only the answer was lost.
  const reloadInspector = useCallback(() => setInspectorRevision((n) => n + 1), []);
  const [drawerOpen, setDrawerOpen] = useState(() => initialTool !== null);
  const [drawerTab, setDrawerTab] = useState<TemplateDrawerTab>(() => initialTool ?? "tag-to-file");
  const [parsePreview, setParsePreview] = useState<ParsePreview | null>(null);
  const [planModalOpen, setPlanModalOpen] = useState(false);
  const [activePlan, setActivePlan] = useState<FilePlanPreviewInfo | null>(null);
  const previewRequest = useRef(0);
  const applying = useRef(false);
  const [savingPolicy, setSavingPolicy] = useState(false);
  const policyRequest = useRef(0);
  const [planBusy, setPlanBusy] = useState(false);
  const [lastPlanRequest, setLastPlanRequest] = useState<
    Parameters<typeof previewFilePlan>[0] | null
  >(null);
  const [bulkTagOpen, setBulkTagOpen] = useState(() => searchParams.get("tool") === "tags");
  const [bulkTagInput, setBulkTagInput] = useState("");
  const [bulkTagBusy, setBulkTagBusy] = useState(false);

  const currentLibrary = useMemo(
    () => libraries.find((lib) => lib.id === libraryID) ?? null,
    [libraries, libraryID],
  );
  const fileManagementSpec = currentLibrary?.fileManagementSpec ?? null;
  const supports = (id: string, spec = fileManagementSpec) =>
    spec?.storageBacked === true &&
    Array.isArray(spec.capabilities) &&
    spec.capabilities.includes("manage.files.browse") &&
    spec.capabilities.includes(id);
  const isStorageBacked = supports("manage.files.browse");
  const canRename = supports("manage.files.rename");
  const canOrganize = supports("manage.files.organize");
  const canMove = supports("manage.files.move");
  const canTrash = supports("manage.files.trash");
  const embeddedTags = supports("manage.files.tags.embedded");
  const canWriteSidecars =
    supports("manage.files.sidecars") &&
    !!fileManagementSpec?.tagWriteback?.supported &&
    (embeddedTags || separateTagFormats(fileManagementSpec).length > 0);
  const canWriteTags =
    (embeddedTags || canWriteSidecars) && !!fileManagementSpec?.tagWriteback?.supported;
  const currentPolicy = filePolicy?.libraryID === libraryID ? filePolicy : null;
  const manualWriteback =
    !!currentPolicy?.tagWritebackMode && currentPolicy.tagWritebackMode !== "off";
  const writebackEnabled =
    canWriteTags && manualWriteback && (embeddedTags || currentPolicy.coupleSidecars);

  const selectedItems = useMemo(
    () => items.filter((item) => Boolean(item.filePath && selectedPaths.has(item.filePath))),
    [items, selectedPaths],
  );

  const inspectedItem = useMemo(
    () =>
      inspector?.kind === "item" ? (items.find((it) => it.id === inspector.mediaID) ?? null) : null,
    [inspector, items],
  );

  const visibleFilters = useMemo(
    () => CLEANUP_FILTERS.filter((entry) => isStorageBacked || !entry.storageOnly),
    [isStorageBacked],
  );

  const inspectorRef = useRef<HTMLElement>(null);
  const listRef = useRef<HTMLElement>(null);

  // Below the three-pane width the inspector sits under the whole list, so a
  // pick would change something off screen: bring it into view and move focus.
  function inspect(target: InspectorTarget) {
    setInspector(target);
    if (window.matchMedia?.(THREE_PANE_QUERY).matches !== false) return;
    inspectorRef.current?.scrollIntoView?.({ block: "start" });
    inspectorRef.current?.focus({ preventScroll: true });
  }

  function returnToList() {
    // A save reloads the list, so look the item up now; it may also be gone.
    const id = inspector?.kind === "item" ? inspector.mediaID : "";
    const row = Array.from(
      listRef.current?.querySelectorAll<HTMLElement>("[data-inspect-item]") ?? [],
    ).find((button) => button.dataset.inspectItem === id);
    const target = row ?? listRef.current;
    target?.scrollIntoView?.({ block: row ? "center" : "start" });
    target?.focus({ preventScroll: true });
  }

  const fileInputRef = useRef<HTMLInputElement>(null);
  const folderInputRef = useRef<HTMLInputElement>(null);

  const flatFolders = useMemo(() => flattenFolders(tree), [tree]);

  useEffect(() => {
    let cancelled = false;
    void (async () => {
      try {
        const libs = await fetchLibraries();
        if (cancelled) return;
        setLibraries(libs);
        if (libs.length > 0) {
          setLibraryID((current) => current || libs[0].id);
        }
      } catch {
        if (cancelled) return;
        setLibraries([]);
        setError(t("convertLibrariesUnavailable"));
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [t]);

  // The library on screen: an action may finish after the user has switched to another one.
  const shownLibrary = useRef(libraryID);
  useLayoutEffect(() => {
    shownLibrary.current = libraryID;
  }, [libraryID]);

  const loadTree = useCallback(async (libID: string) => {
    if (!libID || libID !== shownLibrary.current) return;
    setLoadingTree(true);
    try {
      const next = await fetchMediaManagerFolderTree(libID, undefined, 4);
      if (libID !== shownLibrary.current) return;
      setTree(next);
      const firstRoot = next.children?.[0]?.path ?? "";
      setExpandedFolders((prev) => {
        if (prev.size > 0 || !firstRoot) return prev;
        return new Set([firstRoot]);
      });
      setUploadTargetFolder((prev) => prev || firstRoot);
    } catch {
      if (libID === shownLibrary.current) setTree(null);
    } finally {
      if (libID === shownLibrary.current) setLoadingTree(false);
    }
  }, []);

  const loadItems = useCallback(
    async (offset = 0, count = ITEMS_PAGE) => {
      if (!libraryID) return;
      // A slower answer for an earlier folder, filter or search is dropped.
      const request = ++itemsRequest.current;
      if (offset === 0) setLoadingItems(true);
      setLoadingMore(offset > 0);
      setMoreFailed(false);
      setItemsFailed(false);
      const loaded: MediaManagerItemInfo[] = [];
      let next = offset;
      let total = 0;
      const show = () => {
        setItems((prev) => {
          const rows = new Map((offset === 0 ? [] : prev).map((item) => [item.id, item]));
          for (const item of loaded) if (!rows.has(item.id)) rows.set(item.id, item);
          return [...rows.values()];
        });
        setNextOffset(next);
        setTotalItems(total);
      };
      try {
        // The server caps one answer, so a long list takes several requests.
        while (next < offset + count) {
          const res = await fetchMediaManagerItems({
            libraryID,
            folderPath: selectedFolder || undefined,
            includeSubfolders,
            filter,
            search: search.trim() || undefined,
            limit: Math.min(offset + count - next, ITEMS_MAX),
            offset: next,
          });
          if (request !== itemsRequest.current) return;
          loaded.push(...res.items);
          next += res.items.length;
          total = res.total;
          if (res.items.length === 0 || next >= total) break;
        }
        show();
      } catch {
        if (request !== itemsRequest.current) return;
        // A failed later page keeps what is on screen, so it can be asked for again.
        if (loaded.length > 0) {
          show();
          setMoreFailed(true);
        } else if (offset === 0) {
          setItems([]);
          setTotalItems(0);
          setItemsFailed(true);
        } else {
          setMoreFailed(true);
        }
      } finally {
        if (request === itemsRequest.current) {
          setLoadingItems(false);
          setLoadingMore(false);
        }
      }
    },
    [libraryID, selectedFolder, includeSubfolders, filter, search],
  );

  // Reads the whole disk and can take long, so nothing waits for it. One audit runs at a time per
  // library: changes made during it are covered by a single further one.
  const loadAudit = useCallback(async (libID: string, changed: boolean) => {
    const running = audits.current.has(libID);
    if (running && changed) audits.current.set(libID, true);
    if (!libID || libID !== shownLibrary.current) return;
    if (changed) setAuditStale(true);
    if (running) return;
    try {
      do {
        audits.current.set(libID, false);
        const audit = await auditLibraryDiskHygiene(libID).catch(() => null);
        if (libID !== shownLibrary.current) return;
        setHygieneAudit(audit ?? null);
        setAuditStale(audits.current.get(libID) === true);
      } while (audits.current.get(libID));
    } finally {
      audits.current.delete(libID);
    }
  }, []);

  const loadWorkbenchMetadata = useCallback(async (libID: string, storageBacked: boolean) => {
    if (!libID || libID !== shownLibrary.current) return;
    const request = ++policyRequest.current;
    if (!storageBacked) {
      setRecentBatches([]);
      setHygieneAudit(null);
      setFilePolicy(null);
      return;
    }
    const loadBatches = async () => {
      const batches = await fetchRecentBatches(libID, 10).catch(() => []);
      if (libID === shownLibrary.current) setRecentBatches(batches ?? []);
    };
    const loadPolicy = async () => {
      const policy = await fetchFileManagementPolicy(libID).catch(() => null);
      if (libID === shownLibrary.current && request === policyRequest.current)
        setFilePolicy(policy);
    };
    await Promise.all([loadBatches(), loadPolicy()]);
  }, []);

  useEffect(() => {
    if (!libraryID) return;
    ++previewRequest.current;
    ++destinationRequest.current;
    setPlanModalOpen(false);
    setMoveDialogOpen(false);
    setPlanBusy(false);
    setRenamingFolderPath(null);
    setRenamingItemID(null);
    setFilePolicy(null);
    // The previous library's undo buttons and counts must not act on or describe this one.
    setRecentBatches([]);
    setHygieneAudit(null);
    setAuditStale(false);
    setParsePreview(null);
    setCreatingFolderUnder(null);
    setExpandedFolders(new Set());
    setSelectedFolder("");
    setSelectedPaths(new Set());
    setInspector(null);
    setUploadTargetFolder("");
    if (!isStorageBacked) {
      setTree(null);
      setUploaderOpen(false);
      setFilter((prev) =>
        prev === "tag-drift" ||
        prev === "non-standard-paths" ||
        prev === "duplicates" ||
        prev === "trash"
          ? "all"
          : prev,
      );
    } else {
      void loadTree(libraryID);
      void loadAudit(libraryID, false);
    }
    void loadWorkbenchMetadata(libraryID, isStorageBacked);
  }, [libraryID, isStorageBacked, loadTree, loadAudit, loadWorkbenchMetadata]);

  useEffect(() => {
    if (inspector?.kind !== "item") return;
    const index = items.findIndex((item) => item.id === inspector.mediaID);
    if (index >= 0) cullIndex.current = index;
  }, [inspector, items]);

  useEffect(() => {
    // While a list loads, items still holds the previous one, perhaps another library's.
    if (!cullMode || loadingItems || items.length === 0) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable)
      ) {
        return;
      }
      const key = event.key.toLowerCase();
      const current = Math.min(cullIndex.current, items.length - 1);
      if (key === "j" || key === "k") {
        event.preventDefault();
        const next = Math.max(0, Math.min(items.length - 1, current + (key === "j" ? 1 : -1)));
        cullIndex.current = next;
        setInspector({ kind: "item", mediaID: items[next].id });
        return;
      }
      const active = items[current];

      if (key >= "0" && key <= "5") {
        event.preventDefault();
        setCullMap(setCullMark(cullScope, active.id, { rating: Number(key) }));
      } else if (key === "p" || key === "x" || key === "u") {
        event.preventDefault();
        const flag = key === "p" ? "pick" : key === "x" ? "reject" : "unflagged";
        setCullMap(setCullMark(cullScope, active.id, { flag }));
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [cullMode, loadingItems, items, cullScope]);

  useEffect(() => {
    // loadItems changes with the folder, filter or search: a new list starts with nothing selected.
    setSelectedPaths(new Set());
    cullIndex.current = 0;
    void loadItems();
  }, [loadItems]);

  // Run when an action settles, failed or not: the server may have done it, or part of it. It
  // counts for the library the action ran in, even if another one is on screen by then.
  const recheckDisk = () => {
    if (isStorageBacked) void loadAudit(libraryID, true);
  };
  const actionSettled = () => {
    reloadInspector();
    recheckDisk();
  };

  // An action refreshes after the server answers, and the user may have opened another
  // folder by then: reload the list on screen now, not the one the action started from.
  const reload = useRef(async () => {});
  useLayoutEffect(() => {
    reload.current = async () => {
      // Reload everything already shown, so acting on a late item keeps its place.
      await Promise.all([
        isStorageBacked ? loadTree(libraryID) : Promise.resolve(),
        loadItems(0, Math.max(nextOffset, ITEMS_PAGE)),
        loadWorkbenchMetadata(libraryID, isStorageBacked),
      ]);
    };
  });
  const refreshWorkspace = useCallback(() => reload.current(), []);

  const onUndoRecentBatch = async (batchID: string) => {
    if (typeof undoBatch !== "function") return;
    setUndoingBatchID(batchID);
    setError("");
    try {
      const res = await undoBatch(batchID).finally(actionSettled);
      setNotice(t("fileWorkUndone", { kind: fileKindLabel(res.kind, t), count: res.affected }));
      await refreshWorkspace();
      setError(undoProblems(res, t));
    } catch {
      setError(t("fileWorkUndoFailed"));
    } finally {
      setUndoingBatchID(null);
    }
  };

  const savePolicy = async (
    change: Partial<Pick<FileManagementPolicyInfo, "tagWritebackMode" | "coupleSidecars">>,
  ) => {
    if (!currentPolicy || savingPolicy) return;
    ++policyRequest.current;
    setSavingPolicy(true);
    setError("");
    try {
      const saved = await setFileManagementPolicy({ libraryID, ...change });
      if (libraryID === shownLibrary.current) {
        ++policyRequest.current;
        setFilePolicy(saved);
      }
    } catch {
      if (libraryID === shownLibrary.current) setError(t("fileWorkPolicyFailed"));
    } finally {
      setSavingPolicy(false);
    }
  };

  const openFilePlanPreview = async (req: Parameters<typeof previewFilePlan>[0]) => {
    if (
      applying.current ||
      !isStorageBacked ||
      !libraryID ||
      req.libraryID !== shownLibrary.current
    )
      return;
    if (
      (req.kind === "rename" && !canRename) ||
      (req.kind === "organize" && !canOrganize) ||
      (req.kind === "move" && !canMove) ||
      (req.kind === "trash" && !canTrash) ||
      (req.kind === "tag-writeback" && (!writebackEnabled || !req.mediaIDs?.length)) ||
      (req.template && !req.mediaIDs?.length)
    )
      return;
    const request = ++previewRequest.current;
    setPlanBusy(true);
    setError("");
    const withPolicy = {
      ...req,
      collisionPolicy:
        req.kind === "organize" && req.template
          ? (req.collisionPolicy ?? currentPolicy?.defaultCollisionPolicy ?? "fail")
          : ("fail" as const),
    };
    try {
      let plan = await previewFilePlan(withPolicy);
      if (request !== previewRequest.current || libraryID !== shownLibrary.current) return;
      if (!plan.planHash || plan.libraryID !== libraryID || plan.kind !== req.kind)
        throw new Error();
      if (req.kind === "rename" && req.template) {
        // Some servers render templates relative to the library root. Use only
        // the rendered names, then recheck collisions in each original folder.
        const changesFolder = (action: FilePlanPreviewInfo["actions"][number]) =>
          !action.oldPath ||
          !action.newPath ||
          parentPath(action.oldPath) !== parentPath(action.newPath);
        if (plan.actions.some(changesFolder)) {
          const renames = plan.actions.map(({ oldPath, newPath }) => ({
            path: oldPath,
            name: newPath.slice(parentPath(newPath).length),
          }));
          if (renames.some(({ path, name }) => !path || !name)) throw new Error();
          plan = await previewFilePlan({
            libraryID,
            kind: "rename",
            renames,
            collisionPolicy: "fail",
          });
          if (request !== previewRequest.current || libraryID !== shownLibrary.current) return;
          if (
            !plan.planHash ||
            plan.libraryID !== libraryID ||
            plan.kind !== "rename" ||
            plan.actions.some(changesFolder)
          )
            throw new Error();
        }
      }
      if (req.kind === "tag-readback" && !plan.actions.some((a) => a.tagDiffs?.length)) {
        setPlanModalOpen(false);
        setNotice(t("fileWorkNothingToRead"));
        return;
      }
      setLastPlanRequest(withPolicy);
      setActivePlan(plan);
      setPlanModalOpen(true);
    } catch {
      if (request !== previewRequest.current) return;
      setPlanModalOpen(false);
      setError(t("fileWorkPreviewFailed"));
    } finally {
      if (request === previewRequest.current) setPlanBusy(false);
    }
  };

  const onApplyFilePlan = async (opts: {
    planHash: string;
    excludedActionIDs: string[];
    collisionPolicy: CollisionPolicy;
  }) => {
    if (
      applying.current ||
      !isStorageBacked ||
      planBusy ||
      activePlan?.libraryID !== libraryID ||
      activePlan.planHash !== opts.planHash ||
      lastPlanRequest?.collisionPolicy !== opts.collisionPolicy
    )
      return;
    applying.current = true;
    setPlanModalOpen(false);
    setPlanBusy(true);
    setError("");
    try {
      const res = await applyFilePlan({
        libraryID,
        planHash: opts.planHash,
        excludedActionIDs: opts.excludedActionIDs,
        collisionPolicy: opts.collisionPolicy,
      }).finally(actionSettled);
      if (libraryID !== shownLibrary.current) return;
      if (res.appliedCount && activePlan.kind === "rename") {
        const renamed = activePlan.actions.find(
          (a) => a.oldPath === renamingFolderPath && !opts.excludedActionIDs.includes(a.id),
        );
        if (renamed?.newPath) {
          setSelectedFolder((open) => (open === renamed.oldPath ? renamed.newPath : open));
          setRenamingFolderPath((path) => (path === renamed.oldPath ? null : path));
        }
        setRenamingItemID((id) => (id === renamingItemID ? null : id));
      }
      setDrawerOpen(false);
      setSelectedPaths(new Set());
      // The result also counts the rows the plan had already marked as skipped.
      const refused =
        activePlan.kind === "tag-writeback"
          ? res.skippedCount -
            activePlan.actions.filter(
              (a) => a.kind === "skip" && !opts.excludedActionIDs.includes(a.id),
            ).length
          : 0;
      setNotice(
        refused > 0 && res.appliedCount === 0
          ? ""
          : t("fileWorkApplied", {
              kind: fileKindLabel(res.kind, t),
              count: res.appliedCount,
              sidecars: res.sidecarCount,
            }),
      );
      await refreshWorkspace();
      if (refused > 0 && libraryID === shownLibrary.current)
        setError(t("fileWorkTagsRefused", { count: refused }));
    } catch {
      if (libraryID === shownLibrary.current) setError(t("fileWorkApplyFailed"));
    } finally {
      applying.current = false;
      setPlanBusy(false);
    }
  };

  const onBulkAddTag = async () => {
    const trimmed = bulkTagInput.trim();
    if (!trimmed || selectedItems.length === 0) return;
    setBulkTagBusy(true);
    setError("");
    try {
      const existing = (await fetchTags()).find(
        (tag) => tag.name.toLowerCase() === trimmed.toLowerCase(),
      );
      const tag = existing ?? (await createTag(trimmed));
      try {
        for (const item of selectedItems) {
          await assignTag(tag.id, "media", item.id);
        }
      } finally {
        actionSettled();
      }
      setBulkTagInput("");
      setBulkTagOpen(false);
      setNotice(t("fileWorkTagged", { count: selectedItems.length, tag: tag.name }));
      await refreshWorkspace();
    } catch {
      setError(t("itemMetadataSaveFailed"));
    } finally {
      setBulkTagBusy(false);
    }
  };

  const getFilterBadgeCount = (id: MediaManagerFilter): number | undefined => {
    switch (id) {
      case "all":
        return tree?.itemCount;
      case "unmatched":
        return tree?.unmatchedCount;
      case "missing-artwork":
        return tree?.missingArtworkCount;
      case "tag-drift":
        return hygieneAudit?.tagDriftCount;
      case "non-standard-paths":
        return hygieneAudit?.nonStandardPathCount;
      case "duplicates":
        return hygieneAudit?.duplicateCount;
      default:
        return undefined;
    }
  };

  const toggleExpand = (path: string) => {
    setExpandedFolders((prev) => {
      const next = new Set(prev);
      if (next.has(path)) next.delete(path);
      else next.add(path);
      return next;
    });
  };

  const toggleSelectPath = (path: string, checked: boolean) => {
    setSelectedPaths((prev) => {
      const next = new Set(prev);
      if (checked) next.add(path);
      else next.delete(path);
      return next;
    });
  };

  const selectAllItems = () => {
    setSelectedPaths(new Set(items.filter((i) => i.filePath).map((i) => i.filePath)));
  };

  const clearSelection = () => setSelectedPaths(new Set());

  const onCreateFolder = async () => {
    const parent = creatingFolderUnder || flatFolders[0]?.path || "";
    const name = newFolderName.trim();
    if (!libraryID || !parent || !name) return;
    setError("");
    try {
      const created = await createManagedFolder(libraryID, parent, name);
      // Leave a form alone if it was opened for another folder while this one saved.
      setCreatingFolderUnder((under) => (under === creatingFolderUnder ? null : under));
      if (libraryID !== shownLibrary.current) return;
      setExpandedFolders((prev) => new Set(prev).add(parent));
      // Open the new folder only if the user has not moved to another one meanwhile.
      setSelectedFolder((open) => (open === selectedFolder ? created.path : open));
      await loadTree(libraryID);
    } catch {
      setError(t("mediaManagerFolderSaveFailed"));
    }
  };

  const onRenameFolder = () => {
    if (!renamingFolderPath || !renamingFolderValue.trim()) return;
    return openFilePlanPreview({
      libraryID,
      kind: "rename",
      renames: [{ path: renamingFolderPath, name: renamingFolderValue.trim() }],
    });
  };

  const onInlineItemRename = (item: MediaManagerItemInfo) => {
    if (!item.filePath || !renamingItemValue.trim()) return;
    return openFilePlanPreview({
      libraryID,
      kind: "rename",
      renames: [{ path: item.filePath, name: renamingItemValue.trim() }],
    });
  };

  const onTrashSelected = () => {
    if (selectedPaths.size)
      return openFilePlanPreview({ libraryID, kind: "trash", paths: [...selectedPaths] });
  };

  const onTrashSingle = async (item: MediaManagerItemInfo) => {
    if (item.filePath)
      return openFilePlanPreview({ libraryID, kind: "trash", paths: [item.filePath] });
    setError("");
    try {
      await trashMedia(item.id).finally(recheckDisk);
      await refreshWorkspace();
    } catch {
      setError(t("mediaManagerMoveFailed"));
    }
  };

  const onRestoreSingle = async (item: MediaManagerItemInfo) => {
    setError("");
    try {
      await restoreMedia(item.id).finally(recheckDisk);
      await refreshWorkspace();
    } catch {
      setError(t("restoreFailed"));
    }
  };

  const openMovePreview = (paths: string[], initialDestLib: string, initialDestFolder: string) => {
    if (!paths.length || !canMove) return;
    ++destinationRequest.current;
    setMoveSourcePaths(paths);
    setMoveDestLibraryID(initialDestLib);
    setMoveDestFolders(flatFolders);
    setMoveDestFolder(initialDestFolder);
    setMoveDialogOpen(true);
  };

  const updateMoveLibrary = async (nextLibID: string) => {
    const request = ++destinationRequest.current;
    setMoveDestLibraryID(nextLibID);
    setMoveDestFolder("");
    setMoveDestFolders([]);
    try {
      const folders = flattenFolders(await fetchMediaManagerFolderTree(nextLibID, undefined, 4));
      if (request !== destinationRequest.current) return;
      setMoveDestFolders(folders);
      setMoveDestFolder(folders[0]?.path ?? "");
    } catch {
      if (request === destinationRequest.current) setError(t("mediaManagerMoveFailed"));
    }
  };

  // --- Smart Drop-Zone Uploader ---
  const addDroppedFiles = async (dropped: { file: File; relativeDir: string }[]) => {
    if (!libraryID || dropped.length === 0) return;
    setUploaderOpen(true);
    setError("");
    const baseRoot = uploadTargetFolder || flatFolders[0]?.path || "";
    const added: SmartUploadRow[] = dropped.map(({ file, relativeDir }) => {
      const local = computeLocalSmartDestination(baseRoot, file.name, relativeDir, uploadMode);
      return {
        clientID: `up-${++uploadClientSeq}`,
        libraryID,
        file,
        relativeDir,
        destination: local.destination,
        placementKind: local.placementKind,
        conflict: false,
        conflictChoice: "keep",
        sent: 0,
        status: "queued",
      };
    });
    setUploadRows((prev) => [...prev, ...added]);
    try {
      const plans = await planMediaUploads(
        libraryID,
        uploadTargetFolder,
        uploadMode,
        added.map((row) => ({
          clientID: row.clientID,
          fileName: row.file.name,
          relativeDir: row.relativeDir,
        })),
      );
      applyPlansToUploadRows(plans);
    } catch {
      // Keep local hints if server planning fails transiently.
    }
  };

  const applyPlansToUploadRows = (plans: MediaUploadPlan[]) => {
    const byID = new Map(plans.map((p) => [p.clientID, p]));
    setUploadRows((prev) =>
      prev.map((row) => {
        const plan = byID.get(row.clientID);
        if (!plan) return row;
        return {
          ...row,
          destination: plan.destination,
          placementKind: plan.placementKind,
          conflict: plan.conflict,
          conflictChoice: plan.conflict ? "fail" : "keep",
        };
      }),
    );
  };

  const replanQueuedUploads = async (nextTarget: string, nextMode: UploadPlacementMode) => {
    const queued = uploadRows.filter((r) => r.status === "queued");
    if (queued.length === 0 || !libraryID) return;
    try {
      const plans = await planMediaUploads(
        libraryID,
        nextTarget,
        nextMode,
        queued.map((r) => ({
          clientID: r.clientID,
          fileName: r.file.name,
          relativeDir: r.relativeDir,
        })),
      );
      applyPlansToUploadRows(plans);
    } catch {
      // Ignore transient plan failure.
    }
  };

  const onStartUploads = async () => {
    const queued = uploadRows.filter((r) => r.status === "queued" && r.destination);
    if (!libraryID || queued.length === 0) return;
    setUploadBusy(true);
    setError("");
    const commitBatch: {
      row: SmartUploadRow;
      uploadID: string;
    }[] = [];

    for (const row of queued) {
      setUploadRows((prev) =>
        prev.map((r) => (r.clientID === row.clientID ? { ...r, status: "uploading" } : r)),
      );
      try {
        const status = await openMediaUpload(libraryID, row.file, row.relativeDir);
        await sendMediaUpload(row.file, status, (offset) => {
          setUploadRows((prev) =>
            prev.map((r) => (r.clientID === row.clientID ? { ...r, sent: offset } : r)),
          );
        });
        commitBatch.push({ row, uploadID: status.uploadID });
      } catch {
        setUploadRows((prev) =>
          prev.map((r) =>
            r.clientID === row.clientID
              ? { ...r, status: "failed", error: t("mediaUploadFailed", { name: row.file.name }) }
              : r,
          ),
        );
      }
    }

    if (commitBatch.length > 0) {
      try {
        const results = await commitMediaUploads(
          commitBatch.map(({ row, uploadID }) => ({
            uploadID,
            destination: row.destination,
            conflict: row.conflictChoice,
          })),
        ).finally(recheckDisk);
        const resByID = new Map(results.map((r) => [r.uploadID, r]));
        const placedClients = new Set<string>();
        const failedClients = new Map<string, string>();
        for (const { row, uploadID } of commitBatch) {
          const res = resByID.get(uploadID);
          if (res?.path) {
            placedClients.add(row.clientID);
            forgetMediaUpload(libraryID, row.file, row.relativeDir);
          } else {
            failedClients.set(row.clientID, res?.error || t("mediaUploadPlaceFailed"));
          }
        }
        setUploadRows((prev) =>
          prev.map((r) => {
            if (placedClients.has(r.clientID)) return { ...r, status: "placed" };
            const errMsg = failedClients.get(r.clientID);
            if (errMsg) return { ...r, status: "failed", error: errMsg };
            return r;
          }),
        );
        await refreshWorkspace();
      } catch {
        setError(t("mediaUploadPlaceFailed"));
      }
    }
    setUploadBusy(false);
  };

  const onUploaderDrop = (event: DragEvent<HTMLDivElement>) => {
    event.preventDefault();
    setUploaderDragging(false);
    void collectDroppedFiles(event.dataTransfer).then((files) => {
      void addDroppedFiles(files);
    });
  };

  const renderTreeNode = (node: ManagedFolderNodeInfo, depth: number) => {
    const hasChildren = (node.children?.length ?? 0) > 0;
    const isExpanded = expandedFolders.has(node.path);
    const isSelected = selectedFolder === node.path;
    const isDropTarget = dropTargetFolder === node.path;
    const displayName = node.metadata?.title || node.name;

    return (
      <div key={node.path} className="space-y-0.5">
        <div
          data-testid={`folder-node-${node.name}`}
          onDragOver={(event) => {
            event.preventDefault();
            setDropTargetFolder(node.path);
          }}
          onDragLeave={() => {
            if (dropTargetFolder === node.path) setDropTargetFolder(null);
          }}
          onDrop={(event) => {
            event.preventDefault();
            setDropTargetFolder(null);
            const raw = event.dataTransfer.getData("application/x-beamfall-paths");
            if (!raw) return;
            try {
              const paths = JSON.parse(raw) as string[];
              if (Array.isArray(paths) && paths.length > 0) {
                void openMovePreview(paths, libraryID, node.path);
              }
            } catch {
              // Ignore invalid drag payload.
            }
          }}
          className={`group flex items-center gap-1 rounded px-1.5 py-1 text-xs ${
            isDropTarget
              ? "border border-dashed border-primary bg-muted"
              : isSelected
                ? "bg-muted font-semibold text-foreground"
                : "hover:bg-muted/60"
          }`}
          style={{ paddingLeft: `${depth * 12 + 6}px` }}
        >
          {hasChildren ? (
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={`${t(isExpanded ? "mediaManagerCollapseFolder" : "mediaManagerExpandFolder")} ${node.name}`}
              aria-expanded={isExpanded}
              onClick={() => toggleExpand(node.path)}
              className="size-7 shrink-0 p-0.5 text-muted-foreground hover:text-foreground"
            >
              {isExpanded ? (
                <ChevronDown className="h-3.5 w-3.5" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5" />
              )}
            </Button>
          ) : (
            <span className="w-7 shrink-0" />
          )}

          <Button
            type="button"
            variant="ghost"
            onClick={() => {
              setSelectedFolder(node.path);
              setUploadTargetFolder(node.path);
              setInspector({ kind: "folder", libraryID, folderPath: node.path });
            }}
            className="h-auto min-h-[24px] min-w-0 flex-1 justify-start gap-1.5 whitespace-normal px-0 py-0 text-left text-xs font-normal hover:bg-transparent"
          >
            {isSelected ? (
              <FolderOpen className="h-3.5 w-3.5 shrink-0 text-primary" />
            ) : (
              <Folder className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            )}
            <span className="break-words">{displayName}</span>
          </Button>

          <span className="ml-auto flex shrink-0 items-center gap-1">
            {node.unmatchedCount > 0 && (
              <StatusBadge state="amber">{node.unmatchedCount}</StatusBadge>
            )}
            <span className="text-xs tabular-nums text-muted-foreground">{node.itemCount}</span>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              disabled={!canRename}
              aria-label={`${t("mediaManagerRenameFolder")} ${node.name}`}
              onClick={() => {
                setRenamingFolderPath(node.path);
                setRenamingFolderValue(node.name);
              }}
              className="size-7 p-0.5 text-muted-foreground hover:text-foreground pointer-fine:sr-only pointer-fine:group-focus-within:not-sr-only pointer-fine:group-hover:not-sr-only"
            >
              <Pencil className="h-3 w-3" />
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label={`${t("mediaManagerNewFolder")} ${node.name}`}
              onClick={() => {
                setCreatingFolderUnder(node.path);
                setNewFolderName("");
              }}
              className="size-7 p-0.5 text-muted-foreground hover:text-foreground pointer-fine:sr-only pointer-fine:group-focus-within:not-sr-only pointer-fine:group-hover:not-sr-only"
            >
              <FolderPlus className="h-3 w-3" />
            </Button>
          </span>
        </div>

        {renamingFolderPath === node.path && (
          <div
            className="flex items-center gap-1 py-1"
            style={{ paddingLeft: `${depth * 12 + 24}px` }}
          >
            <Input
              value={renamingFolderValue}
              onChange={(e) => setRenamingFolderValue(e.target.value)}
              className="h-7 text-xs"
            />
            <Button type="button" size="sm" variant="outline" onClick={() => void onRenameFolder()}>
              {t("mediaManagerInlineRenameSave")}
            </Button>
          </div>
        )}

        {creatingFolderUnder === node.path && (
          <div
            className="flex items-center gap-1 py-1"
            style={{ paddingLeft: `${depth * 12 + 24}px` }}
          >
            <Input
              value={newFolderName}
              placeholder={t("mediaManagerFolderNamePlaceholder")}
              onChange={(e) => setNewFolderName(e.target.value)}
              className="h-7 text-xs"
            />
            <Button type="button" size="sm" variant="outline" onClick={() => void onCreateFolder()}>
              {t("mediaManagerCreateFolder")}
            </Button>
          </div>
        )}

        {isExpanded && (node.children ?? []).map((child) => renderTreeNode(child, depth + 1))}
      </div>
    );
  };

  // Shared dry-run diff and collision modal. While the drawer is open it nests inside it, so
  // that working in the modal does not count as leaving the drawer.
  const drawerShown = isStorageBacked && drawerOpen;
  const planModal = (
    <FilePlanDiffModal
      open={planModalOpen}
      onOpenChange={(open) => {
        if (!open) {
          ++previewRequest.current;
          setPlanBusy(false);
        }
        setPlanModalOpen(open);
      }}
      plan={activePlan}
      collisionPolicy={lastPlanRequest?.collisionPolicy ?? "fail"}
      onCollisionPolicyChange={
        lastPlanRequest?.kind === "organize" && lastPlanRequest.template
          ? (collisionPolicy) => void openFilePlanPreview({ ...lastPlanRequest, collisionPolicy })
          : undefined
      }
      busy={planBusy}
      onApply={onApplyFilePlan}
    />
  );

  return (
    <div className="space-y-4">
      <ManageSection
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Select value={libraryID} onValueChange={setLibraryID}>
              <SelectTrigger id="mm-library" aria-label={t("library")} className="w-52">
                <SelectValue placeholder={t("library")} />
              </SelectTrigger>
              <SelectContent>
                {libraries.map((lib) => (
                  <SelectItem key={lib.id} value={lib.id}>
                    {lib.title || lib.id}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            {isStorageBacked && (
              <>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={!canRename && !canOrganize}
                  data-testid="open-template-drawer-btn"
                  onClick={() => {
                    setDrawerTab("tag-to-file");
                    setDrawerOpen(true);
                  }}
                >
                  <Sparkles className="mr-1.5 h-3.5 w-3.5" />
                  {t("fileWorkRenameOrganize")}
                </Button>

                <Button
                  type="button"
                  variant={uploaderOpen ? "default" : "outline"}
                  size="sm"
                  onClick={() => setUploaderOpen((v) => !v)}
                >
                  <Upload className="mr-1.5 h-3.5 w-3.5" />
                  {t("mediaManagerUploaderToggle")}
                </Button>
              </>
            )}
          </div>
        }
      >
        <ErrorLine message={error} />
        {notice && (
          <p role="status" className="text-xs text-muted-foreground">
            {notice}
          </p>
        )}

        {currentPolicy && (canWriteTags || canWriteSidecars) && (
          <div className="mb-3 flex flex-wrap gap-4">
            {canWriteTags && (
              <Label>
                <Checkbox
                  disabled={savingPolicy}
                  checked={manualWriteback}
                  onCheckedChange={(checked) =>
                    void savePolicy({ tagWritebackMode: checked ? "manual-only" : "off" })
                  }
                />
                {t(embeddedTags ? "fileWorkAllowManual" : "fileWorkAllowManualSeparate")}
              </Label>
            )}
            {canWriteTags && manualWriteback && (
              <Label>
                <Checkbox
                  disabled={savingPolicy}
                  checked={currentPolicy.tagWritebackMode === "on-edit"}
                  onCheckedChange={(checked) =>
                    void savePolicy({ tagWritebackMode: checked ? "on-edit" : "manual-only" })
                  }
                />
                {t(embeddedTags ? "fileWorkOnEdit" : "fileWorkOnEditSeparate")}
              </Label>
            )}
            {canWriteSidecars && (
              <Label>
                <Checkbox
                  disabled={savingPolicy}
                  checked={currentPolicy.coupleSidecars}
                  onCheckedChange={(checked) =>
                    void savePolicy({ coupleSidecars: checked === true })
                  }
                />
                {t("fileWorkAllowSidecars")}
              </Label>
            )}
          </div>
        )}
        <UndoHistoryBar
          batches={isStorageBacked ? recentBatches : []}
          undoingBatchID={undoingBatchID}
          onUndo={onUndoRecentBatch}
          className="mb-3"
        />

        {!isStorageBacked && (
          <div
            data-testid="non-storage-library-banner"
            className="mb-3 rounded-md border bg-muted/40 px-3 py-2 text-xs text-muted-foreground"
          >
            {t("fileWorkUnavailable")}
          </div>
        )}

        {isStorageBacked && uploaderOpen && (
          <div className="mb-4 space-y-3 rounded-md border p-3" data-testid="smart-uploader-panel">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant={uploadMode === "auto" ? "default" : "outline"}
                  onClick={() => {
                    setUploadMode("auto");
                    void replanQueuedUploads(uploadTargetFolder, "auto");
                  }}
                >
                  {t("mediaManagerUploaderModeAuto")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={uploadMode === "folder" ? "default" : "outline"}
                  onClick={() => {
                    setUploadMode("folder");
                    void replanQueuedUploads(uploadTargetFolder, "folder");
                  }}
                >
                  {t("mediaManagerUploaderModeFolder")}
                </Button>
              </div>
              <div className="flex items-center gap-2">
                <Label htmlFor="mm-upload-target" className="text-xs">
                  {t("mediaManagerUploaderTargetFolder")}
                </Label>
                <Input
                  id="mm-upload-target"
                  value={uploadTargetFolder}
                  onChange={(e) => setUploadTargetFolder(e.target.value)}
                  onBlur={() => void replanQueuedUploads(uploadTargetFolder, uploadMode)}
                  className="h-8 w-64 text-xs"
                />
              </div>
            </div>

            <div
              data-testid="smart-upload-dropzone"
              onDragOver={(e) => {
                e.preventDefault();
                setUploaderDragging(true);
              }}
              onDragLeave={() => setUploaderDragging(false)}
              onDrop={onUploaderDrop}
              className={`flex flex-col items-center gap-2 rounded-md border border-dashed p-5 text-center text-xs text-muted-foreground ${
                uploaderDragging ? "border-primary bg-muted" : ""
              }`}
            >
              <span>{t("mediaManagerUploaderDrop")}</span>
              <div className="flex flex-wrap gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => fileInputRef.current?.click()}
                >
                  {t("mediaManagerUploaderPickFiles")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => folderInputRef.current?.click()}
                >
                  {t("mediaManagerUploaderPickFolder")}
                </Button>
              </div>
              <input
                ref={fileInputRef}
                type="file"
                multiple
                className="hidden"
                onChange={(e) => {
                  const files = Array.from(e.target.files ?? []).map((file) => ({
                    file,
                    relativeDir: "",
                  }));
                  void addDroppedFiles(files);
                  e.target.value = "";
                }}
              />
              <input
                ref={folderInputRef}
                type="file"
                multiple
                webkitdirectory=""
                className="hidden"
                onChange={(e) => {
                  const files = Array.from(e.target.files ?? []).map((file) => {
                    const rel =
                      (file as File & { webkitRelativePath?: string }).webkitRelativePath ?? "";
                    const slash = rel.lastIndexOf("/");
                    return { file, relativeDir: slash > 0 ? rel.slice(0, slash) : "" };
                  });
                  void addDroppedFiles(files);
                  e.target.value = "";
                }}
              />
            </div>

            {uploadRows.length > 0 && (
              <div className="space-y-2">
                <ManageTable>
                  <TableHeader>
                    <TableRow>
                      <TableHead>{t("mediaUploadFile")}</TableHead>
                      <TableHead>{t("mediaManagerUploaderDestPreview")}</TableHead>
                      <TableHead>
                        {t("mediaUploadSent", { percent: "" }).replace("%", "").trim()}
                      </TableHead>
                      <TableHead className="text-right">{t("mediaUploadRemove")}</TableHead>
                    </TableRow>
                  </TableHeader>
                  <TableBody>
                    {uploadRows.map((row) => {
                      const pct =
                        row.file.size > 0
                          ? Math.min(100, Math.round((row.sent / row.file.size) * 100))
                          : 0;
                      return (
                        <TableRow key={row.clientID}>
                          <TableCell className="text-xs">
                            <div className="font-medium">{row.file.name}</div>
                            <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                              <StatusBadge state="neutral">
                                {t(placementLabelKey(row.placementKind))}
                              </StatusBadge>
                              {row.conflict && (
                                <StatusBadge state="amber">{t("mediaUploadConflict")}</StatusBadge>
                              )}
                            </div>
                          </TableCell>
                          <TableCell>
                            <Input
                              aria-label={`${t("mediaManagerUploaderDestPreview")} ${row.file.name}`}
                              value={row.destination}
                              disabled={row.status !== "queued"}
                              onChange={(e) =>
                                setUploadRows((prev) =>
                                  prev.map((r) =>
                                    r.clientID === row.clientID
                                      ? { ...r, destination: e.target.value }
                                      : r,
                                  ),
                                )
                              }
                              className="h-7 text-xs"
                            />
                            {row.conflict && row.status === "queued" && (
                              <Select
                                value={row.conflictChoice}
                                onValueChange={(val) =>
                                  setUploadRows((prev) =>
                                    prev.map((r) =>
                                      r.clientID === row.clientID
                                        ? { ...r, conflictChoice: val as MediaUploadConflict }
                                        : r,
                                    ),
                                  )
                                }
                              >
                                <SelectTrigger className="mt-1 h-7 text-xs">
                                  <SelectValue />
                                </SelectTrigger>
                                <SelectContent>
                                  <SelectItem value="keep">{t("mediaUploadKeep")}</SelectItem>
                                  <SelectItem value="replace">{t("mediaUploadReplace")}</SelectItem>
                                  <SelectItem value="fail">{t("mediaUploadSkip")}</SelectItem>
                                </SelectContent>
                              </Select>
                            )}
                            {row.error && (
                              <p className="mt-1 text-xs text-destructive">{row.error}</p>
                            )}
                          </TableCell>
                          <TableCell className="text-xs tabular-nums">
                            {row.status === "placed" ? (
                              <StatusBadge state="green">{t("mediaUploadPlaced")}</StatusBadge>
                            ) : (
                              <div className="space-y-1">
                                <span>{t("mediaUploadSent", { percent: pct })}</span>
                                <div className="h-1.5 w-24 rounded bg-muted">
                                  <div
                                    className="h-full rounded bg-primary"
                                    style={{ width: `${pct}%` }}
                                  />
                                </div>
                              </div>
                            )}
                          </TableCell>
                          <TableCell className="text-right">
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              disabled={uploadBusy && row.status === "uploading"}
                              onClick={() =>
                                setUploadRows((prev) =>
                                  prev.filter((r) => r.clientID !== row.clientID),
                                )
                              }
                            >
                              {t("mediaUploadRemove")}
                            </Button>
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </ManageTable>

                <div className="flex justify-end gap-2">
                  <Button
                    type="button"
                    size="sm"
                    disabled={
                      uploadBusy || !uploadRows.some((r) => r.status === "queued" && r.destination)
                    }
                    onClick={() => void onStartUploads()}
                  >
                    {uploadBusy ? t("loading") : t("mediaManagerUploaderStart")}
                  </Button>
                </div>
              </div>
            )}
          </div>
        )}

        {/* 3-Pane Workspace (2-Pane when storageBacked === false) */}
        <div
          className={`grid grid-cols-1 gap-4 ${
            isStorageBacked
              ? "xl:grid-cols-[220px_minmax(0,1fr)_300px]"
              : "xl:grid-cols-[minmax(0,1fr)_300px]"
          }`}
        >
          {/* LEFT PANE: Library & Folder Tree (storage-backed only) */}
          {isStorageBacked && (
            <aside
              aria-label={t("mediaManagerTreeHeading")}
              className="space-y-2 rounded-md border p-2.5"
            >
              <div className="flex items-center justify-between gap-2">
                <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                  {t("mediaManagerTreeHeading")}
                </h3>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  disabled={flatFolders.length === 0}
                  onClick={() => {
                    const target = selectedFolder || flatFolders[0]?.path || "";
                    if (target) {
                      setCreatingFolderUnder(target);
                      setNewFolderName("");
                      setExpandedFolders((prev) => new Set(prev).add(target));
                    }
                  }}
                >
                  <FolderPlus className="mr-1 h-3.5 w-3.5" />
                  {t("mediaManagerNewFolder")}
                </Button>
              </div>

              <Button
                type="button"
                variant="ghost"
                onClick={() => {
                  setSelectedFolder("");
                  setInspector(null);
                }}
                className={`h-auto w-full justify-between rounded px-2 py-1 text-left text-xs font-normal ${
                  selectedFolder === "" ? "bg-muted font-semibold" : "hover:bg-muted/60"
                }`}
              >
                <span>{tree?.name || t("libraryFoldersAll")}</span>
                <span className="tabular-nums text-muted-foreground">{tree?.itemCount ?? 0}</span>
              </Button>

              {loadingTree ? (
                <EmptyLine message={t("loading")} />
              ) : (tree?.children ?? []).length === 0 ? (
                <EmptyLine message={t("mediaManagerNoItems")} />
              ) : (
                <div className="space-y-0.5">
                  {(tree?.children ?? []).map((rootNode) => renderTreeNode(rootNode, 0))}
                </div>
              )}
            </aside>
          )}

          {/* CENTER PANE: Multi-select Grid/Table + Cleanup Filters */}
          <section
            ref={listRef}
            tabIndex={-1}
            aria-label={t("mediaManagerTitle")}
            className="min-w-0 scroll-mt-20 space-y-3 rounded-md border p-3"
          >
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1" role="tablist">
                {visibleFilters.map((entry) => {
                  const badgeCount = getFilterBadgeCount(entry.id);
                  return (
                    <Button
                      key={entry.id}
                      type="button"
                      role="tab"
                      aria-selected={filter === entry.id}
                      size="sm"
                      variant={filter === entry.id ? "default" : "outline"}
                      onClick={() => setFilter(entry.id)}
                    >
                      <span>{t(entry.labelKey)}</span>
                      {typeof badgeCount === "number" && badgeCount > 0 && (
                        <span
                          className={`ml-1.5 rounded bg-muted px-1 py-0.5 text-[10px] tabular-nums text-muted-foreground${auditStale && entry.storageOnly ? " opacity-60" : ""}`}
                        >
                          {badgeCount}
                        </span>
                      )}
                    </Button>
                  );
                })}
              </div>

              <div className="flex items-center gap-1.5">
                <Button
                  type="button"
                  size="sm"
                  variant={cullMode ? "default" : "outline"}
                  aria-pressed={cullMode}
                  data-testid="cull-mode-toggle"
                  title={t("fileWorkCullHint")}
                  onClick={() => setCullMode((v) => !v)}
                >
                  <Keyboard className="mr-1 h-3.5 w-3.5" />
                  {t("fileWorkCull")}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={viewMode === "grid" ? "default" : "outline"}
                  aria-label={t("mediaManagerViewGrid")}
                  aria-pressed={viewMode === "grid"}
                  title={t("mediaManagerViewGrid")}
                  onClick={() => setViewMode("grid")}
                >
                  <Grid className="h-3.5 w-3.5" />
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={viewMode === "table" ? "default" : "outline"}
                  aria-label={t("mediaManagerViewTable")}
                  aria-pressed={viewMode === "table"}
                  title={t("mediaManagerViewTable")}
                  onClick={() => setViewMode("table")}
                >
                  <List className="h-3.5 w-3.5" />
                </Button>
              </div>
            </div>

            {isStorageBacked && auditStale && hygieneAudit && (
              <p className="text-xs text-muted-foreground">{t("fileWorkAuditStale")}</p>
            )}

            {cullMode && (
              <div
                data-testid="cull-mode-hint"
                className="flex flex-wrap items-center gap-2 rounded border bg-muted/40 px-2.5 py-1 text-xs text-muted-foreground"
              >
                <strong className="text-foreground">{t("fileWorkCullActive")}</strong>
                <span>{t("fileWorkCullStars")}</span>
                <span>· {t("fileWorkCullPick")}</span>
                <span>· {t("fileWorkCullReject")}</span>
                <span>· {t("fileWorkCullUnflag")}</span>
                <span>· {t("fileWorkCullNext")}</span>
              </div>
            )}

            <div className="flex flex-wrap items-center gap-2">
              <Input
                value={search}
                placeholder={t("mediaManagerSearchPlaceholder")}
                onChange={(e) => setSearch(e.target.value)}
                className="h-8 max-w-xs text-xs"
              />
              <label className="flex items-center gap-1.5 text-xs">
                <Checkbox
                  checked={includeSubfolders}
                  onCheckedChange={(v) => setIncludeSubfolders(Boolean(v))}
                />
                <span>{t("mediaManagerIncludeSubfolders")}</span>
              </label>
              <span role="status" className="ml-auto text-xs tabular-nums text-muted-foreground">
                {t("mediaManagerShown", { shown: items.length, total: totalItems })}
              </span>
            </div>

            <div className="flex flex-wrap items-center gap-2 border-y py-1.5 text-xs">
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={loadingItems}
                onClick={selectAllItems}
              >
                <CheckSquare className="mr-1 h-3.5 w-3.5" />
                {t("mediaManagerSelectAll")}
              </Button>
              {selectedPaths.size > 0 && (
                <div
                  data-testid="multi-select-action-bar"
                  className="flex flex-wrap items-center gap-1.5"
                >
                  <Button type="button" size="sm" variant="ghost" onClick={clearSelection}>
                    {t("mediaManagerClearSelection")}
                  </Button>
                  <StatusBadge state="neutral">
                    {t("mediaManagerSelectedCount", { count: selectedPaths.size })}
                  </StatusBadge>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => {
                      const first = selectedItems[0];
                      if (first) inspect({ kind: "item", mediaID: first.id });
                    }}
                  >
                    <SlidersHorizontal className="mr-1 h-3.5 w-3.5" />
                    {t("fileWorkEditLocks")}
                  </Button>
                  <Button
                    type="button"
                    size="sm"
                    variant={bulkTagOpen ? "default" : "outline"}
                    onClick={() => setBulkTagOpen((v) => !v)}
                  >
                    <Tag className="mr-1 h-3.5 w-3.5" />
                    {t("mediaManagerTagsHeading")}
                  </Button>
                  {isStorageBacked && (
                    <>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={!canRename && !canOrganize}
                        onClick={() => {
                          setDrawerTab("tag-to-file");
                          setDrawerOpen(true);
                        }}
                      >
                        <Sparkles className="mr-1 h-3.5 w-3.5" />
                        {t("fileWorkRenameOrganize")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={!canMove}
                        onClick={() =>
                          void openMovePreview(
                            Array.from(selectedPaths),
                            libraryID,
                            selectedFolder || flatFolders[0]?.path || "",
                          )
                        }
                      >
                        <Move className="mr-1 h-3.5 w-3.5" />
                        {t("mediaManagerMoveSelected")}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={!writebackEnabled}
                        onClick={() =>
                          void openFilePlanPreview({
                            libraryID,
                            kind: "tag-writeback",
                            mediaIDs: selectedItems.map((i) => i.id),
                            tagDirection: "write",
                          })
                        }
                      >
                        <ArrowLeftRight className="mr-1 h-3.5 w-3.5" />
                        {t(embeddedTags ? "fileWorkWriteTags" : "fileWorkWriteTagsSeparate")}
                      </Button>
                    </>
                  )}
                  {canTrash && filter !== "trash" && (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      onClick={() => void onTrashSelected()}
                    >
                      <Trash2 className="mr-1 h-3.5 w-3.5" />
                      {t("mediaManagerTrashSelected")}
                    </Button>
                  )}
                </div>
              )}
            </div>

            {bulkTagOpen && selectedPaths.size > 0 && (
              <div className="flex items-center gap-2 rounded border bg-muted/30 p-2 text-xs">
                <Input
                  value={bulkTagInput}
                  placeholder={t("fileWorkBulkTagPlaceholder")}
                  onChange={(e) => setBulkTagInput(e.target.value)}
                  className="h-7 max-w-xs text-xs"
                />
                <Button
                  type="button"
                  size="sm"
                  disabled={bulkTagBusy || !bulkTagInput.trim()}
                  onClick={() => void onBulkAddTag()}
                >
                  {t("fileWorkBulkTagApply")}
                </Button>
              </div>
            )}

            {loadingItems ? (
              <EmptyLine message={t("loading")} />
            ) : itemsFailed ? (
              <div className="flex flex-wrap items-center gap-2">
                <ErrorLine message={t("mediaManagerItemsFailed")} />
                <Button type="button" size="sm" variant="outline" onClick={() => void loadItems()}>
                  {t("tryAgain")}
                </Button>
              </div>
            ) : items.length === 0 ? (
              <EmptyLine message={t("mediaManagerNoItems")} />
            ) : viewMode === "grid" ? (
              <div className="grid grid-cols-[repeat(auto-fill,minmax(8rem,1fr))] gap-3">
                {items.map((item) => {
                  const checked = Boolean(item.filePath && selectedPaths.has(item.filePath));
                  const inspecting = inspector?.kind === "item" && inspector.mediaID === item.id;
                  return (
                    <div
                      key={item.id}
                      draggable={canMove && Boolean(item.filePath)}
                      onDragStart={(event) => {
                        if (!canMove || !item.filePath) return;
                        const paths =
                          selectedPaths.size > 0 && selectedPaths.has(item.filePath)
                            ? Array.from(selectedPaths)
                            : [item.filePath];
                        event.dataTransfer.setData(
                          "application/x-beamfall-paths",
                          JSON.stringify(paths),
                        );
                      }}
                      className={`flex flex-col gap-1.5 rounded-md border p-2 ${
                        inspecting ? "border-primary bg-muted/40" : ""
                      }`}
                    >
                      <div className="flex items-start justify-between gap-1">
                        {item.filePath && (
                          <Checkbox
                            aria-label={`${t("mediaManagerSelectItem")} ${item.title}`}
                            checked={checked}
                            onCheckedChange={(v) => toggleSelectPath(item.filePath, Boolean(v))}
                          />
                        )}
                        <div className="flex flex-wrap justify-end gap-x-2 gap-y-0.5">
                          <CullBadges mark={cullMap[item.id]} />
                          {item.unmatched && (
                            <StatusBadge state="amber">
                              {t("mediaManagerUnmatchedBadge")}
                            </StatusBadge>
                          )}
                          {item.missingArtwork && (
                            <StatusBadge state="neutral">
                              {t("mediaManagerMissingArtBadge")}
                            </StatusBadge>
                          )}
                        </div>
                      </div>

                      <Button
                        type="button"
                        variant="ghost"
                        data-inspect-item={item.id}
                        onClick={() => inspect({ kind: "item", mediaID: item.id })}
                        className="h-auto w-full flex-col items-stretch justify-start gap-0 whitespace-normal px-0 py-0 text-left font-normal hover:bg-transparent"
                      >
                        <div className="manage-art-tile mb-1.5 flex aspect-[2/3] items-center justify-center rounded bg-muted">
                          {isRelativePreviewURL(item.artworkURL) ? (
                            <img
                              src={item.artworkURL}
                              alt={item.title}
                              className="h-full w-full rounded object-cover"
                            />
                          ) : (
                            <span className="px-2 text-center text-xs text-muted-foreground">
                              {item.mediaClass || item.kind}
                            </span>
                          )}
                        </div>
                        <div className="break-words text-xs font-medium">{item.title}</div>
                        <div className="break-all text-xs text-muted-foreground">
                          {[item.year > 0 ? item.year : null, item.fileName]
                            .filter(Boolean)
                            .join(" · ")}
                        </div>
                      </Button>

                      {renamingItemID === item.id ? (
                        <div className="flex items-center gap-1">
                          <Input
                            value={renamingItemValue}
                            onChange={(e) => setRenamingItemValue(e.target.value)}
                            className="h-7 text-xs"
                          />
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => void onInlineItemRename(item)}
                          >
                            {t("mediaManagerInlineRenameSave")}
                          </Button>
                        </div>
                      ) : (
                        <div className="mt-auto flex items-center justify-between gap-1 pt-1">
                          {canRename && item.filePath && (
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              onClick={() => {
                                setRenamingItemID(item.id);
                                setRenamingItemValue(item.fileName);
                              }}
                            >
                              {t("mediaManagerInlineRename")}
                            </Button>
                          )}
                          {filter === "trash" ? (
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              onClick={() => void onRestoreSingle(item)}
                            >
                              <RotateCcw className="mr-1 h-3 w-3" />
                              {t("mediaManagerRestoreItem")}
                            </Button>
                          ) : (
                            <Button
                              type="button"
                              size="sm"
                              variant="ghost"
                              disabled={!!item.filePath && !canTrash}
                              aria-label={`${t("mediaManagerTrashItem")} ${item.title}`}
                              title={t("mediaManagerTrashItem")}
                              onClick={() => void onTrashSingle(item)}
                            >
                              <Trash2 className="h-3.5 w-3.5" />
                            </Button>
                          )}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            ) : (
              <ManageTable>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-8" />
                    <TableHead>{t("title")}</TableHead>
                    <TableHead>{t("mediaUploadFile")}</TableHead>
                    <TableHead>{t("mediaManagerTagsHeading")}</TableHead>
                    <TableHead className="text-right">{t("mediaManagerActions")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {items.map((item) => {
                    const checked = Boolean(item.filePath && selectedPaths.has(item.filePath));
                    return (
                      <TableRow
                        key={item.id}
                        draggable={canMove && Boolean(item.filePath)}
                        onDragStart={(event) => {
                          if (!canMove || !item.filePath) return;
                          const paths =
                            selectedPaths.size > 0 && selectedPaths.has(item.filePath)
                              ? Array.from(selectedPaths)
                              : [item.filePath];
                          event.dataTransfer.setData(
                            "application/x-beamfall-paths",
                            JSON.stringify(paths),
                          );
                        }}
                      >
                        <TableCell>
                          {item.filePath && (
                            <Checkbox
                              aria-label={`${t("mediaManagerSelectItem")} ${item.title}`}
                              checked={checked}
                              onCheckedChange={(v) => toggleSelectPath(item.filePath, Boolean(v))}
                            />
                          )}
                        </TableCell>
                        <TableCell>
                          <Button
                            type="button"
                            variant="ghost"
                            data-inspect-item={item.id}
                            onClick={() => inspect({ kind: "item", mediaID: item.id })}
                            className="h-auto justify-start whitespace-normal px-0 py-0 text-left font-medium hover:bg-transparent hover:underline"
                          >
                            {item.title}
                            {item.year > 0 ? ` (${item.year})` : ""}
                          </Button>
                          <div className="flex flex-wrap gap-1 pt-0.5">
                            <CullBadges mark={cullMap[item.id]} />
                            {item.unmatched && (
                              <StatusBadge state="amber">
                                {t("mediaManagerUnmatchedBadge")}
                              </StatusBadge>
                            )}
                            {item.missingArtwork && (
                              <StatusBadge state="neutral">
                                {t("mediaManagerMissingArtBadge")}
                              </StatusBadge>
                            )}
                          </div>
                        </TableCell>
                        <TableCell className="text-xs text-muted-foreground">
                          {renamingItemID === item.id ? (
                            <div className="flex items-center gap-1">
                              <Input
                                value={renamingItemValue}
                                onChange={(e) => setRenamingItemValue(e.target.value)}
                                className="h-7 text-xs"
                              />
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                onClick={() => void onInlineItemRename(item)}
                              >
                                {t("mediaManagerInlineRenameSave")}
                              </Button>
                            </div>
                          ) : (
                            <>
                              <div>{item.fileName || "—"}</div>
                              <div>{formatBytes(item.sizeBytes)}</div>
                            </>
                          )}
                        </TableCell>
                        <TableCell className="text-xs">
                          {item.tags.map((tag) => tag.name).join(", ") || "—"}
                        </TableCell>
                        <TableCell className="text-right">
                          <div className="flex justify-end gap-1">
                            {canRename && item.filePath && (
                              <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                onClick={() => {
                                  setRenamingItemID(item.id);
                                  setRenamingItemValue(item.fileName);
                                }}
                              >
                                {t("mediaManagerInlineRename")}
                              </Button>
                            )}
                            {filter === "trash" ? (
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                onClick={() => void onRestoreSingle(item)}
                              >
                                {t("mediaManagerRestoreItem")}
                              </Button>
                            ) : (
                              <Button
                                type="button"
                                size="sm"
                                variant="ghost"
                                disabled={!!item.filePath && !canTrash}
                                aria-label={`${t("mediaManagerTrashItem")} ${item.title}`}
                                title={t("mediaManagerTrashItem")}
                                onClick={() => void onTrashSingle(item)}
                              >
                                <Trash2 className="h-3.5 w-3.5" />
                              </Button>
                            )}
                          </div>
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </ManageTable>
            )}
            {!loadingItems && items.length > 0 && nextOffset < totalItems && (
              <div className="flex flex-col items-center gap-2">
                {moreFailed && <ErrorLine message={t("mediaManagerMoreFailed")} />}
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={loadingMore}
                  onClick={() => void loadItems(nextOffset)}
                >
                  {t(loadingMore ? "loading" : "loadMore")}
                </Button>
              </div>
            )}
          </section>

          {/* RIGHT PANE: Live Inspector for Media Items & Folders */}
          <aside
            ref={inspectorRef}
            tabIndex={-1}
            aria-label={t("mediaManagerInspectorHeading")}
            className="scroll-mt-20 space-y-3 rounded-md border p-3 xl:sticky xl:top-20 xl:max-h-[calc(100dvh-6rem)] xl:self-start xl:overflow-y-auto"
          >
            <div className="flex items-center justify-between gap-2">
              <h3 className="text-xs font-semibold uppercase tracking-wide text-muted-foreground">
                {t("mediaManagerInspectorHeading")}
              </h3>
              {inspector?.kind === "item" && (
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  className="xl:hidden"
                  onClick={returnToList}
                >
                  {t("mediaManagerBackToList")}
                </Button>
              )}
            </div>
            {!inspector ? (
              <EmptyLine message={t("mediaManagerInspectorEmpty")} />
            ) : inspector.kind === "item" ? (
              <MediaItemInspector
                key={inspector.mediaID}
                mediaID={inspector.mediaID}
                revision={inspectorRevision}
                item={inspectedItem}
                storageBacked={isStorageBacked}
                fileManagementSpec={fileManagementSpec}
                writebackMode={writebackEnabled ? "manual-only" : "off"}
                onSyncFromDisk={(field) =>
                  void openFilePlanPreview({
                    libraryID,
                    kind: "tag-readback",
                    mediaIDs: [inspector.mediaID],
                    tagDirection: "read",
                    fields: field ? [field] : undefined,
                  })
                }
                onSyncToDisk={(field) =>
                  void openFilePlanPreview({
                    libraryID,
                    kind: "tag-writeback",
                    mediaIDs: [inspector.mediaID],
                    tagDirection: "write",
                    fields: field ? [field] : undefined,
                  })
                }
                onChanged={() => {
                  recheckDisk();
                  void refreshWorkspace();
                }}
              />
            ) : (
              <FolderInspector
                key={`${inspector.libraryID}:${inspector.folderPath}`}
                libraryID={inspector.libraryID}
                folderPath={inspector.folderPath}
                onChanged={() => void loadTree(inspector.libraryID)}
              />
            )}
          </aside>
        </div>
      </ManageSection>

      {/* Move Preview & Confirmation Modal */}
      <AlertDialog open={moveDialogOpen} onOpenChange={setMoveDialogOpen}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t("mediaManagerMovePreviewTitle")}</AlertDialogTitle>
            <AlertDialogDescription>
              {t("mediaManagerMovePreviewLead", { destination: moveDestFolder || "…" })}
            </AlertDialogDescription>
          </AlertDialogHeader>

          <div className="space-y-3 text-xs">
            <div className="grid gap-1">
              <Label htmlFor="mm-move-dest-lib">{t("mediaManagerMoveDestinationLibrary")}</Label>
              <Select
                value={moveDestLibraryID}
                onValueChange={(libID) => void updateMoveLibrary(libID)}
              >
                <SelectTrigger id="mm-move-dest-lib">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {libraries
                    .filter((lib) => supports("manage.files.move", lib.fileManagementSpec ?? null))
                    .map((lib) => (
                      <SelectItem key={lib.id} value={lib.id}>
                        {lib.title || lib.id}
                      </SelectItem>
                    ))}
                </SelectContent>
              </Select>
            </div>

            <div className="grid gap-1">
              <Label htmlFor="mm-move-dest-folder">{t("mediaManagerMoveDestinationFolder")}</Label>
              <Select value={moveDestFolder} onValueChange={setMoveDestFolder}>
                <SelectTrigger id="mm-move-dest-folder">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {moveDestFolders.map((folder) => (
                    <SelectItem key={folder.path} value={folder.path}>
                      {folder.path}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
            <AlertDialogAction
              disabled={!moveDestFolder || !canMove}
              onClick={() => {
                setMoveDialogOpen(false);
                void openFilePlanPreview({
                  libraryID,
                  kind: "move",
                  paths: moveSourcePaths,
                  destinationLibraryID: moveDestLibraryID,
                  destinationFolder: moveDestFolder,
                });
              }}
            >
              {t("fileWorkPreviewMove")}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Slide-Over Token-Chip Template & Bidirectional Drawer */}
      {isStorageBacked && (
        <TemplateBuilderDrawer
          // Presets, template and mask belong to one library.
          key={libraryID}
          open={drawerOpen}
          onClose={() => setDrawerOpen(false)}
          initialTab={drawerTab}
          selectedItems={selectedItems.length > 0 ? selectedItems : items}
          fileManagementSpec={fileManagementSpec}
          parsePreview={parsePreview}
          busy={planBusy}
          onPreviewOrganize={({ template, organizeSubfolders }) =>
            void openFilePlanPreview({
              libraryID,
              kind: organizeSubfolders ? "organize" : "rename",
              mediaIDs: (selectedItems.length > 0 ? selectedItems : items).map((i) => i.id),
              template,
            })
          }
          onPreviewParse={async (mask) => {
            if (!libraryID || typeof previewParseFilenames !== "function") return;
            const requested = selectedItems.length > 0 ? selectedItems : items;
            try {
              const res = await previewParseFilenames({
                libraryID,
                mediaIDs: requested.map((i) => i.id),
                mask,
              });
              if (libraryID === shownLibrary.current) setParsePreview({ ...res, requested });
            } catch {
              if (libraryID === shownLibrary.current) setError(t("fileWorkParsePreviewFailed"));
            }
          }}
          onApplyParse={async ({ mask, lockOnApply }) => {
            if (!libraryID || typeof applyParseFilenames !== "function") return;
            setPlanBusy(true);
            setError("");
            try {
              const res = await applyParseFilenames({
                libraryID,
                mediaIDs: (selectedItems.length > 0 ? selectedItems : items).map((i) => i.id),
                mask,
                lockOnApply,
              }).finally(actionSettled);
              if (libraryID !== shownLibrary.current) return;
              setDrawerOpen(false);
              setNotice(t("fileWorkParsed", { count: res.updatedCount, locked: res.lockedCount }));
              await refreshWorkspace();
            } catch {
              if (libraryID === shownLibrary.current) setError(t("fileWorkParseFailed"));
            } finally {
              if (libraryID === shownLibrary.current) setPlanBusy(false);
            }
          }}
          onPreviewFindReplace={(renames) =>
            void openFilePlanPreview({
              libraryID,
              kind: "rename",
              renames,
            })
          }
        >
          {drawerShown && planModal}
        </TemplateBuilderDrawer>
      )}

      {!drawerShown && planModal}
    </div>
  );
}

function MediaItemInspector({
  mediaID,
  revision,
  item,
  storageBacked = false,
  fileManagementSpec,
  writebackMode,
  onSyncFromDisk,
  onSyncToDisk,
  onChanged,
}: {
  mediaID: string;
  /** Changes when the stored values may have changed elsewhere, and reloads them. */
  revision: number;
  item?: MediaManagerItemInfo | null;
  storageBacked?: boolean;
  fileManagementSpec?: FileManagementSpec | null;
  writebackMode?: FileManagementPolicyInfo["tagWritebackMode"];
  onSyncFromDisk?: (field?: string) => void;
  onSyncToDisk?: (field?: string) => void;
  onChanged: () => void;
}) {
  const t = useT();
  const [info, setInfo] = useState<MediaMetadataInfo | null>(null);
  const [title, setTitle] = useState("");
  const [sortTitle, setSortTitle] = useState("");
  const [summary, setSummary] = useState("");
  const [year, setYear] = useState("");
  const [tags, setTags] = useState<TagInfo[]>([]);
  const [newTagName, setNewTagName] = useState("");
  const [slotCandidates, setSlotCandidates] = useState<Record<string, ArtworkCandidate[]>>({});
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");

  const [reloading, setReloading] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const loadRequest = useRef(0);
  const stored = useRef<MediaMetadataInfo | null>(null);

  const load = useCallback(async () => {
    const request = ++loadRequest.current;
    // Nothing can be saved until the stored values are in: a save sends every field.
    setReloading(true);
    setLoadFailed(false);
    try {
      const [meta, tagRes] = await Promise.all([
        fetchMediaMetadata(mediaID),
        fetchTagAssignments("media", mediaID).catch(() => ({ tags: [] as TagInfo[] })),
      ]);
      if (request !== loadRequest.current) return;
      // A value that changed in storage replaces the field; an unsaved edit to another one stays.
      const before = stored.current;
      stored.current = meta;
      setInfo(meta);
      if (before?.title !== meta.title) setTitle(meta.title);
      if (before?.sortTitle !== meta.sortTitle) setSortTitle(meta.sortTitle);
      if (before?.summary !== meta.summary) setSummary(meta.summary);
      if (before?.year !== meta.year) setYear(meta.year > 0 ? String(meta.year) : "");
      setTags(tagRes.tags ?? []);
      setReloading(false);
      const artResults = await Promise.all(
        ARTWORK_SLOTS.map(
          async ({ slot }) =>
            [
              slot,
              await fetchArtworkCandidates(mediaID, slot).catch(() => [] as ArtworkCandidate[]),
            ] as const,
        ),
      );
      if (request === loadRequest.current) setSlotCandidates(Object.fromEntries(artResults));
    } catch {
      if (request !== loadRequest.current) return;
      // What is on screen stays, unsaved edits included, but cannot be saved until a reload works.
      setLoadFailed(true);
      setReloading(false);
    }
  }, [mediaID]);

  useEffect(() => {
    void load();
  }, [load, revision]);

  const isLocked = (field: string) =>
    info?.locks.some((l) => l.field === field && l.locked) ?? false;

  const toggleLock = async (field: string) => {
    if (!info) return;
    const next = await setMediaFieldLock(mediaID, field, !isLocked(field));
    setInfo({ ...info, locks: next });
  };

  const onSave = async () => {
    setBusy(true);
    setStatus("");
    setError("");
    try {
      const yr = year.trim() === "" ? 0 : Number(year);
      const saved = await editMediaMetadata(mediaID, {
        title,
        sortTitle,
        summary,
        year: Number.isInteger(yr) && yr >= 0 ? yr : 0,
      });
      stored.current = saved;
      setInfo(saved);
      setStatus(t("itemMetadataSaved"));
      onChanged();
    } catch {
      setError(t("itemMetadataSaveFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onAddTag = async () => {
    const trimmed = newTagName.trim();
    if (!trimmed) return;
    setError("");
    try {
      const existing = (await fetchTags()).find(
        (tag) => tag.name.toLowerCase() === trimmed.toLowerCase(),
      );
      const tag = existing ?? (await createTag(trimmed));
      const next = await assignTag(tag.id, "media", mediaID);
      setTags(next.tags ?? []);
      setNewTagName("");
      onChanged();
    } catch {
      setError(t("itemMetadataSaveFailed"));
    }
  };

  const onRemoveTag = async (tagID: string) => {
    const next = await unassignTag(tagID, "media", mediaID);
    setTags(next.tags ?? []);
    onChanged();
  };

  const onUploadArtworkFile = async (slot: string, file: File) => {
    setError("");
    setBusy(true);
    try {
      await uploadMediaArtwork(mediaID, slot, file);
      await load();
      onChanged();
    } catch {
      setError(t("couldNotPinArtworkCandidate"));
    } finally {
      setBusy(false);
    }
  };

  const onPinCandidate = async (slot: string, lockField: string, candidateID: string) => {
    setError("");
    setBusy(true);
    try {
      await pinArtworkCandidate(mediaID, slot, candidateID);
      await setMediaFieldLock(mediaID, lockField, true).catch(() => {});
      await load();
      onChanged();
    } catch {
      setError(t("couldNotPinArtworkCandidate"));
    } finally {
      setBusy(false);
    }
  };

  const loadError = loadFailed && (
    <ErrorState message="itemMetadataUnavailable" onRetry={() => void load()} />
  );
  if (!info) return loadError || <EmptyLine message={t("loading")} />;

  return (
    <div className="space-y-4 text-xs">
      {loadError}
      <div className="flex items-center justify-between">
        <StatusBadge state="neutral">{t("mediaManagerInspectorItemBadge")}</StatusBadge>
        {status && <span className="text-muted-foreground">{status}</span>}
      </div>
      <ErrorLine message={error} />

      <DualTruthInspector
        values={{ title, sortTitle, year, summary }}
        onChange={(field, value) => {
          if (field === "title") setTitle(value);
          else if (field === "sortTitle") setSortTitle(value);
          else if (field === "year") setYear(value);
          else if (field === "summary") setSummary(value);
        }}
        isLocked={isLocked}
        onToggleLock={toggleLock}
        filePath={item?.filePath}
        diskTags={item?.diskTags}
        sidecars={item?.sidecars}
        storageBacked={storageBacked}
        fileManagementSpec={fileManagementSpec}
        writebackMode={writebackMode}
        busy={busy || reloading || loadFailed}
        onSave={onSave}
        onSyncFromDisk={onSyncFromDisk}
        onSyncToDisk={onSyncToDisk}
      />

      {/* Tags */}
      <div className="space-y-2 border-t pt-3">
        <div className="flex items-center gap-1.5 font-semibold">
          <Tag className="h-3.5 w-3.5" />
          <span>{t("mediaManagerTagsHeading")}</span>
        </div>
        <div className="flex flex-wrap gap-1">
          {tags.length === 0 ? (
            <span className="text-muted-foreground">{t("mediaManagerTagsEmpty")}</span>
          ) : (
            tags.map((tag) => (
              <Button
                key={tag.id}
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void onRemoveTag(tag.id)}
                className="h-auto rounded px-2 py-0.5 text-xs font-normal hover:bg-muted"
              >
                {tag.name} ×
              </Button>
            ))
          )}
        </div>
        <div className="flex gap-1">
          <Input
            value={newTagName}
            placeholder={t("mediaManagerTagAddPlaceholder")}
            onChange={(e) => setNewTagName(e.target.value)}
            className="h-7 text-xs"
          />
          <Button type="button" size="sm" variant="outline" onClick={() => void onAddTag()}>
            {t("mediaManagerTagAdd")}
          </Button>
        </div>
      </div>

      {/* Artwork upload + candidates */}
      <div className="space-y-3 border-t pt-3">
        {ARTWORK_SLOTS.map(({ slot, lock, label }) => {
          const candidates = slotCandidates[slot] ?? [];
          return (
            <div key={slot} className="space-y-1.5">
              <div className="flex items-center justify-between">
                <span className="font-semibold">{t(label)}</span>
                <Button
                  type="button"
                  size="sm"
                  variant="ghost"
                  onClick={() => void toggleLock(lock)}
                >
                  {isLocked(lock) ? <Lock className="h-3 w-3" /> : <Unlock className="h-3 w-3" />}
                </Button>
              </div>
              <label
                onDragOver={(e) => e.preventDefault()}
                onDrop={(e) => {
                  e.preventDefault();
                  const file = e.dataTransfer.files?.[0];
                  if (file) void onUploadArtworkFile(slot, file);
                }}
                className="flex cursor-pointer items-center justify-center gap-1.5 rounded border border-dashed p-2 text-xs text-muted-foreground hover:bg-muted/50"
              >
                <ImagePlus className="h-3.5 w-3.5" />
                <span>{t("mediaManagerDropArtwork")}</span>
                <input
                  type="file"
                  accept="image/jpeg,image/png"
                  className="hidden"
                  onChange={(e) => {
                    const file = e.target.files?.[0];
                    if (file) void onUploadArtworkFile(slot, file);
                    e.target.value = "";
                  }}
                />
              </label>
              {candidates.length > 0 && (
                <div className="grid grid-cols-3 gap-1.5">
                  {candidates.slice(0, 6).map((c) => (
                    <Button
                      key={c.id}
                      type="button"
                      variant="outline"
                      onClick={() => void onPinCandidate(slot, lock, c.id)}
                      className={`h-auto p-0 ${c.applied ? "border-primary" : ""}`}
                    >
                      {isRelativePreviewURL(c.previewURL) ? (
                        <img
                          src={c.previewURL}
                          alt={c.id}
                          className="aspect-[2/3] w-full rounded object-cover"
                        />
                      ) : (
                        <span className="block p-1 text-xs">{c.scraperID || c.id}</span>
                      )}
                    </Button>
                  ))}
                </div>
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

function FolderInspector({
  libraryID,
  folderPath,
  onChanged,
}: {
  libraryID: string;
  folderPath: string;
  onChanged: () => void;
}) {
  const t = useT();
  const [title, setTitle] = useState("");
  const [sortTitle, setSortTitle] = useState("");
  const [summary, setSummary] = useState("");
  const [year, setYear] = useState("");
  const [tagsText, setTagsText] = useState("");
  const [locks, setLocks] = useState<string[]>([]);
  const [coverURL, setCoverURL] = useState("");
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    void (async () => {
      try {
        const meta = await fetchFolderMetadata(libraryID, folderPath);
        setTitle(meta.title);
        setSortTitle(meta.sortTitle);
        setSummary(meta.summary);
        setYear(meta.year > 0 ? String(meta.year) : "");
        setTagsText((meta.tags ?? []).join(", "));
        setLocks(meta.fieldLocks ?? []);
        setCoverURL(meta.coverURL ?? "");
      } catch {
        setError(t("mediaManagerFolderSaveFailed"));
      }
    })();
  }, [libraryID, folderPath, t]);

  const toggleLock = (field: string) => {
    setLocks((prev) => (prev.includes(field) ? prev.filter((f) => f !== field) : [...prev, field]));
  };

  const onSave = async () => {
    setBusy(true);
    setStatus("");
    setError("");
    try {
      const yr = year.trim() === "" ? 0 : Number(year);
      const tags = tagsText
        .split(",")
        .map((s) => s.trim())
        .filter(Boolean);
      const saved = await setFolderMetadata({
        libraryID,
        folderPath,
        title,
        sortTitle,
        summary,
        year: Number.isInteger(yr) && yr >= 0 ? yr : 0,
        tags,
        fieldLocks: locks,
      });
      setCoverURL(saved.coverURL ?? coverURL);
      setStatus(t("mediaManagerFolderSaved"));
      onChanged();
    } catch {
      setError(t("mediaManagerFolderSaveFailed"));
    } finally {
      setBusy(false);
    }
  };

  const onCoverFile = async (file: File) => {
    setBusy(true);
    setError("");
    setStatus("");
    try {
      const res = await uploadFolderArtwork(libraryID, folderPath, file);
      setCoverURL(res.coverURL);
      setStatus(t("mediaManagerFolderCoverUploaded"));
      onChanged();
    } catch {
      setError(t("mediaManagerFolderCoverFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="space-y-3 text-xs">
      <div className="flex items-center justify-between gap-2">
        <StatusBadge state="neutral">{t("mediaManagerInspectorFolderBadge")}</StatusBadge>
        {status && <span className="text-muted-foreground">{status}</span>}
      </div>
      <div className="break-all font-mono text-xs text-muted-foreground">{folderPath}</div>
      <ErrorLine message={error} />

      <div className="space-y-1">
        <Label htmlFor="folder-insp-title">{t("mediaManagerFolderTitle")}</Label>
        <Input id="folder-insp-title" value={title} onChange={(e) => setTitle(e.target.value)} />
      </div>

      <div className="space-y-1">
        <Label htmlFor="folder-insp-sort">{t("mediaManagerFolderSortTitle")}</Label>
        <Input
          id="folder-insp-sort"
          value={sortTitle}
          onChange={(e) => setSortTitle(e.target.value)}
        />
      </div>

      <div className="space-y-1">
        <Label htmlFor="folder-insp-year">{t("mediaManagerFolderYear")}</Label>
        <Input id="folder-insp-year" value={year} onChange={(e) => setYear(e.target.value)} />
      </div>

      <div className="space-y-1">
        <Label htmlFor="folder-insp-summary">{t("mediaManagerFolderOverview")}</Label>
        <Textarea
          id="folder-insp-summary"
          rows={3}
          value={summary}
          onChange={(e) => setSummary(e.target.value)}
        />
      </div>

      <div className="space-y-1">
        <Label htmlFor="folder-insp-tags">{t("mediaManagerFolderTags")}</Label>
        <Input
          id="folder-insp-tags"
          value={tagsText}
          onChange={(e) => setTagsText(e.target.value)}
        />
      </div>

      <div className="space-y-1">
        <span className="font-semibold">{t("mediaManagerFolderLocks")}</span>
        <div className="flex flex-wrap gap-1">
          {FOLDER_LOCKABLE_FIELDS.map((field) => {
            const locked = locks.includes(field);
            return (
              <Button
                key={field}
                type="button"
                size="sm"
                variant={locked ? "default" : "outline"}
                onClick={() => toggleLock(field)}
              >
                {locked ? <Lock className="mr-1 h-3 w-3" /> : <Unlock className="mr-1 h-3 w-3" />}
                {field}
              </Button>
            );
          })}
        </div>
      </div>

      <Button type="button" size="sm" disabled={busy} onClick={() => void onSave()}>
        {t("mediaManagerFolderSave")}
      </Button>

      <div className="space-y-2 border-t pt-3">
        <span className="font-semibold">{t("mediaManagerFolderCoverHeading")}</span>
        {isRelativePreviewURL(coverURL) && (
          <img
            src={coverURL}
            alt={title || folderPath}
            className="aspect-[2/3] w-28 rounded border object-cover"
          />
        )}
        <label
          onDragOver={(e) => e.preventDefault()}
          onDrop={(e) => {
            e.preventDefault();
            const file = e.dataTransfer.files?.[0];
            if (file) void onCoverFile(file);
          }}
          className="flex cursor-pointer items-center justify-center gap-1.5 rounded border border-dashed p-3 text-center text-xs text-muted-foreground hover:bg-muted/50"
        >
          <ImagePlus className="h-3.5 w-3.5" />
          <span>{t("mediaManagerFolderCoverDrop")}</span>
          <input
            type="file"
            accept="image/jpeg,image/png"
            className="hidden"
            onChange={(e) => {
              const file = e.target.files?.[0];
              if (file) void onCoverFile(file);
              e.target.value = "";
            }}
          />
        </label>
      </div>
    </div>
  );
}
