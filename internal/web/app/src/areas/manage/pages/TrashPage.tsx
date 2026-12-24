import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router";
import {
  EmptyLine,
  ErrorLine,
  ErrorState,
  HelpTip,
  ManageSection,
  ManageTable,
  StatusBadge,
  TableSkeletonRows,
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
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { describeActivity } from "@/lib/activityDisplay";
import {
  fetchActivityRecords,
  fetchDuplicateCopies,
  fetchTrashList,
  purgeTrash,
  restoreMedia,
  undoVersionMerge,
} from "@/lib/graphql";
import type { ActivityRecord } from "@/lib/graphql/activity";
import type { DuplicateCopySet, TrashEntry, TrashMergeInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { LegacyPageWorkbenchBanner } from "../components/filemanager/LegacyPageWorkbenchBanner";
import { formatDateTime } from "../lib/schedule";

// Trash policy + Activity undo (WEB-5L / ADR-0005 retention / ADR-0012 §11):
// three operator surfaces sharing one page in the Manage register —
//   1. Retained Trash: browse the server-side retention window and restore any
//      row (HARD invariant #6 — destruction is recoverable by default).
//   2. Purge: permanently remove retained items trashed before a cutoff. The
//      purge is irreversible, so it is confirm-gated twice — an explicit
//      checkbox plus an AlertDialog — and the server still re-checks
//      Admin-Session + reveal + the confirm flag.
//   1b. Merged copies (CORE-2916): Media the library scan folded into another
//      item as an extra Version sit in Trash too. They are listed apart from
//      deletions, one row per merge batch, with Undo merge (undoBatch) in place
//      of Restore; purging them drops only the empty records, never the files,
//      which now belong to the survivor. A read-only list of likely identical
//      copies on disk follows; the server never deletes files.
//   3. Activity: the append-only feed (latest 50); reversible rows (a
//      media.trash) carry an Undo that scrolls to the Retained Trash table where
//      Restore lives, irreversible rows (trash.purge) are flagged with no undo.

// Activity actions the operator can reverse from this surface. A media.trash is
// undone by restoring the Media from the Retained Trash table above.
const REVERSIBLE_ACTIONS = new Set(["media.trash"]);
const RETAINED_TRASH_ANCHOR = "retained-trash";

// Quick purge cutoffs (CORE-2445): "older than N days" fills the datetime-local
// field so the operator does not have to work out a date. Both purge gates
// still apply.
const PURGE_QUICK_DAYS = [
  { days: 30, label: "manageTrashOlderThan30" as const },
  { days: 90, label: "manageTrashOlderThan90" as const },
];

// datetimeLocalDaysAgo is the datetime-local value (local time, no zone, to the
// minute) for `days` days before `now`.
export function datetimeLocalDaysAgo(days: number, now: Date = new Date()): string {
  const d = new Date(now.getTime());
  d.setDate(d.getDate() - days);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// MergeBatch is one Version merge batch: the survivor and the Media it folded.
export interface MergeBatch {
  merge: TrashMergeInfo;
  entries: TrashEntry[];
}

// splitTrash separates real deletions from Media a Version merge folded, and
// groups the merged ones by batch, newest batch first.
export function splitTrash(entries: TrashEntry[]): {
  deleted: TrashEntry[];
  merges: MergeBatch[];
} {
  const deleted: TrashEntry[] = [];
  const byBatch = new Map<string, MergeBatch>();
  for (const entry of entries) {
    const merge = entry.mergedInto;
    if (!merge) {
      deleted.push(entry);
      continue;
    }
    const batch = byBatch.get(merge.batchID);
    if (batch) batch.entries.push(entry);
    else byBatch.set(merge.batchID, { merge, entries: [entry] });
  }
  const merges = [...byBatch.values()].sort((a, b) =>
    b.merge.mergedAt.localeCompare(a.merge.mergedAt),
  );
  return { deleted, merges };
}

function itemLink(id: string): string {
  return `/manage/items/${encodeURIComponent(id)}`;
}

export function TrashPage() {
  const t = useT();
  const [entries, setEntries] = useState<TrashEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [restoringID, setRestoringID] = useState("");
  const [activityRefreshKey, setActivityRefreshKey] = useState(0);
  const [error, setError] = useState("");
  const [loadFailed, setLoadFailed] = useState(false);
  const loadGeneration = useRef(0);

  const load = useCallback(async () => {
    const generation = ++loadGeneration.current;
    setLoadFailed(false);
    setError("");
    setLoading(true);
    try {
      const next = await fetchTrashList();
      if (loadGeneration.current === generation) setEntries(next);
    } catch {
      if (loadGeneration.current === generation) setLoadFailed(true);
    } finally {
      if (loadGeneration.current === generation) setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
    return () => {
      loadGeneration.current += 1;
    };
  }, [load]);

  const { deleted, merges } = useMemo(() => splitTrash(entries), [entries]);
  const deletedByID = useMemo(() => new Map(deleted.map((entry) => [entry.id, entry])), [deleted]);

  const [duplicatesReload, setDuplicatesReload] = useState(0);
  const onMergeUndone = async () => {
    await load();
    setDuplicatesReload((n) => n + 1);
  };

  const onRestore = async (entry: TrashEntry) => {
    setError("");
    setRestoringID(entry.id);
    try {
      // restoreMedia returns the updated trash list; reload to reflect the
      // server's retention window after the row leaves.
      await restoreMedia(entry.id);
      await load();
      setActivityRefreshKey((k) => k + 1);
    } catch {
      setError(t("restoreFailed"));
    } finally {
      setRestoringID("");
    }
  };

  const onPurged = async () => {
    await load();
    setActivityRefreshKey((k) => k + 1);
  };

  return (
    <div className="space-y-4">
      <LegacyPageWorkbenchBanner featureLabel={t("workbenchTrash")} query="filter=trash" />
      <ManageSection
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <StatusBadge state="neutral">
              {t("trashRetainedCount", { count: deleted.length })}
            </StatusBadge>
            <Button type="button" variant="outline" size="sm" onClick={load}>
              {t("refresh")}
            </Button>
          </div>
        }
      >
        <div id={RETAINED_TRASH_ANCHOR} className="scroll-mt-4">
          {!loading && deleted.length === 0 ? (
            <EmptyLine message={merges.length === 0 ? t("trashIsEmpty") : t("trashNoDeleted")} />
          ) : (
            <ManageTable>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("title")}</TableHead>
                  <TableHead>{t("activityPageWhen")}</TableHead>
                  <TableHead className="text-right">{t("restore")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {loading ? (
                  <TableSkeletonRows columns={3} />
                ) : (
                  deleted.map((entry) => (
                    <TableRow key={entry.id}>
                      <TableCell className="manage-cell-primary">{entry.title}</TableCell>
                      <TableCell className="manage-cell-num">
                        {formatDateTime(entry.trashedAt)}
                      </TableCell>
                      <TableCell className="text-right">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={restoringID !== ""}
                          onClick={() => onRestore(entry)}
                        >
                          {restoringID === entry.id ? t("loading") : t("restore")}
                        </Button>
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </ManageTable>
          )}
        </div>
        {loadFailed && <ErrorState message="trashUnavailable" onRetry={() => void load()} />}
        <ErrorLine message={error} />
      </ManageSection>

      {merges.length > 0 && <MergedSection merges={merges} onUndone={onMergeUndone} />}

      <DuplicateCopiesSection reloadKey={duplicatesReload} />

      <PurgeSection deleted={deleted} onPurged={onPurged} />

      <ActivitySection
        deletedByID={deletedByID}
        onRestore={onRestore}
        restoringID={restoringID}
        refreshKey={activityRefreshKey}
      />
    </div>
  );
}

// MergedSection: one row per Version merge batch the scan made, naming the
// folded items and the survivor that now holds their files, with Undo merge.
function MergedSection({
  merges,
  onUndone,
}: {
  merges: MergeBatch[];
  onUndone: () => Promise<void> | void;
}) {
  const t = useT();
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");

  const onUndo = async (batchID: string) => {
    setError("");
    setBusy(batchID);
    try {
      await undoVersionMerge(batchID);
      await onUndone();
    } catch {
      setError(t("trashUndoMergeFailed"));
    } finally {
      setBusy("");
    }
  };

  return (
    <ManageSection
      title={t("trashMergedHeading")}
      lead={t("trashMergedLead")}
      actions={
        <StatusBadge state="neutral">{t("trashMergedCount", { count: merges.length })}</StatusBadge>
      }
    >
      <ManageTable>
        <TableHeader>
          <TableRow>
            <TableHead>{t("trashMergedItems")}</TableHead>
            <TableHead>{t("trashMergedInto")}</TableHead>
            <TableHead>{t("trashMergedWhen")}</TableHead>
            <TableHead className="text-right">{t("trashUndoMerge")}</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {merges.map(({ merge, entries }) => (
            <TableRow key={merge.batchID} data-merge-batch={merge.batchID}>
              <TableCell className="manage-cell-primary">
                {entries.map((entry) => entry.title).join(", ")}
              </TableCell>
              <TableCell>
                {merge.survivorID ? (
                  <Link
                    to={itemLink(merge.survivorID)}
                    className="underline-offset-2 hover:underline"
                  >
                    {merge.survivorTitle || merge.survivorID}
                  </Link>
                ) : (
                  // The server redacts a survivor above this Profile's ratings ceiling.
                  t("trashMergedHiddenSurvivor")
                )}
                <div className="text-xs text-muted-foreground">{t("trashMergedAsVersion")}</div>
              </TableCell>
              <TableCell className="manage-cell-num">{formatDateTime(merge.mergedAt)}</TableCell>
              <TableCell className="text-right">
                {/* The server refuses Undo on a survivor the caller cannot see. */}
                {merge.survivorID ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    disabled={busy !== ""}
                    aria-label={t("trashUndoMergeNamed", {
                      title: merge.survivorTitle || merge.survivorID,
                    })}
                    onClick={() => onUndo(merge.batchID)}
                  >
                    {busy === merge.batchID ? t("trashUndoMergeBusy") : t("trashUndoMerge")}
                  </Button>
                ) : null}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </ManageTable>
      <ErrorLine message={error} />
    </ManageSection>
  );
}

function formatBytes(bytes: number): string {
  if (bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  const exp = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  const value = bytes / 1024 ** exp;
  return `${exp === 0 ? String(value) : value.toFixed(1)} ${units[exp]}`;
}

// DuplicateCopiesSection: read-only list of items holding likely identical
// files on disk. There is no delete control: the server never deletes files.
// reloadKey changes after an undone merge, whose files moved back.
function DuplicateCopiesSection({ reloadKey }: { reloadKey: number }) {
  const t = useT();
  const [sets, setSets] = useState<DuplicateCopySet[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const loadGeneration = useRef(0);

  // A generation guard keeps a slower, older request (from before an undone
  // merge) from overwriting the latest report.
  const load = useCallback(async () => {
    const generation = ++loadGeneration.current;
    setLoadFailed(false);
    setLoading(true);
    try {
      const next = await fetchDuplicateCopies();
      if (loadGeneration.current === generation) setSets(next);
    } catch {
      if (loadGeneration.current === generation) setLoadFailed(true);
    } finally {
      if (loadGeneration.current === generation) setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
    return () => {
      loadGeneration.current += 1;
    };
  }, [load, reloadKey]);

  return (
    <ManageSection
      title={t("duplicateCopiesHeading")}
      lead={t("duplicateCopiesLead")}
      collapsible
      actions={
        <Button type="button" variant="outline" size="sm" onClick={load}>
          {t("refresh")}
        </Button>
      }
    >
      {!loading && !loadFailed && sets.length === 0 ? (
        <EmptyLine message={t("duplicateCopiesEmpty")} />
      ) : (
        <ManageTable>
          <TableHeader>
            <TableRow>
              <TableHead>{t("duplicateCopiesItem")}</TableHead>
              <TableHead>{t("duplicateCopiesFiles")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading ? (
              <TableSkeletonRows columns={2} />
            ) : (
              sets.map((set) => (
                <TableRow key={`${set.mediaID}:${set.copies[0]?.path ?? ""}`}>
                  <TableCell className="manage-cell-primary align-top">
                    <Link to={itemLink(set.mediaID)} className="underline-offset-2 hover:underline">
                      {set.title || set.mediaID}
                    </Link>
                  </TableCell>
                  <TableCell>
                    <ul className="space-y-1">
                      {set.copies.map((copy) => (
                        <li key={copy.path} className="flex flex-wrap gap-x-3">
                          <span className="manage-mono break-all">{copy.path}</span>
                          <span className="text-muted-foreground">
                            {formatBytes(copy.sizeBytes)}
                            {copy.label ? ` · ${copy.label}` : ""}
                          </span>
                        </li>
                      ))}
                    </ul>
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </ManageTable>
      )}
      {loadFailed && (
        <ErrorState message="duplicateCopiesUnavailable" onRetry={() => void load()} />
      )}
    </ManageSection>
  );
}

// PurgeSection: the irreversible purge of retained Trash older than a cutoff.
// Two gates guard it before the mutation fires — the operator must (1) tick the
// explicit acknowledgement checkbox, which alone enables the button, and (2)
// confirm in the AlertDialog. The server re-checks Admin-Session + reveal +
// confirm regardless; this is the affordance, not the authority.
function PurgeSection({
  deleted,
  onPurged,
}: {
  deleted: TrashEntry[];
  onPurged: () => Promise<void> | void;
}) {
  const t = useT();
  // datetime-local value (no zone); converted to RFC3339 UTC at call time.
  const [before, setBefore] = useState("");
  const [acknowledged, setAcknowledged] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [purged, setPurged] = useState<number | null>(null);

  const cutoffDate = useMemo(() => {
    if (!before.trim()) return null;
    const d = new Date(before);
    return Number.isNaN(d.getTime()) ? null : d;
  }, [before]);

  const matchCount = useMemo(() => {
    if (!cutoffDate) return null;
    const cutoffMs = cutoffDate.getTime();
    return deleted.filter((entry) => {
      const ts = new Date(entry.trashedAt).getTime();
      return !Number.isNaN(ts) && ts < cutoffMs;
    }).length;
  }, [cutoffDate, deleted]);

  const canPurge = acknowledged && before.trim().length > 0 && !busy;

  const onConfirm = async () => {
    setError("");
    setPurged(null);
    if (!cutoffDate) {
      setError(t("purgeNeedCutoff"));
      return;
    }
    setBusy(true);
    try {
      const result = await purgeTrash(cutoffDate.toISOString(), true);
      setPurged(result.affected);
      setAcknowledged(false);
      setBefore("");
      await onPurged();
    } catch {
      setError(t("purgeFailed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <ManageSection
      title={t("purgeHeading")}
      actions={<StatusBadge state="red">{t("purgeIrreversible")}</StatusBadge>}
    >
      <div className="space-y-3">
        <div className="flex flex-wrap items-end gap-3" data-setting="manage.trash.purgeBefore">
          <div className="w-full space-y-1 sm:w-auto">
            <span className="bf-label-with-tip">
              <Label htmlFor="purge-before">{t("purgeBeforeLabel")}</Label>
              <HelpTip label={t("purgeBeforeLabel")} text="manageTrashPurgeBeforeHelp" />
            </span>
            <Input
              id="purge-before"
              type="datetime-local"
              value={before}
              onChange={(e) => setBefore(e.target.value)}
              className="w-full sm:w-60"
            />
          </div>
          {PURGE_QUICK_DAYS.map((quick) => (
            <Button
              key={quick.days}
              type="button"
              variant="outline"
              size="sm"
              onClick={() => setBefore(datetimeLocalDaysAgo(quick.days))}
            >
              {t(quick.label)}
            </Button>
          ))}
          {matchCount !== null && (
            <StatusBadge state={matchCount > 0 ? "amber" : "neutral"}>
              {t("managePurgeMatchCount", { count: matchCount })}
            </StatusBadge>
          )}
        </div>

        <label className="flex items-start gap-2">
          <Checkbox
            checked={acknowledged}
            onCheckedChange={(v) => setAcknowledged(v === true)}
            aria-label={t("purgeConfirmGate")}
          />
          <span className="text-sm text-muted-foreground">{t("purgeConfirmGate")}</span>
        </label>

        <div className="flex flex-wrap items-center gap-3">
          <AlertDialog>
            <AlertDialogTrigger asChild>
              <Button type="button" variant="danger" disabled={!canPurge}>
                {busy ? t("purgeRunning") : t("purgeAction")}
              </Button>
            </AlertDialogTrigger>
            <AlertDialogContent>
              <AlertDialogHeader>
                <AlertDialogTitle>{t("purgeHeading")}</AlertDialogTitle>
                <AlertDialogDescription>
                  {t("purgeConfirmGate")}
                  {cutoffDate
                    ? ` (${formatDateTime(cutoffDate.toISOString())}${matchCount !== null ? ` · ${t("managePurgeMatchCount", { count: matchCount })}` : ""})`
                    : ""}
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>{t("cancel")}</AlertDialogCancel>
                <AlertDialogAction
                  onClick={onConfirm}
                  className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                >
                  {t("purgeAction")}
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>

          {purged !== null && (
            <StatusBadge state="green">{t("purgeDone", { count: purged })}</StatusBadge>
          )}
        </div>

        <ErrorLine message={error} />
      </div>
    </ManageSection>
  );
}

const TRASH_ACTIVITY_LIMIT = 50;

// ActivitySection: the append-only operator feed (latest 50). Reversible rows
// whose target item is still in Retained Trash expose a direct Undo (restore);
// irreversible rows (trash.purge) are flagged with no undo.
function ActivitySection({
  deletedByID,
  onRestore,
  restoringID,
  refreshKey,
}: {
  deletedByID: ReadonlyMap<string, TrashEntry>;
  onRestore: (entry: TrashEntry) => Promise<void>;
  restoringID: string;
  refreshKey: number;
}) {
  const t = useT();
  const [entries, setEntries] = useState<ActivityRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);

  const load = useCallback(async () => {
    setLoadFailed(false);
    setLoading(true);
    try {
      setEntries(await fetchActivityRecords(undefined, 0, TRASH_ACTIVITY_LIMIT));
    } catch {
      setLoadFailed(true);
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load, refreshKey]);

  const rows = useMemo(() => entries, [entries]);

  return (
    <ManageSection
      title={t("activityUndoHeading")}
      lead={t("activityUndoLead")}
      collapsible
      actions={
        <Button type="button" variant="outline" size="sm" onClick={load}>
          {t("refresh")}
        </Button>
      }
    >
      {!loading && rows.length === 0 ? (
        <EmptyLine message={t("activityLogEmpty")} />
      ) : (
        <ManageTable>
          <TableHeader>
            <TableRow>
              <TableHead>{t("activityPageWhen")}</TableHead>
              <TableHead>{t("activityPageWhat")}</TableHead>
              <TableHead className="text-right">{t("activityUndo")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading ? (
              <TableSkeletonRows columns={3} />
            ) : (
              rows.map((entry) => {
                const trashEntry =
                  REVERSIBLE_ACTIONS.has(entry.action) && entry.targetID
                    ? deletedByID.get(entry.targetID)
                    : undefined;
                const irreversible = entry.action === "trash.purge";
                return (
                  <TableRow key={entry.id}>
                    <TableCell className="manage-cell-num whitespace-nowrap">
                      {formatDateTime(entry.occurredAt)}
                    </TableCell>
                    {/* The same sentence the Console activity log shows; the raw
                        event key stays available on hover for operators. */}
                    <TableCell title={entry.action}>
                      {describeActivity(entry, t).sentence}
                    </TableCell>
                    <TableCell className="text-right">
                      {trashEntry ? (
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={restoringID !== ""}
                          onClick={() => void onRestore(trashEntry)}
                        >
                          {restoringID === trashEntry.id ? t("loading") : t("activityUndo")}
                        </Button>
                      ) : irreversible ? (
                        <StatusBadge state="red">{t("activityNoUndo")}</StatusBadge>
                      ) : (
                        <span className="text-muted-foreground">—</span>
                      )}
                    </TableCell>
                  </TableRow>
                );
              })
            )}
          </TableBody>
        </ManageTable>
      )}
      {loadFailed && <ErrorState message="activityLogUnavailable" onRetry={() => void load()} />}
    </ManageSection>
  );
}
