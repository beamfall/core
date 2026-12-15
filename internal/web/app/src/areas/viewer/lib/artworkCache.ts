import { onViewerCacheClear } from "@/lib/viewerCache";

/** Upper bound on cached poster blob: URLs; least-recently-used entries are evicted first. */
export const ARTWORK_CACHE_MAX_ENTRIES = 200;
/** Total decoded blob byte budget across cached entries. */
export const ARTWORK_CACHE_MAX_BYTES = 16 * 1024 * 1024;
/** Individual responses larger than this skip the in-memory blob: URL cache. */
export const ARTWORK_CACHE_MAX_ITEM_BYTES = 512 * 1024;

interface ArtworkCacheEntry {
  url: string;
  bytes: number;
}

const entries = new Map<string, ArtworkCacheEntry>();
const inflight = new Map<string, Promise<string | null>>();
let totalBytes = 0;

function canCreateObjectURL(): boolean {
  return (
    typeof URL === "function" &&
    typeof URL.createObjectURL === "function" &&
    typeof URL.revokeObjectURL === "function"
  );
}

function revokeObjectURL(objectURL: string): void {
  if (typeof URL === "function" && typeof URL.revokeObjectURL === "function") {
    URL.revokeObjectURL(objectURL);
  }
}

/** True only in a real browser runtime (skipped in jsdom/SSR unless explicitly tested). */
export function shouldPrefetchArtwork(): boolean {
  if (typeof window === "undefined" || !canCreateObjectURL() || typeof fetch !== "function") {
    return false;
  }
  const ua = typeof navigator !== "undefined" ? navigator.userAgent : "";
  return !/\bjsdom\b/i.test(ua);
}

export function clearArtworkCache(): void {
  for (const entry of entries.values()) {
    revokeObjectURL(entry.url);
  }
  entries.clear();
  inflight.clear();
  totalBytes = 0;
}

onViewerCacheClear(clearArtworkCache);

/**
 * Returns the cached `blob:` URL for `url` if present, refreshing its LRU
 * position; otherwise returns `undefined`.
 */
export function getCachedArtworkURL(url: string): string | undefined {
  if (!url) return undefined;
  const cached = entries.get(url);
  if (!cached) return undefined;
  entries.delete(url);
  entries.set(url, cached);
  return cached.url;
}

/** Removes one cached entry and revokes its object URL (e.g. if an `<img onError>` fires). */
export function deleteCachedArtworkURL(url: string): void {
  if (!url) return;
  const existing = entries.get(url);
  if (existing !== undefined) {
    entries.delete(url);
    totalBytes = Math.max(0, totalBytes - existing.bytes);
    revokeObjectURL(existing.url);
  }
}

function putArtworkURL(url: string, objectURL: string, bytes: number): void {
  const existing = entries.get(url);
  if (existing !== undefined) {
    entries.delete(url);
    totalBytes = Math.max(0, totalBytes - existing.bytes);
    if (existing.url !== objectURL) {
      revokeObjectURL(existing.url);
    }
  }
  entries.set(url, { url: objectURL, bytes });
  totalBytes += bytes;
  while (entries.size > ARTWORK_CACHE_MAX_ENTRIES || totalBytes > ARTWORK_CACHE_MAX_BYTES) {
    const oldest = entries.entries().next().value as [string, ArtworkCacheEntry] | undefined;
    if (!oldest) break;
    entries.delete(oldest[0]);
    totalBytes = Math.max(0, totalBytes - oldest[1].bytes);
    revokeObjectURL(oldest[1].url);
  }
}

/**
 * Fetches `url` with session credentials and caches a zero-copy `blob:` URL
 * when the response is 200 OK, not marked `no-store`, and within the item byte
 * limit. Deduplicates concurrent fetches.
 */
export function loadArtworkBlobURL(url: string): Promise<string | null> {
  if (!url || !canCreateObjectURL() || typeof fetch !== "function") {
    return Promise.resolve(null);
  }
  const cached = getCachedArtworkURL(url);
  if (cached) return Promise.resolve(cached);

  const pending = inflight.get(url);
  if (pending) return pending;

  const task = fetch(url, { credentials: "same-origin" })
    .then(async (res) => {
      if (!res.ok || res.status !== 200) return null;
      const cacheControl = res.headers?.get("cache-control") ?? "";
      if (/\bno-store\b/i.test(cacheControl)) return null;
      const blob = await res.blob();
      if (blob.size <= 0 || blob.size > ARTWORK_CACHE_MAX_ITEM_BYTES) return null;
      // If cache was cleared while fetching, do not allocate or re-populate.
      if (inflight.get(url) !== task) return null;
      let objectURL = "";
      try {
        objectURL = URL.createObjectURL(blob);
      } catch {
        return null;
      }
      if (!objectURL || !objectURL.startsWith("blob:")) {
        if (objectURL) revokeObjectURL(objectURL);
        return null;
      }
      if (inflight.get(url) !== task) {
        revokeObjectURL(objectURL);
        return null;
      }
      putArtworkURL(url, objectURL, blob.size);
      return objectURL;
    })
    .catch(() => null)
    .finally(() => {
      if (inflight.get(url) === task) {
        inflight.delete(url);
      }
    });

  inflight.set(url, task);
  return task;
}

/** Test-only view of the retained `blob:` entry count. */
export function artworkCacheSize(): number {
  return entries.size;
}

/** Test-only view of the retained blob byte budget. */
export function artworkCacheBytes(): number {
  return totalBytes;
}
