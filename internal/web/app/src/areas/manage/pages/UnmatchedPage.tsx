import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { EmptyLine, ErrorLine, ErrorState, ManageSection } from "@/components/beamfall/workbench";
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
import type { StringKey } from "@/strings";
import { GroupFixPanel } from "./unmatched/GroupFixPanel";
import { folderHint, groupUnmatched, type UnmatchedGroup } from "./unmatched/groups";
import {
  type GroupSort,
  groupName,
  listGroups,
  oneClick,
  type ReasonFilter,
} from "./unmatched/listControls";
import { RecordInbox } from "./unmatched/RecordInbox";
import { groupProblem } from "./unmatched/reasons";

// Unmatched records (ADR-0003 §4, ADR-0037 §2.3, CORE-2910): records the
// pipeline could not auto-match, grouped so that items failing the same way
// against the same guess are fixed together. Each group says in plain words
// what went wrong and opens on candidates already searched with its folder's
// title and year.
const PATH_WORKERS = 4;
// Writes a page batch runs at once (CORE-4051).
const BATCH_WORKERS = 4;
const REASON_FILTERS: { value: ReasonFilter; label: StringKey }[] = [
  { value: "all", label: "unmatchedReasonAll" },
  { value: "low-score", label: "unmatchedReasonLow" },
  { value: "no-result", label: "unmatchedReasonNone" },
  { value: "ambiguous", label: "unmatchedFilterAmbiguous" },
];
type BatchOp = "match" | "hide";

// Keys that type rather than navigate: j/k/Enter are left to them.
const TYPING =
  "input, textarea, select, [contenteditable='true'], [role='combobox'], [role='listbox']";

export function UnmatchedPage() {
  const t = useT();
  const [items, setItems] = useState<UnmatchedItemInfo[]>([]);
  const [libraries, setLibraries] = useState<LibraryInfo[]>([]);
  const [libraryID, setLibraryID] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  const [notice, setNotice] = useState("");
  const [activeKey, setActiveKey] = useState("");
  // The first file path of each group's first item, keyed by mediaID: it
  // drives the folder hint and the naming panel.
  const [paths, setPaths] = useState<Record<string, string>>({});
  // Lookups waiting to start, shared by every worker so the open group can
  // move to the front; ids already started; workers running.
  const pathQueue = useRef<string[]>([]);
  const pathsStarted = useRef(new Set<string>());
  const pathWorkers = useRef(0);
  // False when the queue holds more rows than one load reads.
  const [complete, setComplete] = useState(true);
  // True while a panel batch writes: switching groups or starting another
  // batch then would race the reload that follows it.
  const [writing, setWriting] = useState(false);
  // CORE-4051 list controls, selection and batch progress.
  const [query, setQuery] = useState("");
  const [reason, setReason] = useState<ReasonFilter>("all");
  const [sort, setSort] = useState<GroupSort>("items");
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  const [progress, setProgress] = useState<{ op: BatchOp; done: number; total: number }>();
  const listRef = useRef<HTMLUListElement>(null);
  const panelRef = useRef<HTMLElement>(null);

  const groups = useMemo(() => groupUnmatched(items), [items]);
  const hintOf = useCallback(
    (group: UnmatchedGroup) => folderHint(paths[group.items[0]?.mediaID ?? ""]),
    [paths],
  );
  const visible = useMemo(
    () => listGroups(groups, hintOf, { query, reason, sort }),
    [groups, hintOf, query, reason, sort],
  );
  const active = visible.find((group) => group.key === activeKey) ?? visible[0];
  const chosen = groups.filter((group) => selected.has(group.key));
  const matchable = chosen.filter((group) => group.candidateID);

  // Only the latest load applies its answer: an older one finishing late
  // would put back rows a write has since changed.
  const loads = useRef(0);
  const load = useCallback(async () => {
    const mine = ++loads.current;
    setLoadFailed(false);
    setLoading(true);
    try {
      const [queue, libs] = await Promise.all([fetchUnmatchedQueuePages(), fetchLibraries()]);
      if (mine !== loads.current) return true;
      setItems(queue.items);
      setComplete(queue.complete);
      setLibraries(libs);
      setLibraryID((current) => current || libs[0]?.id || "");
      return true;
    } catch {
      if (mine !== loads.current) return true;
      setLoadFailed(true);
      return false;
    } finally {
      if (mine === loads.current) setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  // Paths are a hint, never a requirement: a group whose file lookup fails
  // still renders and fixes, it just has no folder suggestion. Lookups run a
  // few at a time, the open group first, and each path shows as it arrives.
  const activeMediaID = active?.items[0]?.mediaID;
  useEffect(() => {
    const queue = pathQueue.current;
    const started = pathsStarted.current;
    for (const group of groups) {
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
        setPaths((prev) => (key in prev ? prev : { ...prev, [key]: found }));
      }
      pathWorkers.current--;
    };
    while (pathWorkers.current < PATH_WORKERS && queue.length > 0) void worker();
  }, [groups, paths, activeMediaID]);

  // After a write the rows on screen are stale. If the reload fails they are
  // dropped, not left actionable, so no second batch runs against them.
  const reloadAfterWrite = async () => {
    if (!(await load())) {
      setItems([]);
      setComplete(true);
    }
    setWriting(false);
  };

  const onFinished = async (message: string) => {
    setError("");
    setNotice("");
    await reloadAfterWrite();
    if (message) setNotice(message);
  };

  // A page batch writes a few items at a time, keeps going past a failure,
  // shows done/total while it runs and ends with a summary that names the
  // failed items. Like every write it reloads from the server afterwards.
  const runBatch = async (op: BatchOp, batch: UnmatchedItemInfo[]) => {
    if (batch.length === 0 || writing) return;
    setError("");
    setNotice("");
    setWriting(true);
    const total = batch.length;
    const queue = [...batch];
    const failed: string[] = [];
    let done = 0;
    setProgress({ op, done, total });
    const worker = async () => {
      for (let item = queue.shift(); item; item = queue.shift()) {
        try {
          if (op === "match") {
            await fixMatch({
              mediaID: item.mediaID,
              pluginID: item.pluginID,
              scraperID: item.scraperID,
              candidateID: item.candidateID ?? "",
            });
          } else {
            await dismissUnmatched(item.mediaID);
          }
        } catch {
          failed.push(item.title || item.mediaID);
        }
        done++;
        setProgress({ op, done, total });
      }
    };
    await Promise.all(Array.from({ length: Math.min(BATCH_WORKERS, total) }, worker));
    setProgress(undefined);
    setSelected(new Set());
    await reloadAfterWrite();
    const summary = t(op === "match" ? "unmatchedSummaryMatched" : "unmatchedSummaryHidden", {
      done: total - failed.length,
      total,
    });
    setNotice(
      failed.length
        ? `${summary} ${t("unmatchedSummaryFailed", { titles: failed.join(", ") })}`
        : summary,
    );
  };

  const toggleSelected = (key: string, on: boolean) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(key);
      else next.delete(key);
      return next;
    });

  // j and k open the next and previous listed group and Enter moves focus into
  // its panel. Typing in a field, an open dialog and a running batch all keep
  // the keys for themselves.
  const keyState = useRef({ visible, active, writing });
  keyState.current = { visible, active, writing };
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const { visible: list, active: open, writing: busy } = keyState.current;
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey || busy) return;
      const target = event.target instanceof Element ? event.target : null;
      if (target?.closest(TYPING)) return;
      if (document.querySelector("[role='dialog'], [role='alertdialog']")) return;
      if (event.key === "j" || event.key === "k") {
        const at = list.findIndex((group) => group.key === open?.key);
        const next =
          list[Math.max(0, Math.min(list.length - 1, at + (event.key === "j" ? 1 : -1)))];
        if (!next) return;
        event.preventDefault();
        setActiveKey(next.key);
        listRef.current
          ?.querySelector<HTMLButtonElement>(`button[data-group-index="${list.indexOf(next)}"]`)
          ?.focus();
      } else if (event.key === "Enter") {
        const inList = target === document.body || (target && listRef.current?.contains(target));
        if (!inList || !open) return;
        // A row's own Enter opens its group first; focus follows once it renders.
        requestAnimationFrame(() => panelRef.current?.focus());
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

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
    if (message) setNotice(message);
  };

  const activePath = active ? paths[active.items[0]?.mediaID ?? ""] : undefined;

  return (
    <div className="space-y-4">
      <ManageSection
        actions={
          <div className="flex w-full min-w-0 flex-wrap items-center gap-2">
            {libraries.length > 0 && (
              <Select value={libraryID} onValueChange={setLibraryID}>
                <SelectTrigger className="w-full min-w-0 sm:w-44" aria-label={t("library")}>
                  <SelectValue placeholder={t("library")} />
                </SelectTrigger>
                <SelectContent>
                  {libraries.map((lib) => (
                    <SelectItem key={lib.id} value={lib.id}>
                      {lib.title}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
            <Button
              variant="outline"
              size="sm"
              disabled={!libraryID || writing}
              onClick={() => void onRescan()}
            >
              {t("unmatchedRescan")}
            </Button>
            <AlertDialog>
              <AlertDialogTrigger asChild>
                <Button variant="ghost" size="sm" disabled={items.length === 0 || writing}>
                  {t("unmatchedClearQueue")}
                </Button>
              </AlertDialogTrigger>
              <AlertDialogContent>
                <AlertDialogHeader>
                  <AlertDialogTitle>{t("unmatchedClearQueue")}</AlertDialogTitle>
                  <AlertDialogDescription>
                    {t("unmatchedGroupItems", { count: items.length })}. {t("unmatchedHideBody")}
                    {!complete && ` (${t("unmatchedTruncated", { count: items.length })})`}
                  </AlertDialogDescription>
                </AlertDialogHeader>
                <AlertDialogFooter>
                  <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                  <AlertDialogAction
                    onClick={() => void runBatch("hide", items)}
                    className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                  >
                    {t("unmatchedClearQueue")}
                  </AlertDialogAction>
                </AlertDialogFooter>
              </AlertDialogContent>
            </AlertDialog>
            <span className="text-xs text-muted-foreground">{t("unmatchedNothingDeleted")}</span>
          </div>
        }
      >
        {loadFailed && <ErrorState message="unmatchedUnavailable" onRetry={() => void load()} />}
        <ErrorLine message={error} />
        {progress && (
          <div className="mb-2 grid gap-1" role="status">
            <span className="text-sm text-muted-foreground">
              {t(progress.op === "match" ? "unmatchedMatching" : "unmatchedProgressHide", {
                done: progress.done,
                total: progress.total,
              })}
            </span>
            <div
              className="h-1.5 overflow-hidden rounded-full bg-muted"
              role="progressbar"
              aria-valuemin={0}
              aria-valuemax={progress.total}
              aria-valuenow={progress.done}
            >
              <div
                className="h-full bg-primary transition-[width]"
                style={{ width: `${(100 * progress.done) / progress.total}%` }}
              />
            </div>
          </div>
        )}
        {notice && !progress && (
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
        ) : groups.length === 0 ? (
          !error && <EmptyLine message={t("unmatchedEmpty")} />
        ) : (
          <div className="grid min-w-0 gap-3 lg:grid-cols-[minmax(240px,0.8fr)_minmax(320px,1.4fr)]">
            <div className="flex min-h-0 min-w-0 flex-col self-start rounded-md border border-border bg-card lg:h-[calc(100dvh-14rem)] lg:min-h-96 lg:self-stretch">
              <div className="grid min-w-0 gap-2 border-b p-2">
                <Input
                  type="search"
                  value={query}
                  placeholder={t("unmatchedListSearch")}
                  aria-label={t("unmatchedListSearch")}
                  onChange={(event) => setQuery(event.target.value)}
                />
                <div className="flex flex-wrap gap-2">
                  <Select value={sort} onValueChange={(value) => setSort(value as GroupSort)}>
                    <SelectTrigger
                      className="min-w-[8.5rem] flex-1"
                      aria-label={t("unmatchedSortLabel")}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="items">{t("unmatchedSortItems")}</SelectItem>
                      <SelectItem value="score">{t("unmatchedSortScore")}</SelectItem>
                    </SelectContent>
                  </Select>
                  <Select
                    value={reason}
                    onValueChange={(value) => setReason(value as ReasonFilter)}
                  >
                    <SelectTrigger
                      className="min-w-[8.5rem] flex-1"
                      aria-label={t("unmatchedReasonLabel")}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {REASON_FILTERS.map((filter) => (
                        <SelectItem key={filter.value} value={filter.value}>
                          {t(filter.label)}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
                {chosen.length > 0 && (
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-xs text-muted-foreground">
                      {t("unmatchedSelected", { count: chosen.length })}
                    </span>
                    <AlertDialog>
                      <AlertDialogTrigger asChild>
                        <Button size="sm" disabled={writing || matchable.length === 0}>
                          {t("unmatchedMatchSelected")}
                        </Button>
                      </AlertDialogTrigger>
                      <AlertDialogContent>
                        <AlertDialogHeader>
                          <AlertDialogTitle>{t("unmatchedPreviewTitle")}</AlertDialogTitle>
                          <AlertDialogDescription>
                            {t("unmatchedPreviewBody")}
                          </AlertDialogDescription>
                        </AlertDialogHeader>
                        <ul className="max-h-64 divide-y overflow-y-auto rounded-md border text-sm">
                          {matchable.map((group) => (
                            <li key={group.key} className="flex justify-between gap-2 px-3 py-1.5">
                              <span className="min-w-0 break-words">
                                {hintOf(group)?.folder || group.items[0]?.title} →{" "}
                                <strong>{group.candidateTitle || group.candidateID}</strong>
                              </span>
                              <span className="shrink-0 text-muted-foreground">
                                {t("unmatchedGroupItems", { count: group.items.length })}
                              </span>
                            </li>
                          ))}
                        </ul>
                        <AlertDialogFooter>
                          <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                          <AlertDialogAction
                            onClick={() =>
                              void runBatch(
                                "match",
                                matchable.flatMap((group) => group.items),
                              )
                            }
                          >
                            {t("unmatchedMatchSelected")}
                          </AlertDialogAction>
                        </AlertDialogFooter>
                      </AlertDialogContent>
                    </AlertDialog>
                    <AlertDialog>
                      <AlertDialogTrigger asChild>
                        <Button size="sm" variant="outline" disabled={writing}>
                          {t("unmatchedHideSelected")}
                        </Button>
                      </AlertDialogTrigger>
                      <AlertDialogContent>
                        <AlertDialogHeader>
                          <AlertDialogTitle>{t("unmatchedHideSelected")}</AlertDialogTitle>
                          <AlertDialogDescription>
                            {t("unmatchedGroupItems", {
                              count: chosen.reduce((sum, group) => sum + group.items.length, 0),
                            })}
                            . {t("unmatchedHideBody")}
                          </AlertDialogDescription>
                        </AlertDialogHeader>
                        <AlertDialogFooter>
                          <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                          <AlertDialogAction
                            onClick={() =>
                              void runBatch(
                                "hide",
                                chosen.flatMap((group) => group.items),
                              )
                            }
                          >
                            {t("unmatchedHideSelected")}
                          </AlertDialogAction>
                        </AlertDialogFooter>
                      </AlertDialogContent>
                    </AlertDialog>
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={writing}
                      onClick={() => setSelected(new Set())}
                    >
                      {t("unmatchedClearSelection")}
                    </Button>
                  </div>
                )}
                <p className="text-xs text-muted-foreground">{t("unmatchedKeyboardHint")}</p>
              </div>
              {visible.length === 0 ? (
                <EmptyLine message={t("unmatchedNoFilterResults")} />
              ) : (
                <ul
                  ref={listRef}
                  className="max-h-[50vh] min-h-0 flex-1 divide-y overflow-y-auto lg:max-h-none"
                >
                  {visible.map((group, index) => {
                    const hint = hintOf(group);
                    const name = groupName(group, hint);
                    const accept = oneClick(group, hint);
                    return (
                      <li
                        key={group.key}
                        className="flex min-w-0 flex-wrap items-start gap-2 px-3 py-2 sm:flex-nowrap"
                      >
                        <Checkbox
                          className="mt-1"
                          checked={selected.has(group.key)}
                          disabled={writing}
                          aria-label={t("unmatchedSelectGroup", { name })}
                          onCheckedChange={(on) => toggleSelected(group.key, on === true)}
                        />
                        <button
                          type="button"
                          className="grid min-w-0 flex-1 gap-1 rounded-sm text-left hover:bg-muted/50 data-[active=true]:bg-muted"
                          data-active={active?.key === group.key}
                          data-group-index={index}
                          aria-current={active?.key === group.key ? "true" : undefined}
                          disabled={writing}
                          onClick={() => setActiveKey(group.key)}
                        >
                          <span className="flex items-start justify-between gap-2">
                            <span className="min-w-0 break-words font-medium text-foreground">
                              {name}
                              {hint?.year ? ` (${hint.year})` : ""}
                            </span>
                            <Badge variant="secondary" className="shrink-0">
                              {t("unmatchedGroupItems", { count: group.items.length })}
                            </Badge>
                          </span>
                          <span className="text-xs text-muted-foreground">
                            {groupProblem(t, group, hint).why}
                          </span>
                        </button>
                        {accept && (
                          <Button
                            size="sm"
                            variant="secondary"
                            className="shrink-0"
                            disabled={writing}
                            aria-label={t("unmatchedAcceptLabel", {
                              candidate: group.candidateTitle,
                              count: group.items.length,
                            })}
                            onClick={() => void runBatch("match", group.items)}
                          >
                            {t("unmatchedAccept")}
                          </Button>
                        )}
                      </li>
                    );
                  })}
                </ul>
              )}
            </div>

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
                panelRef={panelRef}
                onRun={(op, batch) => void runBatch(op, batch)}
                onWriteStart={() => setWriting(true)}
                onFinished={(message) => void onFinished(message)}
                onError={setError}
              />
            )}
          </div>
        )}
      </ManageSection>
      <RecordInbox libraryID={libraryID} libraries={libraries} />
    </div>
  );
}
