import type { SessionInfo } from "@/lib/graphql/types";

// In-memory viewer data cache: already loaded section items and entity
// details, so returning to a view renders at once and revalidates behind it.
//
// Identity isolation (ADR-0004 / ADR-0082): every entry is keyed by the bound
// identity — device role, Profile and Reveal state — so a lookup for one
// identity can never return another identity's data, and SessionProvider
// clears the whole cache at every identity-epoch transition and on any
// authorization rejection. Nothing here is ever persisted: the session cookie
// is HttpOnly and shared across tabs, so a stored copy could not be matched to
// the current identity before a server round trip.

/** Upper bound on retained entries; the least recently used is evicted first. */
export const VIEWER_CACHE_MAX_ENTRIES = 256;

/** How long a written entry is considered fresh before background revalidation. */
export const VIEWER_CACHE_STALE_MS = 30_000;

interface CacheEntry {
  value: unknown;
  writtenAt: number;
}

const entries = new Map<string, CacheEntry>();
const inFlight = new Map<string, Promise<unknown>>();

/** The cache scope for a bound session; null when no identity is bound. */
export function viewerIdentityKey(session: SessionInfo | null): string | null {
  if (!session) return null;
  return JSON.stringify([session.deviceRole, session.profileID, session.profile, session.revealed]);
}

/** Whether the identity key was minted for a Revealed session (false for no identity). */
export function viewerIdentityRevealed(identity: string | null): boolean {
  if (!identity) return false;
  try {
    const parts: unknown = JSON.parse(identity);
    return Array.isArray(parts) && parts[3] === true;
  } catch {
    return false;
  }
}

function entryKey(identity: string, key: string): string {
  return `${identity}\u0000${key}`;
}

export function readViewerCache<T>(identity: string | null, key: string): T | undefined {
  if (!identity) return undefined;
  const k = entryKey(identity, key);
  const entry = entries.get(k);
  if (!entry) return undefined;
  // Refresh recency: Map iteration order is insertion order.
  entries.delete(k);
  entries.set(k, entry);
  return entry.value as T;
}

export function writeViewerCache<T>(identity: string | null, key: string, value: T): void {
  if (!identity) return;
  const k = entryKey(identity, key);
  entries.delete(k);
  entries.set(k, { value, writtenAt: Date.now() });
  while (entries.size > VIEWER_CACHE_MAX_ENTRIES) {
    const oldest = entries.keys().next().value;
    if (oldest === undefined) break;
    entries.delete(oldest);
  }
}

/** Whether a cached entry exists for `identity` and was written less than `maxAgeMs` ago. */
export function isViewerCacheFresh(
  identity: string | null,
  key: string,
  maxAgeMs = VIEWER_CACHE_STALE_MS,
): boolean {
  if (!identity) return false;
  const entry = entries.get(entryKey(identity, key));
  if (!entry) return false;
  return Date.now() - entry.writtenAt < maxAgeMs;
}

/**
 * Shares one in-flight promise for the same `(identity, key)` until it settles.
 * Without a bound identity, invokes `fetcher` directly without sharing.
 */
export function dedupeViewerRequest<T>(
  identity: string | null,
  key: string,
  fetcher: () => Promise<T>,
): Promise<T> {
  if (!identity) return fetcher();
  const k = entryKey(identity, key);
  const existing = inFlight.get(k);
  if (existing) return existing as Promise<T>;
  let promise: Promise<T>;
  try {
    promise = fetcher();
  } catch (err) {
    return Promise.reject(err);
  }
  const settled = promise.finally(() => {
    if (inFlight.get(k) === settled) {
      inFlight.delete(k);
    }
  });
  inFlight.set(k, settled);
  return settled;
}

export function deleteViewerCache(identity: string | null, key: string): void {
  if (!identity) return;
  entries.delete(entryKey(identity, key));
}

/** The entries cached for one identity as [key, value] pairs, without touching recency. */
export function viewerCacheEntries(identity: string | null): Array<[string, unknown]> {
  if (!identity) return [];
  const prefix = entryKey(identity, "");
  const out: Array<[string, unknown]> = [];
  for (const [k, entry] of entries) {
    if (k.startsWith(prefix)) out.push([k.slice(prefix.length), entry.value]);
  }
  return out;
}

const clearListeners = new Set<() => void>();

/** Drops every entry for every identity (identity-epoch transitions, auth rejection). */
export function clearViewerCache(): void {
  entries.clear();
  inFlight.clear();
  for (const listener of clearListeners) listener();
}

/**
 * Runs `listener` whenever the viewer cache is cleared, so a module cache that
 * is not keyed by identity drops what one profile read before the next one
 * signs in. Returns the unsubscribe.
 */
export function onViewerCacheClear(listener: () => void): () => void {
  clearListeners.add(listener);
  return () => {
    clearListeners.delete(listener);
  };
}

/** Test-only view of the retained entry count. */
export function viewerCacheSize(): number {
  return entries.size;
}
