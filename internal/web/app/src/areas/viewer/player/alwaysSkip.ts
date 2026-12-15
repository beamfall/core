import { useCallback, useEffect, useSyncExternalStore } from "react";
import { getIdentityEpochSignal } from "@/lib/api";
import { fetchClientPrefs, setClientPref } from "@/lib/graphql";
import type { ClientPref } from "@/lib/graphql/types";
import { onViewerCacheClear } from "@/lib/viewerCache";
import { PREF_KEYS } from "../lib/preferences";

export const ALWAYS_SKIP_PREF_KEY = PREF_KEYS.alwaysSkipTracks;
const STORAGE_KEY_PREFIX = "beamfall.player.alwaysSkipTracks.";

const EMPTY_SET: ReadonlySet<string> = new Set();

interface IdentityEntry {
  ids: ReadonlySet<string>;
  epoch: AbortSignal | undefined;
  fetched: boolean;
  locallyEdited: boolean;
  writeInFlight: boolean;
  writeTail: Promise<unknown>;
}

const entries = new Map<string, IdentityEntry>();
const listeners = new Set<() => void>();

function emit(): void {
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) {
      for (const [key, entry] of entries) {
        if (!entry.writeInFlight) entries.delete(key);
      }
    }
  };
}

function storageKey(identity: string | null): string | null {
  return identity ? `${STORAGE_KEY_PREFIX}${identity}` : null;
}

/** Parse a JSON-encoded string array of permanently-skipped track IDs. */
export function parseAlwaysSkipIDs(raw: string | undefined): Set<string> {
  if (!raw) return new Set();
  try {
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return new Set();
    const ids = new Set<string>();
    for (const item of parsed) {
      if (typeof item === "string" && item.length > 0) ids.add(item);
    }
    return ids;
  } catch {
    return new Set();
  }
}

function serializeAlwaysSkipIDs(ids: ReadonlySet<string>): string {
  return ids.size > 0 ? JSON.stringify([...ids]) : "";
}

function readStoredSkipIDs(identity: string | null): Set<string> {
  const key = storageKey(identity);
  if (!key) return new Set();
  try {
    return parseAlwaysSkipIDs(window.localStorage.getItem(key) ?? undefined);
  } catch {
    return new Set();
  }
}

function writeStoredSkipIDs(identity: string | null, ids: ReadonlySet<string>): void {
  const key = storageKey(identity);
  if (!key) return;
  try {
    if (ids.size > 0) window.localStorage.setItem(key, JSON.stringify([...ids]));
    else window.localStorage.removeItem(key);
  } catch {
    // Blocked storage: in-memory state and server clientPrefs remain active.
  }
}

function sameIDs(a: ReadonlySet<string>, b: ReadonlySet<string>): boolean {
  if (a === b) return true;
  if (a.size !== b.size) return false;
  for (const id of a) {
    if (!b.has(id)) return false;
  }
  return true;
}

function createEntry(identity: string | null, epoch: AbortSignal | undefined): IdentityEntry {
  return {
    ids: readStoredSkipIDs(identity),
    epoch,
    fetched: false,
    locallyEdited: false,
    writeInFlight: false,
    writeTail: Promise.resolve(),
  };
}

function getOrCreateEntry(identity: string | null): IdentityEntry {
  const key = identity ?? "";
  const epoch = getIdentityEpochSignal();
  const existing = entries.get(key);
  if (!existing || existing.epoch !== epoch) {
    const fresh = createEntry(identity, epoch);
    entries.set(key, fresh);
    return fresh;
  }
  return existing;
}

function applyServerIDs(identity: string | null, raw: string | undefined): void {
  if (!identity) return;
  const entry = getOrCreateEntry(identity);
  if (entry.locallyEdited) return;
  const next = parseAlwaysSkipIDs(raw);
  writeStoredSkipIDs(identity, next);
  if (!sameIDs(entry.ids, next)) {
    entry.ids = next;
    emit();
  }
}

/**
 * Find the next index in `items` (starting at `startIndex` and stepping by
 * `direction`) whose `id` is not in `skipped`. Returns `-1` when no unskipped
 * track exists, preventing infinite loops.
 */
export function nextUnskippedIndex(
  items: readonly { id: string }[],
  startIndex: number,
  direction: 1 | -1,
  skipped: ReadonlySet<string>,
  wrap = false,
): number {
  const len = items.length;
  if (len === 0) return -1;
  if (wrap) {
    const first = ((startIndex % len) + len) % len;
    for (let step = 0; step < len; step++) {
      const idx = (((first + direction * step) % len) + len) % len;
      if (!skipped.has(items[idx]!.id)) return idx;
    }
    return -1;
  }
  for (let idx = startIndex; idx >= 0 && idx < len; idx += direction) {
    if (!skipped.has(items[idx]!.id)) return idx;
  }
  return -1;
}

/**
 * Resolve the previous and next unskipped items around `currentID` in an
 * already-ordered list, respecting `wrap` (repeat-all) without returning
 * `currentID` as its own neighbour (`selfOnly` reports when `currentID` is
 * the sole unskipped entry under `wrap`).
 */
export function resolveUnskippedNeighbours<T extends { id: string }>(
  ordered: readonly T[] | undefined,
  currentID: string | undefined,
  skipped: ReadonlySet<string>,
  wrap: boolean,
): { previous?: T; next?: T; selfOnly: boolean } {
  if (!ordered || !currentID) return { selfOnly: false };
  const idx = ordered.findIndex((item) => item.id === currentID);
  if (idx < 0) return { selfOnly: false };
  const nextIdx = nextUnskippedIndex(ordered, idx + 1, 1, skipped, wrap);
  const prevIdx = nextUnskippedIndex(ordered, idx - 1, -1, skipped, wrap);
  const next = nextIdx >= 0 && nextIdx !== idx ? ordered[nextIdx] : undefined;
  const previous = prevIdx >= 0 && prevIdx !== idx ? ordered[prevIdx] : undefined;
  return {
    ...(previous ? { previous } : {}),
    ...(next ? { next } : {}),
    selfOnly: nextIdx === idx,
  };
}

/**
 * Per-Profile permanently-skipped track IDs synced between `clientPrefs`
 * (`player.alwaysSkipTracks`) and an identity-scoped `localStorage` mirror.
 *
 * When `clientPrefs` is omitted (e.g. outside `PlayerPage`), this hook fetches
 * `fetchClientPrefs()` once per identity epoch. Pass `{ synced: false }` while
 * an external `clientPrefs` read is still in flight so `localStorage` is not
 * overwritten by the initial empty placeholder.
 */
export function useAlwaysSkipTracks(
  identity: string | null,
  clientPrefs?: readonly ClientPref[],
  options?: { synced?: boolean },
): {
  skippedIDs: ReadonlySet<string>;
  isSkipped: (mediaID: string) => boolean;
  toggleAlwaysSkip: (mediaID: string) => void;
} {
  const skippedIDs = useSyncExternalStore(
    subscribe,
    () => (identity ? getOrCreateEntry(identity).ids : EMPTY_SET),
    () => EMPTY_SET,
  );

  const hasClientPrefs = clientPrefs !== undefined;
  const synced = options?.synced ?? hasClientPrefs;

  // Sync from caller-provided clientPrefs once loaded.
  useEffect(() => {
    if (!identity || !hasClientPrefs || !synced) return;
    const pref = clientPrefs.find((p) => p.key === ALWAYS_SKIP_PREF_KEY);
    applyServerIDs(identity, pref?.value);
  }, [identity, hasClientPrefs, synced, clientPrefs]);

  // Fetch clientPrefs on mount when no caller supplies them (e.g. TrackList).
  useEffect(() => {
    if (!identity || hasClientPrefs) return;
    const entry = getOrCreateEntry(identity);
    if (entry.fetched) return;
    entry.fetched = true;
    const mineEpoch = entry.epoch;
    let cancelled = false;
    void Promise.resolve(fetchClientPrefs())
      .then((prefs) => {
        if (cancelled || getIdentityEpochSignal() !== mineEpoch || mineEpoch?.aborted) return;
        const pref = (prefs ?? []).find((p) => p.key === ALWAYS_SKIP_PREF_KEY);
        applyServerIDs(identity, pref?.value);
      })
      .catch(() => {
        if (!cancelled && entries.get(identity)?.epoch === mineEpoch) {
          entry.fetched = false;
        }
      });
    return () => {
      cancelled = true;
    };
  }, [identity, hasClientPrefs]);

  const isSkipped = useCallback((mediaID: string) => skippedIDs.has(mediaID), [skippedIDs]);

  const toggleAlwaysSkip = useCallback(
    (mediaID: string) => {
      if (!identity || !mediaID) return;
      const entry = getOrCreateEntry(identity);
      const next = new Set(entry.ids);
      if (next.has(mediaID)) next.delete(mediaID);
      else next.add(mediaID);
      entry.ids = next;
      entry.locallyEdited = true;
      writeStoredSkipIDs(identity, next);
      emit();

      const serialized = serializeAlwaysSkipIDs(next);
      const writeEpoch = getIdentityEpochSignal();
      entry.writeInFlight = true;
      const tail = entry.writeTail
        .then(() => {
          if (getIdentityEpochSignal() !== writeEpoch || writeEpoch?.aborted) return;
          return setClientPref(ALWAYS_SKIP_PREF_KEY, serialized);
        })
        .catch(() => {})
        .finally(() => {
          if (entry.writeTail === tail) {
            entry.writeInFlight = false;
          }
        });
      entry.writeTail = tail;
    },
    [identity],
  );

  return { skippedIDs, isSkipped, toggleAlwaysSkip };
}

/** Test seam: clear all cached per-identity skip sets. */
export function resetAlwaysSkipForTest(): void {
  entries.clear();
  emit();
}

onViewerCacheClear(() => {
  entries.clear();
  emit();
});
