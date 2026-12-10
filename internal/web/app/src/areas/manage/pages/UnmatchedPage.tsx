import { type KeyboardEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { percent, reasonLabel } from "@/components/assign/matchLabels";
import { EmptyLine, ErrorLine, ManageSection } from "@/components/beamfall/workbench";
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
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { getIdentityEpochSignal } from "@/lib/api";
import {
  dismissUnmatched,
  fetchLibraries,
  fetchMediaFiles,
  fetchUnmatchedQueuePages,
  fixMatch,
  runHealthBulkOp,
} from "@/lib/graphql";
import type { LibraryInfo, UnmatchedItemInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { clearViewerCache } from "@/lib/viewerCache";
import {
  type BatchFailure,
  BatchProgressBanner,
  type BatchProgressState,
  type BatchSummaryState,
  type BatchTargetSummary,
  batchSummaryText,
} from "./unmatched/BatchProgressBanner";
import { GroupFixPanel, type PanelSearchState } from "./unmatched/GroupFixPanel";
import {
  candidateLabel,
  countReasons,
  filterByLibrary,
  folderHint,
  groupBestCandidate,
  groupDisplayTitle,
  groupUnmatched,
  isJustUnderThreshold,
  type MatchCandidateTarget,
  matchesReasonFilter,
  matchesSearch,
  type ReasonFilter,
  type SortOrder,
  sortGroups,
  toMatchTarget,
  type UnmatchedGroup,
} from "./unmatched/groups";
import { isEditableTarget, stepGroupIndex, unmatchedListAction } from "./unmatched/keyboard";
import { RecordInbox } from "./unmatched/RecordInbox";

// Unmatched records (ADR-0003 §4, ADR-0037 §2.3, CORE-2910, CORE-4051): records
// the pipeline could not auto-match, grouped so items failing the same way
// against the same guess are fixed together.
const PATH_WORKERS = 4;

interface MatchJob {
  items: readonly UnmatchedItemInfo[];
  candidate: MatchCandidateTarget;
}

/** The one confirmation every bulk write asks before it starts. */
interface PendingConfirm {
  title: string;
  body: string;
  action: string;
  onConfirm: () => void;
}

export function UnmatchedPage() {
  const t = useT();
  const [items, setItems] = useState<UnmatchedItemInfo[]>([]);
  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [libraryID, setLibraryID] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [activeKey, setActiveKey] = useState("");
  const [searchQuery, setSearchQuery] = useState("");
  const [reasonFilter, setReasonFilter] = useState<ReasonFilter>("all");
  const [sortOrder, setSortOrder] = useState<SortOrder>("most-files");
  const [checkedKeys, setCheckedKeys] = useState<Set<string>>(() => new Set());

  const [batchProgress, setBatchProgress] = useState<BatchProgressState | null>(null);
  const [batchSummary, setBatchSummary] = useState<BatchSummaryState | null>(null);
  const [summaryVersion, setSummaryVersion] = useState(0);

  // The first file path of each group's first item, keyed by mediaID: it
  // drives the folder hint and the naming panel.
  const [paths, setPaths] = useState<Record<string, string>>({});
  const pathQueue = useRef<string[]>([]);
  const pathsStarted = useRef(new Set<string>());
  const pathWorkers = useRef(0);
  // False when the queue holds more rows than one load reads.
  const [complete, setComplete] = useState(true);
  // True while a batch writes or its reload is pending.
  const [writing, setWriting] = useState(false);
  const stopRequested = useRef(false);
  const mounted = useRef(true);
  const listRef = useRef<HTMLUListElement>(null);
  const rowButtonRefs = useRef(new Map<string, HTMLButtonElement>());
  // Set when a write's reload finishes, so focus returns to the active row.
  const restoreFocus = useRef(false);
  // The open panel's catalog search, which decides the best candidate of a
  // group the pipeline left without one.
  const [panelSearch, setPanelSearch] = useState<{
    groupKey: string;
    search: PanelSearchState;
  } | null>(null);
  const [confirm, setConfirm] = useState<PendingConfirm | null>(null);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const libraryItems = useMemo(() => filterByLibrary(items, libraryID), [items, libraryID]);
  const libraryGroups = useMemo(() => groupUnmatched(libraryItems), [libraryItems]);
  const searchedGroups = useMemo(
    () => libraryGroups.filter((group) => matchesSearch(group, paths, searchQuery)),
    [libraryGroups, paths, searchQuery],
  );
  const reasonCounts = useMemo(() => countReasons(searchedGroups), [searchedGroups]);
  const filteredGroups = useMemo(() => {
    const byReason = searchedGroups.filter((group) => matchesReasonFilter(group, reasonFilter));
    return sortGroups(byReason, paths, sortOrder);
  }, [searchedGroups, reasonFilter, paths, sortOrder]);

  const active = filteredGroups.find((group) => group.key === activeKey) ?? filteredGroups[0];
  const listedItems = useMemo(
    () => filteredGroups.flatMap((group) => group.items),
    [filteredGroups],
  );
  const selectedLibrary = libraries.find((lib) => lib.id === libraryID);

  // Only the latest load applies its answer: an older one finishing late
  // would put back rows a write has since changed.
  const loads = useRef(0);
  const load = useCallback(async () => {
    const mine = ++loads.current;
    setLoading(true);
    try {
      const [queue, libs] = await Promise.all([fetchUnmatchedQueuePages(), fetchLibraries()]);
      if (mine !== loads.current || !mounted.current) return true;
      setItems(queue.items);
      setComplete(queue.complete);
      setLibraries(libs);
      setLibraryID((current) => (current && libs.some((lib) => lib.id === current) ? current : ""));
      return true;
    } catch {
      if (mine !== loads.current || !mounted.current) return true;
      setError(t("unmatchedUnavailable"));
      return false;
    } finally {
      if (mine === loads.current && mounted.current) setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  // Prune checkedKeys to groups still present in the current library view.
  useEffect(() => {
    const available = new Set(libraryGroups.map((group) => group.key));
    setCheckedKeys((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const key of prev) {
        if (available.has(key)) next.add(key);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [libraryGroups]);

  // Paths are a hint, never a requirement: a group whose file lookup fails
  // still renders and fixes, it just has no folder suggestion. Lookups run a
  // few at a time, the open group first, and each path shows as it arrives.
  const activeMediaID = active?.items[0]?.mediaID;
  useEffect(() => {
    const queue = pathQueue.current;
    const started = pathsStarted.current;
    for (const group of libraryGroups) {
      const id = group.items[0]?.mediaID;
      if (id && !(id in paths) && !started.has(id) && !queue.includes(id)) queue.push(id);
    }
    if (activeMediaID && queue.includes(activeMediaID)) {
      queue.splice(queue.indexOf(activeMediaID), 1);
      queue.unshift(activeMediaID);
    }
    const worker = async () => {
      pathWorkers.current++;
      for (let id = queue.shift(); id; id = queue.shift()) {
        started.add(id);
        let path = "";
        try {
          path = (await fetchMediaFiles(id))[0]?.path ?? "";
        } catch {
          // Leave the path empty: the group renders without a folder hint.
        }
        const found = path;
        const key = id;
        if (mounted.current) {
          setPaths((prev) => (key in prev ? prev : { ...prev, [key]: found }));
        }
      }
      pathWorkers.current--;
    };
    while (pathWorkers.current < PATH_WORKERS && queue.length > 0) void worker();
  }, [libraryGroups, paths, activeMediaID]);

  // After a write the rows on screen are stale. If the reload fails they are
  // dropped, not left actionable, so no second batch runs against them.
  const reloadAfterWrite = async () => {
    if (!(await load())) {
      if (mounted.current) {
        setItems([]);
        setComplete(true);
      }
    }
    if (mounted.current) {
      restoreFocus.current = true;
      setWriting(false);
    }
  };

  const runMatchBatch = async (jobs: readonly MatchJob[]) => {
    const total = jobs.reduce((sum, job) => sum + job.items.length, 0);
    if (total === 0) return;

    const epoch = getIdentityEpochSignal();
    const ended = () => !mounted.current || epoch?.aborted || epoch !== getIdentityEpochSignal();
    stopRequested.current = false;
    setError("");
    setNotice("");
    setBatchSummary(null);
    setWriting(true);
    if (total > 1) {
      setBatchProgress({ kind: "match", done: 0, total, matched: 0, failed: 0 });
    }

    let done = 0;
    let totalMatched = 0;
    let totalFailed = 0;
    const failures: BatchFailure[] = [];
    const targets: BatchTargetSummary[] = [];

    for (const job of jobs) {
      if (ended() || stopRequested.current) break;
      let jobMatched = 0;
      let jobFailed = 0;
      const targetTitle = candidateLabel(job.candidate);

      for (const item of job.items) {
        if (ended() || stopRequested.current) break;
        try {
          await fixMatch(
            {
              mediaID: item.mediaID,
              pluginID: job.candidate.pluginID,
              scraperID: job.candidate.scraperID,
              candidateID: job.candidate.candidateID,
            },
            epoch,
          );
          if (!ended()) clearViewerCache();
          jobMatched++;
          totalMatched++;
        } catch (err) {
          if (ended()) break;
          jobFailed++;
          totalFailed++;
          failures.push({
            mediaID: item.mediaID,
            title: item.title || item.mediaID,
            error: (err instanceof Error && err.message) || t("assignApplyFailed"),
          });
        }
        done++;
        if (total > 1 && mounted.current) {
          setBatchProgress({
            kind: "match",
            done,
            total,
            matched: totalMatched,
            failed: totalFailed,
          });
        }
      }
      if (jobMatched > 0 || jobFailed > 0) {
        targets.push({ title: targetTitle, matched: jobMatched, failed: jobFailed });
      }
    }

    if (!mounted.current) return;
    setBatchProgress(null);
    setBatchSummary({
      kind: "match",
      targets,
      matched: totalMatched,
      failed: totalFailed,
      total,
      failures,
      interrupted: stopRequested.current,
    });
    setSummaryVersion((v) => v + 1);
    setCheckedKeys(new Set());
    await reloadAfterWrite();
  };

  const runHideBatch = async (
    targetItems: readonly UnmatchedItemInfo[],
    options?: { markUnavailableOnError?: boolean },
  ) => {
    const total = targetItems.length;
    if (total === 0) return;

    const epoch = getIdentityEpochSignal();
    const ended = () => !mounted.current || epoch?.aborted || epoch !== getIdentityEpochSignal();
    stopRequested.current = false;
    setError("");
    setNotice("");
    setBatchSummary(null);
    setWriting(true);
    if (total > 1) {
      setBatchProgress({ kind: "hide", done: 0, total, matched: 0, failed: 0 });
    }

    let done = 0;
    let hidden = 0;
    let failed = 0;
    const failures: BatchFailure[] = [];

    for (const item of targetItems) {
      if (ended() || stopRequested.current) break;
      try {
        await dismissUnmatched(item.mediaID);
        hidden++;
      } catch (err) {
        if (ended()) break;
        failed++;
        failures.push({
          mediaID: item.mediaID,
          title: item.title || item.mediaID,
          error: (err instanceof Error && err.message) || t("unmatchedUnavailable"),
        });
      }
      done++;
      if (total > 1 && mounted.current) {
        setBatchProgress({ kind: "hide", done, total, matched: hidden, failed });
      }
    }

    if (!mounted.current) return;
    setBatchProgress(null);
    setBatchSummary({
      kind: "hide",
      targets: [],
      matched: hidden,
      failed,
      total,
      failures,
      interrupted: stopRequested.current,
    });
    setSummaryVersion((v) => v + 1);
    setCheckedKeys(new Set());
    await reloadAfterWrite();
    if (failed > 0 && options?.markUnavailableOnError && mounted.current) {
      setError(t("unmatchedUnavailable"));
    }
  };

  // A rescan changes the queue like any batch, so it holds the same lock and
  // the same reload-or-drop rule.
  const onRescan = async () => {
    if (!libraryID) return;
    setError("");
    setNotice("");
    setWriting(true);
    let message = "";
    try {
      const result = await runHealthBulkOp("rescanUnmatched", libraryID);
      message = `${result.affected} ${t("bulkOpsAffected")}`;
    } catch {
      setError(t("unmatchedUnavailable"));
    }
    await reloadAfterWrite();
    if (message && mounted.current) setNotice(message);
  };

  const toggleGroupChecked = (key: string) => {
    if (writing) return;
    setCheckedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  };

  // A group's best candidate: the pipeline's, or once the open panel's search
  // has settled, its top result. Row, panel, Enter and "Match best" share it.
  const bestCandidateFor = (group: UnmatchedGroup) => {
    const search =
      panelSearch?.groupKey === group.key && panelSearch.search.done ? panelSearch.search : null;
    return groupBestCandidate(group, search);
  };

  const checkedVisibleGroups = useMemo(
    () => filteredGroups.filter((group) => checkedKeys.has(group.key)),
    [filteredGroups, checkedKeys],
  );
  const checkedFilesCount = useMemo(
    () => checkedVisibleGroups.reduce((sum, group) => sum + group.items.length, 0),
    [checkedVisibleGroups],
  );
  const matchJobs: MatchJob[] = checkedVisibleGroups.flatMap((group) => {
    const best = bestCandidateFor(group);
    return best ? [{ items: group.items, candidate: toMatchTarget(group, best) }] : [];
  });
  const matchableFilesCount = matchJobs.reduce((sum, job) => sum + job.items.length, 0);
  const allVisibleChecked =
    filteredGroups.length > 0 && checkedVisibleGroups.length === filteredGroups.length;

  const toggleAllVisibleChecked = () => {
    if (writing) return;
    setCheckedKeys((prev) => {
      const next = new Set(prev);
      for (const group of filteredGroups) {
        if (allVisibleChecked) next.delete(group.key);
        else next.add(group.key);
      }
      return next;
    });
  };

  const confirmMatch = (items: readonly UnmatchedItemInfo[], candidate: MatchCandidateTarget) => {
    const count = items.length;
    setConfirm({
      title: t("unmatchedConfirmMatchTitle", { count }),
      body: t("unmatchedConfirmMatchBody", { count, title: candidateLabel(candidate) }),
      action: count === 1 ? t("unmatchedApplyPin") : t("unmatchedMatchAll", { count }),
      onConfirm: () => void runMatchBatch([{ items, candidate }]),
    });
  };

  const onMatchBestChecked = () => {
    if (matchJobs.length === 0 || writing) return;
    const jobs = matchJobs;
    const count = matchableFilesCount;
    const only = jobs.length === 1 ? jobs[0] : undefined;
    setConfirm({
      title: t("unmatchedConfirmMatchTitle", { count }),
      body: only
        ? t("unmatchedConfirmMatchBody", { count, title: candidateLabel(only.candidate) })
        : t("unmatchedConfirmMatchGroupsBody", { count, groups: jobs.length }),
      action: t("unmatchedBulkMatchBest", { count }),
      onConfirm: () => void runMatchBatch(jobs),
    });
  };

  const onHideChecked = () => {
    if (checkedVisibleGroups.length === 0 || writing) return;
    const targetItems = checkedVisibleGroups.flatMap((group) => group.items);
    const count = targetItems.length;
    setConfirm({
      title: t("unmatchedHideTitle"),
      body: t("unmatchedConfirmHideBody", { count, groups: checkedVisibleGroups.length }),
      action: t("unmatchedHideAll", { count }),
      onConfirm: () => void runHideBatch(targetItems),
    });
  };

  const onListKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    // Keys from a portal (a select menu, a dialog) bubble through React but
    // are not in the list; keys a control already handled are its own.
    const target = event.target instanceof Element ? event.target : null;
    if (event.defaultPrevented || !target || !event.currentTarget.contains(target)) return;
    if (writing || filteredGroups.length === 0 || isEditableTarget(target)) return;
    const action = unmatchedListAction(event.key, event);
    if (!action) return;

    // Enter and x act on the row that holds focus; the active group stands in
    // only when focus is elsewhere in the list.
    const rowKey = target.closest("[data-group-key]")?.getAttribute("data-group-key");
    const targetGroup = rowKey ? filteredGroups.find((group) => group.key === rowKey) : active;
    const currentIndex = targetGroup
      ? filteredGroups.findIndex((group) => group.key === targetGroup.key)
      : 0;

    if (action === "next" || action === "prev") {
      event.preventDefault();
      const nextIndex = stepGroupIndex(currentIndex, action, filteredGroups.length);
      const next = filteredGroups[nextIndex];
      if (!next) return;
      setActiveKey(next.key);
      rowButtonRefs.current.get(next.key)?.focus();
      return;
    }

    if (action === "toggle") {
      if (!targetGroup) return;
      event.preventDefault();
      toggleGroupChecked(targetGroup.key);
      return;
    }

    if (action === "match") {
      if (!targetGroup || !listRef.current?.contains(target)) return;
      const best = bestCandidateFor(targetGroup);
      if (!best) return;
      event.preventDefault();
      setActiveKey(targetGroup.key);
      confirmMatch(targetGroup.items, toMatchTarget(targetGroup, best));
    }
  };

  const activeGroupKey = active?.key ?? "";
  const onSearchChange = useCallback(
    (search: PanelSearchState) => setPanelSearch({ groupKey: activeGroupKey, search }),
    [activeGroupKey],
  );

  // After a write's reload, put focus back on the active row unless the owner
  // has since moved it somewhere outside the list.
  useEffect(() => {
    if (writing || !restoreFocus.current) return;
    restoreFocus.current = false;
    const focused = document.activeElement;
    if (focused && focused !== document.body && !listRef.current?.contains(focused)) return;
    if (activeGroupKey) rowButtonRefs.current.get(activeGroupKey)?.focus();
  }, [writing, activeGroupKey]);

  const activePath = active ? paths[active.items[0]?.mediaID ?? ""] : undefined;

  const reasonChips: { id: ReasonFilter; label: string }[] = [
    { id: "all", label: t("unmatchedFilterAll", { count: reasonCounts.all }) },
    {
      id: "near",
      label:
        reasonCounts.nearThreshold === undefined
          ? t("unmatchedFilterNearAny", { count: reasonCounts.near })
          : t("unmatchedFilterNear", {
              threshold: percent(reasonCounts.nearThreshold),
              count: reasonCounts.near,
            }),
    },
    { id: "none", label: t("unmatchedFilterNone", { count: reasonCounts.none }) },
    { id: "ambiguous", label: t("unmatchedFilterAmbiguous", { count: reasonCounts.ambiguous }) },
  ];

  const sortOptions: { value: SortOrder; label: string }[] = [
    { value: "most-files", label: t("unmatchedSortMostFiles") },
    { value: "closest", label: t("unmatchedSortClosest") },
    { value: "lowest-score", label: t("unmatchedSortLowestScore") },
    { value: "name", label: t("unmatchedSortName") },
  ];

  const librarySelectItems = useMemo(
    () => [
      { value: "", label: t("unmatchedAllLibraries") },
      ...libraries.map((lib) => ({ value: lib.id, label: lib.title })),
    ],
    [libraries, t],
  );

  return (
    <div className="space-y-4">
      <ManageSection
        title={t("unmatchedSummaryCount", {
          files: libraryItems.length,
          groups: libraryGroups.length,
        })}
        actions={
          <div className="flex flex-wrap items-start gap-2">
            <Select value={libraryID} onValueChange={setLibraryID} items={librarySelectItems}>
              <SelectTrigger className="w-44" size="sm" aria-label={t("library")}>
                <SelectValue placeholder={t("unmatchedAllLibraries")} />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="">{t("unmatchedAllLibraries")}</SelectItem>
                {libraries.map((lib) => (
                  <SelectItem key={lib.id} value={lib.id}>
                    {lib.title}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button
              variant="outline"
              size="sm"
              title={t("unmatchedRescanTitle")}
              disabled={!libraryID || writing}
              onClick={() => void onRescan()}
            >
              {selectedLibrary
                ? t("unmatchedRescanLibrary", { library: selectedLibrary.title })
                : t("unmatchedRescan")}
            </Button>
            <div className="grid justify-items-end gap-0.5">
              <AlertDialog>
                <AlertDialogTrigger asChild>
                  <Button variant="ghost" size="sm" disabled={listedItems.length === 0 || writing}>
                    {t("unmatchedClearQueue")}
                  </Button>
                </AlertDialogTrigger>
                <AlertDialogContent>
                  <AlertDialogHeader>
                    <AlertDialogTitle>{t("unmatchedClearQueue")}</AlertDialogTitle>
                    <AlertDialogDescription>
                      {t("unmatchedGroupItems", { count: listedItems.length })}.{" "}
                      {t("unmatchedHideBody")}
                      {!complete && ` (${t("unmatchedTruncated", { count: items.length })})`}
                    </AlertDialogDescription>
                  </AlertDialogHeader>
                  <AlertDialogFooter>
                    <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                    <AlertDialogAction
                      onClick={() =>
                        void runHideBatch(listedItems, { markUnavailableOnError: true })
                      }
                    >
                      {t("unmatchedHideAll", { count: listedItems.length })}
                    </AlertDialogAction>
                  </AlertDialogFooter>
                </AlertDialogContent>
              </AlertDialog>
              <span className="text-xs text-muted-foreground">{t("unmatchedNothingDeleted")}</span>
            </div>
          </div>
        }
      >
        <p role="status" className="sr-only">
          {batchSummary ? batchSummaryText(t, batchSummary) : ""}
        </p>
        <ErrorLine message={error} />
        {notice && (
          <p className="mb-2 text-sm text-muted-foreground" role="status">
            {notice}
          </p>
        )}
        {!complete && (
          <p className="mb-2 text-sm text-muted-foreground" role="status">
            {t("unmatchedTruncated", { count: items.length })}
          </p>
        )}
        {loading && items.length === 0 ? (
          <EmptyLine message={t("loading")} />
        ) : libraryGroups.length === 0 ? (
          <div className="space-y-3">
            <BatchProgressBanner
              key={summaryVersion}
              progress={batchProgress}
              summary={batchSummary}
              onStop={() => {
                stopRequested.current = true;
              }}
            />
            {!error && <EmptyLine message={t("unmatchedEmpty")} />}
          </div>
        ) : (
          <div className="manage-unmatched-main">
            <aside className="manage-unmatched-list" onKeyDown={onListKeyDown}>
              <div className="grid gap-2 border-b border-border p-3">
                <Input
                  type="search"
                  placeholder={t("unmatchedSearchListPlaceholder")}
                  aria-label={t("unmatchedSearchListPlaceholder")}
                  value={searchQuery}
                  onChange={(event) => setSearchQuery(event.target.value)}
                />
                <div className="flex flex-wrap gap-1.5">
                  {reasonChips.map((chip) => {
                    const activeChip = reasonFilter === chip.id;
                    return (
                      <button
                        key={chip.id}
                        type="button"
                        aria-pressed={activeChip}
                        data-active={activeChip}
                        onClick={() => setReasonFilter(chip.id)}
                        className="rounded-full border border-border bg-card px-2.5 py-0.5 text-xs text-foreground transition-colors hover:bg-muted data-[active=true]:border-primary data-[active=true]:bg-muted data-[active=true]:font-semibold"
                      >
                        {chip.label}
                      </button>
                    );
                  })}
                </div>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <label className="flex items-center gap-1.5 text-xs text-muted-foreground">
                    <span>{t("unmatchedSortLabel")}</span>
                    <Select
                      value={sortOrder}
                      onValueChange={(value) => setSortOrder(value as SortOrder)}
                      items={sortOptions}
                    >
                      <SelectTrigger size="sm" className="h-7 w-40 text-xs">
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {sortOptions.map((opt) => (
                          <SelectItem key={opt.value} value={opt.value}>
                            {opt.label}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </label>
                  <span className="manage-unmatched-kbd-hint text-xs text-muted-foreground">
                    <kbd className="manage-unmatched-kbd">j</kbd>{" "}
                    <kbd className="manage-unmatched-kbd">k</kbd> {t("unmatchedKeyMove")} ·{" "}
                    <kbd className="manage-unmatched-kbd">{t("unmatchedKeyEnter")}</kbd>{" "}
                    {t("unmatchedKeyMatch")} · <kbd className="manage-unmatched-kbd">x</kbd>{" "}
                    {t("unmatchedKeySelect")}
                  </span>
                </div>
              </div>

              <div className="flex min-h-11 flex-wrap items-center gap-2 border-b border-border bg-muted/60 px-3 py-2 text-xs">
                <Checkbox
                  className="manage-unmatched-select-all"
                  checked={
                    allVisibleChecked
                      ? true
                      : checkedVisibleGroups.length > 0
                        ? "indeterminate"
                        : false
                  }
                  disabled={filteredGroups.length === 0}
                  aria-disabled={writing || undefined}
                  aria-label={t("unmatchedSelectAllGroups")}
                  onCheckedChange={toggleAllVisibleChecked}
                />
                {checkedVisibleGroups.length === 0 && (
                  <span aria-hidden="true" className="text-muted-foreground">
                    {t("unmatchedSelectAllGroups")}
                  </span>
                )}
                {checkedVisibleGroups.length > 0 && (
                  <>
                    <span className="font-semibold text-foreground">
                      {t("unmatchedBulkCount", {
                        groups: checkedVisibleGroups.length,
                        files: checkedFilesCount,
                      })}
                    </span>
                    <span className="flex-1" />
                    <Button
                      size="sm"
                      disabled={matchableFilesCount === 0 || writing}
                      onClick={onMatchBestChecked}
                    >
                      {t("unmatchedBulkMatchBest", { count: matchableFilesCount })}
                    </Button>
                    <Button size="sm" variant="outline" disabled={writing} onClick={onHideChecked}>
                      {t("unmatchedHide")}
                    </Button>
                  </>
                )}
              </div>

              {filteredGroups.length === 0 ? (
                <div className="p-3">
                  <EmptyLine message={t("unmatchedNoFilteredMatches")} />
                </div>
              ) : (
                <ul ref={listRef} className="manage-unmatched-rows">
                  {filteredGroups.map((group) => {
                    const path = paths[group.items[0]?.mediaID ?? ""];
                    const hint = folderHint(path);
                    const title = groupDisplayTitle(group, hint);
                    const isActive = active?.key === group.key;
                    const isChecked = checkedKeys.has(group.key);
                    const best = bestCandidateFor(group);
                    const mutedLine = best
                      ? t("unmatchedRowBest", { title: best.title })
                      : reasonLabel(t, group.reason);
                    const badgeText =
                      group.reason === "no-candidates"
                        ? t("unmatchedBadgeNone")
                        : group.reason === "unscored"
                          ? t("unmatchedCandidateUnscored")
                          : percent(group.confidence);
                    const badgeTone =
                      group.reason === "no-candidates"
                        ? "danger"
                        : isJustUnderThreshold(group)
                          ? "warning"
                          : "neutral";

                    return (
                      <li
                        key={group.key}
                        className="manage-unmatched-row"
                        data-active={isActive}
                        data-group-key={group.key}
                      >
                        <Checkbox
                          className="mt-1"
                          checked={isChecked}
                          aria-disabled={writing || undefined}
                          aria-label={t("unmatchedSelectGroup", { name: title })}
                          onCheckedChange={() => toggleGroupChecked(group.key)}
                          onKeyDown={(event) => {
                            // Enter on a checkbox toggles it and never matches the group.
                            if (
                              event.key !== "Enter" ||
                              unmatchedListAction("Enter", event) === null
                            )
                              return;
                            event.preventDefault();
                            toggleGroupChecked(group.key);
                          }}
                        />
                        <button
                          ref={(node) => {
                            if (node) rowButtonRefs.current.set(group.key, node);
                            else rowButtonRefs.current.delete(group.key);
                          }}
                          type="button"
                          className="flex w-full min-w-0 items-start justify-between gap-2 text-left"
                          data-active={isActive}
                          aria-current={isActive ? "true" : undefined}
                          aria-disabled={writing || undefined}
                          onFocus={() => {
                            if (!writing) setActiveKey(group.key);
                          }}
                          onClick={() => {
                            if (!writing) setActiveKey(group.key);
                          }}
                        >
                          <span className="min-w-0 flex-1">
                            <span className="block break-words font-medium text-foreground">
                              {title}
                            </span>
                            {mutedLine && (
                              <span className="block truncate text-xs text-muted-foreground">
                                {mutedLine}
                              </span>
                            )}
                          </span>
                          <span className="grid shrink-0 justify-items-end gap-0.5 text-right">
                            <span
                              className="text-xs font-medium text-foreground"
                              aria-label={t("unmatchedGroupItems", { count: group.items.length })}
                            >
                              {group.items.length}
                            </span>
                            <Badge
                              variant="outline"
                              data-tone={badgeTone}
                              className="manage-unmatched-badge px-1.5 py-0 text-[11px]"
                            >
                              {badgeText}
                            </Badge>
                          </span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              )}
            </aside>

            <div className="manage-unmatched-panel space-y-4">
              <BatchProgressBanner
                key={summaryVersion}
                progress={batchProgress}
                summary={batchSummary}
                onStop={() => {
                  stopRequested.current = true;
                }}
              />

              {/* The panel waits for its folder path so it opens already searched
                  with the folder's title and year, not a guess it then replaces. */}
              {active && activePath === undefined && <EmptyLine message={t("loading")} />}
              {active && activePath !== undefined && (
                <GroupFixPanel
                  key={active.key}
                  group={active}
                  hint={folderHint(activePath)}
                  path={activePath}
                  locked={writing}
                  onMatchItems={(targetItems, candidate) => {
                    if (writing) return;
                    if (targetItems.length > 1) confirmMatch(targetItems, candidate);
                    else void runMatchBatch([{ items: targetItems, candidate }]);
                  }}
                  onHideItems={(targetItems) => {
                    if (!writing) void runHideBatch(targetItems);
                  }}
                  onSearchChange={onSearchChange}
                  onError={setError}
                />
              )}
            </div>
          </div>
        )}
      </ManageSection>
      <AlertDialog
        open={confirm !== null}
        onOpenChange={(open) => {
          if (!open) setConfirm(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{confirm?.title}</AlertDialogTitle>
            <AlertDialogDescription>{confirm?.body}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
            <AlertDialogAction
              onClick={() => {
                if (!writing) confirm?.onConfirm();
              }}
            >
              {confirm?.action}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
      <RecordInbox libraryID={libraryID || libraries[0]?.id || ""} libraries={libraries} />
    </div>
  );
}
