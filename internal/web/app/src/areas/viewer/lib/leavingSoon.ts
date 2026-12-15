import { useCallback, useEffect, useSyncExternalStore } from "react";
import { getIdentityEpochSignal, getJSON } from "@/lib/api";
import type { useT } from "@/lib/i18n";
import { useViewerIdentity } from "@/lib/session";
import { onViewerCacheClear } from "@/lib/viewerCache";

type Translate = ReturnType<typeof useT>;

export interface LeavingSoonDeadlinesResponse {
  enabled?: boolean;
  deadlines?: Record<string, string>;
}

const EMPTY_DEADLINES: ReadonlyMap<string, string> = new Map();
const MS_PER_DAY = 86_400_000;

interface DeadlinesCacheEntry {
  epochKey: string;
  signal: AbortSignal | undefined;
  deadlines: ReadonlyMap<string, string>;
}

let cached: DeadlinesCacheEntry | null = null;
let inFlight: {
  epochKey: string;
  signal: AbortSignal | undefined;
  promise: Promise<ReadonlyMap<string, string>>;
} | null = null;
const listeners = new Set<() => void>();

function notifyListeners(): void {
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function resetLeavingSoonDeadlinesCache(): void {
  cached = null;
  inFlight = null;
  notifyListeners();
}

onViewerCacheClear(resetLeavingSoonDeadlinesCache);

function snapshotFor(
  epochKey: string,
  signal: AbortSignal | undefined,
): ReadonlyMap<string, string> {
  if (cached && cached.epochKey === epochKey && cached.signal === signal) {
    return cached.deadlines;
  }
  return EMPTY_DEADLINES;
}

async function fetchDeadlines(
  signal: AbortSignal | undefined,
): Promise<ReadonlyMap<string, string>> {
  try {
    const data = await getJSON<LeavingSoonDeadlinesResponse>("/api/leaving-soon/deadlines", signal);
    if (!data?.enabled || !data.deadlines) {
      return EMPTY_DEADLINES;
    }
    const map = new Map<string, string>();
    for (const [id, iso] of Object.entries(data.deadlines)) {
      if (typeof id === "string" && typeof iso === "string" && iso) {
        map.set(id, iso);
      }
    }
    return map;
  } catch {
    return EMPTY_DEADLINES;
  }
}

function ensureDeadlinesLoaded(epochKey: string, signal: AbortSignal | undefined): void {
  if (cached && cached.epochKey === epochKey && cached.signal === signal) {
    return;
  }
  if (inFlight && inFlight.epochKey === epochKey && inFlight.signal === signal) {
    return;
  }
  const promise = fetchDeadlines(signal);
  const entry = { epochKey, signal, promise };
  inFlight = entry;
  void promise.then((deadlines) => {
    if (inFlight !== entry) return;
    inFlight = null;
    cached = { epochKey, signal, deadlines };
    notifyListeners();
  });
}

/**
 * Fetch active Leaving Soon retention deadlines once per identity epoch.
 * Returns an empty map when retention is disabled or in offline/unmocked tests.
 */
export function useLeavingSoonDeadlines(): ReadonlyMap<string, string> {
  const identity = useViewerIdentity();
  const epochKey = identity ?? "";
  const signal = getIdentityEpochSignal();

  const getSnapshot = useCallback(() => snapshotFor(epochKey, signal), [epochKey, signal]);
  const deadlines = useSyncExternalStore(subscribe, getSnapshot, () => EMPTY_DEADLINES);

  useEffect(() => {
    ensureDeadlinesLoaded(epochKey, signal);
  }, [epochKey, signal]);

  return deadlines;
}

/**
 * Format an RFC3339 retention deadline into a compact localized string:
 * "Watch today", "Watch by tomorrow", or "Watch by Dec 22".
 */
export function formatWatchBy(
  isoDate: string,
  locale: string,
  t: Translate,
  now: Date = new Date(),
): string {
  if (!isoDate) return "";
  const target = new Date(isoDate);
  if (!Number.isFinite(target.getTime())) return "";

  const startOfTarget = new Date(target.getFullYear(), target.getMonth(), target.getDate());
  const startOfNow = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const diffDays = Math.round((startOfTarget.getTime() - startOfNow.getTime()) / MS_PER_DAY);

  if (diffDays <= 0) {
    return t("mediaDetailWatchToday");
  }
  if (diffDays === 1) {
    return t("mediaDetailWatchByTomorrow");
  }

  const includeYear = target.getFullYear() !== now.getFullYear();
  const options: Intl.DateTimeFormatOptions = {
    month: "short",
    day: "numeric",
    ...(includeYear ? { year: "numeric" } : {}),
  };
  let formatted: string;
  try {
    formatted = new Intl.DateTimeFormat(locale || "en", options).format(target);
  } catch {
    formatted = new Intl.DateTimeFormat("en", options).format(target);
  }
  return t("mediaDetailWatchByDate", { date: formatted });
}
