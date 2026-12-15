import { useCallback, useEffect, useSyncExternalStore } from "react";
import { getIdentityEpochSignal, getJSON, putJSON } from "@/lib/api";
import { useViewerIdentity } from "@/lib/session";
import { onViewerCacheClear } from "@/lib/viewerCache";
import type { StringKey } from "@/strings";

export interface HouseholdActivitySettings {
  shareWatchActivity: boolean;
  optedInProfiles: number;
}

export interface HouseholdViewerActivity {
  profileID: string;
  displayName: string;
  avatar?: string;
  pictureURL?: string;
  watched: boolean;
  favorited: boolean;
  rating: number;
  lastActivityAt: string;
}

export interface HouseholdWatchedSummaryResponse {
  enabled?: boolean;
  byMedia?: Record<string, HouseholdViewerActivity[]>;
  byEntity?: Record<string, HouseholdViewerActivity[]>;
}

export interface HouseholdWatchedSummary {
  enabled: boolean;
  byMedia: ReadonlyMap<string, readonly HouseholdViewerActivity[]>;
  byEntity: ReadonlyMap<string, readonly HouseholdViewerActivity[]>;
}

export type HouseholdTranslate = (key: StringKey, vars?: Record<string, string | number>) => string;

export async function fetchHouseholdActivitySettings(
  signal?: AbortSignal,
): Promise<HouseholdActivitySettings> {
  const data = await getJSON<HouseholdActivitySettings>("/api/household-activity/settings", signal);
  return {
    shareWatchActivity: Boolean(data?.shareWatchActivity),
    optedInProfiles: typeof data?.optedInProfiles === "number" ? data.optedInProfiles : 0,
  };
}

export async function setHouseholdActivitySetting(
  enabled: boolean,
  signal?: AbortSignal,
): Promise<HouseholdActivitySettings> {
  const data = await putJSON<HouseholdActivitySettings>(
    "/api/household-activity/settings",
    { shareWatchActivity: enabled },
    signal,
  );
  return {
    shareWatchActivity: Boolean(data?.shareWatchActivity),
    optedInProfiles: typeof data?.optedInProfiles === "number" ? data.optedInProfiles : 0,
  };
}

export async function fetchItemHouseholdActivity(
  target: { mediaID?: string; entityID?: string },
  signal?: AbortSignal,
): Promise<HouseholdViewerActivity[]> {
  const params = new URLSearchParams();
  if (target.mediaID) {
    params.set("mediaID", target.mediaID);
  } else if (target.entityID) {
    params.set("entityID", target.entityID);
  } else {
    return [];
  }
  const data = await getJSON<{ viewers?: HouseholdViewerActivity[] }>(
    `/api/household-activity/item?${params.toString()}`,
    signal,
  );
  return Array.isArray(data?.viewers) ? data.viewers : [];
}

export function formatWatchedBySummary(
  viewers: readonly HouseholdViewerActivity[],
  t: HouseholdTranslate,
): string {
  if (viewers.length === 0) return "";
  const shownNames = viewers
    .slice(0, 2)
    .map((viewer) => viewer.displayName.trim() || viewer.profileID);
  const names = shownNames.join(", ");
  const anyWatched = viewers.some((viewer) => viewer.watched);
  const extra = viewers.length - 2;
  if (extra > 0) {
    return anyWatched
      ? t("watchedBySummaryPlus", { names, count: extra })
      : t("lovedBySummaryPlus", { names, count: extra });
  }
  return anyWatched ? t("watchedBySummary", { names }) : t("lovedBySummary", { names });
}

const EMPTY_SUMMARY: HouseholdWatchedSummary = {
  enabled: false,
  byMedia: new Map(),
  byEntity: new Map(),
};

interface SummaryCacheEntry {
  epochKey: string;
  signal: AbortSignal | undefined;
  summary: HouseholdWatchedSummary;
}

let cachedSummary: SummaryCacheEntry | null = null;
let summaryInFlight: {
  epochKey: string;
  signal: AbortSignal | undefined;
  promise: Promise<HouseholdWatchedSummary>;
} | null = null;
const summaryListeners = new Set<() => void>();

function notifySummaryListeners(): void {
  for (const listener of summaryListeners) listener();
}

function subscribeSummary(listener: () => void): () => void {
  summaryListeners.add(listener);
  return () => {
    summaryListeners.delete(listener);
  };
}

export function resetHouseholdWatchedSummaryCache(): void {
  cachedSummary = null;
  summaryInFlight = null;
  notifySummaryListeners();
}

onViewerCacheClear(resetHouseholdWatchedSummaryCache);

function snapshotSummaryFor(
  epochKey: string,
  signal: AbortSignal | undefined,
): HouseholdWatchedSummary {
  if (cachedSummary && cachedSummary.epochKey === epochKey && cachedSummary.signal === signal) {
    return cachedSummary.summary;
  }
  return EMPTY_SUMMARY;
}

function toViewerMap(
  record?: Record<string, HouseholdViewerActivity[]>,
): ReadonlyMap<string, readonly HouseholdViewerActivity[]> {
  if (!record) return new Map();
  const map = new Map<string, readonly HouseholdViewerActivity[]>();
  for (const [id, viewers] of Object.entries(record)) {
    if (typeof id === "string" && Array.isArray(viewers) && viewers.length > 0) {
      map.set(id, viewers);
    }
  }
  return map;
}

async function fetchWatchedSummary(
  signal: AbortSignal | undefined,
): Promise<HouseholdWatchedSummary> {
  try {
    const data = await getJSON<HouseholdWatchedSummaryResponse>(
      "/api/household-activity/summary",
      signal,
    );
    if (!data?.enabled) {
      return EMPTY_SUMMARY;
    }
    return {
      enabled: true,
      byMedia: toViewerMap(data.byMedia),
      byEntity: toViewerMap(data.byEntity),
    };
  } catch {
    return EMPTY_SUMMARY;
  }
}

function ensureSummaryLoaded(epochKey: string, signal: AbortSignal | undefined): void {
  if (cachedSummary && cachedSummary.epochKey === epochKey && cachedSummary.signal === signal) {
    return;
  }
  if (
    summaryInFlight &&
    summaryInFlight.epochKey === epochKey &&
    summaryInFlight.signal === signal
  ) {
    return;
  }
  const promise = fetchWatchedSummary(signal);
  const entry = { epochKey, signal, promise };
  summaryInFlight = entry;
  void promise.then((summary) => {
    if (summaryInFlight !== entry) return;
    summaryInFlight = null;
    cachedSummary = { epochKey, signal, summary };
    notifySummaryListeners();
  });
}

/**
 * Fetch household watch activity summary once per identity epoch.
 * Returns empty maps when no household profiles opted in or in offline/unmocked tests.
 */
export function useHouseholdWatchedSummary(): HouseholdWatchedSummary {
  const identity = useViewerIdentity();
  const epochKey = identity ?? "";
  const signal = getIdentityEpochSignal();

  const getSnapshot = useCallback(() => snapshotSummaryFor(epochKey, signal), [epochKey, signal]);
  const summary = useSyncExternalStore(subscribeSummary, getSnapshot, () => EMPTY_SUMMARY);

  useEffect(() => {
    ensureSummaryLoaded(epochKey, signal);
  }, [epochKey, signal]);

  return summary;
}
