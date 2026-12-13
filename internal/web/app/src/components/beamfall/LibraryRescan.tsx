import { RefreshCw } from "lucide-react";
import { useEffect, useId, useSyncExternalStore } from "react";
import { Link } from "react-router";
import { StatusChip } from "@/components/beamfall/workbench";
import { Button } from "@/components/ui/button";
import { isAuthRejection } from "@/lib/api";
import { fetchJobEvents, fetchJobs, scanLibrary } from "@/lib/graphql";
import type { JobInfo } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { jobProgressDetail } from "@/lib/jobDisplay";

// One-click library rescan (CORE-1131). A rescan queues one scan job per
// library folder, so the card can follow every job it started; the tracker is
// module-level so the status survives moving between Console and Manage pages
// within one page load. Scan jobs carry their library (job target, CORE-2109),
// so the tracker also adopts scans it did not start: after a reload, or when
// another device, a watcher or a schedule queued them (CORE-1135).

export type RescanPhase = "idle" | "starting" | "scanning" | "done" | "failed" | "unknown";

export interface RescanState {
  phase: RescanPhase;
  jobs: JobInfo[];
  error: string;
  /** Why a folder failed to queue; it outlives polling so the rescan can't end as a clean success. */
  queueError?: string;
  /** What the finished scans did, summed from their scan-summary job events (CORE-2040). */
  summary?: ScanSummary;
}

/** The scan job's "scan-summary" event payload (scan.ScanSummary). */
export interface ScanSummary {
  added: number;
  changed: number;
  missing: number;
  unmatched: number;
}

const SUMMARY_EVENT = "scan-summary";

const IDLE: RescanState = { phase: "idle", jobs: [], error: "" };
const ACTIVE = new Set(["queued", "running", "yielded"]);
/** Client-side status for a job that aged out of the jobs list while still active. */
const UNKNOWN = "unknown";
const POLL_MS = 1500;
/** How often a shown status card looks for scans started elsewhere while nothing is being polled. */
const DISCOVER_MS = 15_000;
const SCAN_KIND = "scan";

const states = new Map<string, RescanState>();
const listeners = new Set<() => void>();
let timer: number | undefined;
// Set when the jobs read is refused: the Console was locked or the admin window
// lapsed, so the scans can no longer be followed. Polling stops and nothing is
// reported as running until a rescan control is shown again (they sit behind
// the admin gate, so that means access is back) or a new rescan starts.
let paused = false;
// Status cards on screen, and the discovery loop they keep alive.
let mountedCards = 0;
let discoverTimer: number | undefined;
let discovering: Promise<void> | undefined;

function emit() {
  for (const listener of listeners) listener();
}

function setState(libraryID: string, next: RescanState) {
  states.set(libraryID, next);
  emit();
}

export function rescanState(libraryID: string): RescanState {
  return states.get(libraryID) ?? IDLE;
}

/**
 * Folds a library's scan jobs into one phase: any active job means scanning.
 * A job that left the jobs list before it was seen finishing is "unknown", and
 * one unknown job keeps the rescan from claiming success (CORE-2012).
 */
export function phaseFor(jobs: JobInfo[]): {
  phase: RescanPhase;
  error: string;
} {
  if (jobs.some((job) => ACTIVE.has(job.status))) return { phase: "scanning", error: "" };
  const failed = jobs.find((job) => job.status === "failed" || job.status === "canceled");
  if (failed) return { phase: "failed", error: failed.error ?? "" };
  if (jobs.some((job) => job.status === UNKNOWN)) return { phase: "unknown", error: "" };
  return { phase: "done", error: "" };
}

/** Like phaseFor, but a folder that never queued turns a finished rescan into a failure. */
function foldRescan(jobs: JobInfo[], queueError: string): RescanState {
  const folded = phaseFor(jobs);
  const state: RescanState = {
    jobs,
    ...folded,
    queueError: queueError || undefined,
  };
  if (queueError && folded.phase !== "failed") {
    state.error = queueError;
    if (folded.phase === "done" || folded.phase === "unknown") state.phase = "failed";
  }
  return state;
}

async function poll() {
  const watching = [...states.entries()].filter(([, s]) => s.phase === "scanning");
  if (watching.length === 0) {
    window.clearInterval(timer);
    timer = undefined;
    return;
  }
  let jobs: JobInfo[];
  try {
    jobs = await fetchJobs();
  } catch (error) {
    if (isAuthRejection(error)) {
      window.clearInterval(timer);
      timer = undefined;
      paused = true;
      emit();
    }
    return; // keep the last known state; any other failure retries on the next tick
  }
  const byID = new Map(jobs.map((job) => [job.id, job]));
  for (const [libraryID, state] of watching) {
    // A slower, older poll must not overwrite a rescan started since it was sent.
    if (states.get(libraryID) !== state) continue;
    // A job missing from the list aged out before it was seen finishing, so
    // how it ended is unknown; never report it as completed.
    const next = state.jobs.map(
      (job) =>
        byID.get(job.id) ?? {
          ...job,
          status: ACTIVE.has(job.status) ? UNKNOWN : job.status,
        },
    );
    const folded = foldRescan(next, state.queueError ?? "");
    setState(libraryID, folded);
    if (folded.phase === "done") void loadSummary(libraryID, folded);
  }
  adoptServerScans(jobs);
}

/**
 * Follows active scan jobs this tab did not start, keyed by the library their
 * target names. A library mid-rescan gains the new jobs; any other settled
 * state gives way to a fresh "scanning" one. A library whose rescan is still
 * being queued is left alone: startRescan records its own jobs. A job whose
 * target is redacted (a library the session cannot see) is ignored.
 */
export function adoptServerScans(jobs: JobInfo[]): boolean {
  const found = new Map<string, JobInfo[]>();
  for (const job of jobs) {
    const libraryID = job.target?.libraryID;
    if (job.kind !== SCAN_KIND || !libraryID || !ACTIVE.has(job.status)) continue;
    found.set(libraryID, [...(found.get(libraryID) ?? []), job]);
  }
  let adopted = false;
  for (const [libraryID, active] of found) {
    const state = rescanState(libraryID);
    if (state.phase === "starting") continue;
    const tracking = state.phase === "scanning";
    const known = new Set(tracking ? state.jobs.map((job) => job.id) : []);
    const fresh = active.filter((job) => !known.has(job.id));
    if (fresh.length === 0) continue;
    setState(
      libraryID,
      tracking
        ? foldRescan([...state.jobs, ...fresh], state.queueError ?? "")
        : foldRescan(fresh, ""),
    );
    adopted = true;
  }
  if (adopted) ensurePolling();
  return adopted;
}

/** One shared read of the jobs list for every card on screen; polling, when running, already adopts. */
function discoverServerScans(): Promise<void> {
  if (timer !== undefined || paused || document.visibilityState === "hidden") {
    return Promise.resolve();
  }
  discovering ??= readAndAdopt().finally(() => {
    discovering = undefined;
  });
  return discovering;
}

async function readAndAdopt() {
  try {
    adoptServerScans(await fetchJobs());
  } catch (error) {
    // A locked Console or lapsed admin window: stop looking until a card is shown again.
    // Any other failure is retried by the next look.
    if (isAuthRejection(error)) stopDiscovery();
  }
}

function stopDiscovery() {
  window.clearInterval(discoverTimer);
  discoverTimer = undefined;
}

function mountCard(): () => void {
  mountedCards++;
  void discoverServerScans();
  discoverTimer ??= window.setInterval(() => void discoverServerScans(), DISCOVER_MS);
  return () => {
    mountedCards = Math.max(0, mountedCards - 1);
    if (mountedCards === 0) stopDiscovery();
  };
}

/** Sums the finished scans' summary events; a scan without one adds nothing. */
async function loadSummary(libraryID: string, state: RescanState) {
  const completed = state.jobs.filter((job) => job.status === "completed");
  const results = await Promise.allSettled(completed.map(async (job) => fetchJobEvents(job.id)));
  const summary: ScanSummary = {
    added: 0,
    changed: 0,
    missing: 0,
    unmatched: 0,
  };
  let found = false;
  for (const result of results) {
    if (result.status !== "fulfilled") continue;
    const event = result.value.find((ev) => ev.type === SUMMARY_EVENT && ev.payload);
    if (!event) continue;
    let payload: Record<string, unknown>;
    try {
      payload = JSON.parse(event.payload ?? "") as Record<string, unknown>;
    } catch {
      continue;
    }
    found = true;
    for (const key of Object.keys(summary) as (keyof ScanSummary)[]) {
      const value = payload[key];
      if (typeof value === "number" && value > 0) summary[key] += value;
    }
  }
  // A rescan started since must not pick up this one's summary.
  if (!found || states.get(libraryID) !== state) return;
  setState(libraryID, { ...state, summary });
}

function ensurePolling() {
  if (timer === undefined) timer = window.setInterval(() => void poll(), POLL_MS);
  if (!paused) return;
  // Back from a refused read: catch up at once instead of after a tick.
  paused = false;
  emit();
  void poll();
}

/** Queues a scan of every folder of the library and starts following the jobs. */
/**
 * Queues one scan per folder. Resolves "refused" when the server would not
 * start any of them for want of an Admin Session: nothing ran and nothing is
 * recorded as failed, so the caller can send the owner to unlock the Console.
 */
export async function startRescan(
  libraryID: string,
  roots: string[],
): Promise<"refused" | undefined> {
  if (roots.length === 0 || ACTIVE_PHASES.has(rescanState(libraryID).phase)) return;
  setState(libraryID, { phase: "starting", jobs: [], error: "" });
  const results = await Promise.allSettled(roots.map((root) => scanLibrary(libraryID, root)));
  if (results.every((result) => result.status === "rejected" && isAuthRejection(result.reason))) {
    setState(libraryID, IDLE);
    return "refused";
  }
  const jobs: JobInfo[] = [];
  let error = "";
  for (const result of results) {
    if (result.status === "fulfilled") {
      jobs.push({
        id: result.value.id,
        kind: "scan",
        status: result.value.status,
        progress: { current: 0, total: 0, unit: "" },
      });
    } else if (!error) {
      error = result.reason instanceof Error ? result.reason.message : String(result.reason);
    }
  }
  if (jobs.length === 0) {
    setState(libraryID, { phase: "failed", jobs, error });
    return;
  }
  setState(libraryID, foldRescan(jobs, error));
  ensurePolling();
}

const ACTIVE_PHASES = new Set<RescanPhase>(["starting", "scanning"]);

function subscribe(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useRescanState(libraryID: string): RescanState {
  return useSyncExternalStore(subscribe, () => rescanState(libraryID));
}

/** True while any library rescan this tab follows is known to be still running. */
export function useAnyRescanActive(): boolean {
  return useSyncExternalStore(
    subscribe,
    () => !paused && [...states.values()].some((s) => ACTIVE_PHASES.has(s.phase)),
  );
}

/** Test seam: forget every tracked scan. */
export function resetRescansForTest() {
  states.clear();
  window.clearInterval(timer);
  timer = undefined;
  paused = false;
  stopDiscovery();
  mountedCards = 0;
  discovering = undefined;
  emit();
}

export function RescanButton({
  libraryID,
  roots,
  size = "sm",
}: {
  libraryID: string;
  roots: string[];
  size?: "sm" | "default";
}) {
  const t = useT();
  const state = useRescanState(libraryID);
  const busy = ACTIVE_PHASES.has(state.phase);
  return (
    <Button
      type="button"
      size={size}
      disabled={busy || roots.length === 0}
      title={roots.length === 0 ? t("rescanNeedsFolder") : undefined}
      onClick={() => void startRescan(libraryID, roots)}
    >
      <RefreshCw className={busy ? "size-4 animate-spin" : "size-4"} aria-hidden />
      {busy ? t("rescanScanning") : t("rescanLibrary")}
    </Button>
  );
}

/** Rescans every library that has folders; one click for the whole server. */
export function RescanAllButton({
  libraries,
  variant = "outline",
}: {
  libraries: { id: string; roots?: string[] | null }[];
  variant?: "outline" | "default";
}) {
  const t = useT();
  const reasonID = useId();
  const busy = useAnyRescanActive();
  useEffect(() => {
    if (paused) ensurePolling();
  }, []);
  const scannable = libraries.filter((library) => (library.roots ?? []).length > 0);
  const disabled = busy || scannable.length === 0;
  const disabledReason = busy
    ? t("setupChecklistScanRunning")
    : libraries.length === 0
      ? t("mediaUploadNoLibraries")
      : scannable.length === 0
        ? t("rescanNeedsFolder")
        : null;
  return (
    <span className="inline-flex flex-col items-end gap-1">
      <Button
        type="button"
        size="sm"
        variant={variant}
        disabled={disabled}
        aria-describedby={disabledReason ? reasonID : undefined}
        onClick={() => {
          for (const library of scannable) void startRescan(library.id, library.roots ?? []);
        }}
      >
        <RefreshCw className={busy ? "size-4 animate-spin" : "size-4"} aria-hidden />
        {busy ? t("rescanScanning") : t("rescanAllLibraries")}
      </Button>
      {disabledReason && (
        <span id={reasonID} className="max-w-48 text-right text-xs text-muted-foreground">
          {disabledReason}
        </span>
      )}
    </span>
  );
}

/** The card's scan status line: nothing until a scan of the library runs, from anywhere. */
export function RescanStatus({ libraryID, hasRoots }: { libraryID: string; hasRoots: boolean }) {
  const t = useT();
  const state = useRescanState(libraryID);
  useEffect(mountCard, []);
  useEffect(() => {
    if (state.phase === "scanning") ensurePolling();
  }, [state.phase]);

  if (!hasRoots) {
    return <p className="text-xs text-muted-foreground">{t("rescanNeedsFolder")}</p>;
  }
  if (state.phase === "idle") return null;
  const running = state.jobs.find((job) => job.status === "running");
  const detail = running
    ? jobProgressDetail(running, t)
    : state.phase === "done"
      ? doneDetail(state.jobs, state.summary, t)
      : state.phase === "unknown"
        ? t("rescanUnknownHint")
        : "";
  return (
    <div role="status" className="flex flex-wrap items-center gap-2 text-sm">
      {state.phase === "starting" || state.phase === "scanning" ? (
        <StatusChip tone="cyan">{t("rescanScanning")}</StatusChip>
      ) : state.phase === "done" ? (
        <StatusChip tone="green">{t("rescanDone")}</StatusChip>
      ) : state.phase === "unknown" ? (
        <StatusChip tone="amber">{t("rescanUnknown")}</StatusChip>
      ) : (
        <StatusChip tone="red">{t("rescanFailed")}</StatusChip>
      )}
      {detail && <span className="text-muted-foreground">{detail}</span>}
      {state.phase === "done" && (state.summary?.unmatched ?? 0) > 0 && (
        <Link to="/manage/unmatched" className="underline underline-offset-2">
          {t("fixUnmatched")}
        </Link>
      )}
      {state.phase === "failed" && state.error && (
        <span className="text-muted-foreground">{state.error}</span>
      )}
    </div>
  );
}

/**
 * What a finished rescan checked, from the scan jobs' final file counts, then
 * what it added, updated, found missing and left needing a match (CORE-2040).
 */
function doneDetail(
  jobs: JobInfo[],
  summary: ScanSummary | undefined,
  t: ReturnType<typeof useT>,
): string {
  const files = jobs
    .filter((job) => job.status === "completed" && job.progress.unit === "files")
    .reduce((sum, job) => sum + job.progress.current, 0);
  const parts: string[] = [];
  if (summary?.added) parts.push(t("rescanDoneAdded", { count: summary.added }));
  if (summary?.changed) parts.push(t("rescanDoneChanged", { count: summary.changed }));
  if (summary?.missing) parts.push(t("rescanDoneMissing", { count: summary.missing }));
  if (summary?.unmatched) parts.push(t("rescanDoneUnmatched", { count: summary.unmatched }));
  const checked = files > 0 ? t("rescanDoneFiles", { count: files }) : "";
  return [checked, parts.join(" · ")].filter(Boolean).join(" ");
}
