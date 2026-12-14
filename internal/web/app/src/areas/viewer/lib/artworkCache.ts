import { onViewerCacheClear } from "@/lib/viewerCache";

/** Upper bound on cached poster blob: URLs; least-recently-used entries are revoked first. */
export const ARTWORK_CACHE_MAX_ENTRIES = 250;

const entries = new Map<string, string>();
const inflight = new Map<string, Promise<string | null>>();

function canUseObjectURL(): boolean {
  return (
    typeof URL !== "undefined" &&
    typeof URL.createObjectURL === "function" &&
    typeof URL.revokeObjectURL === "function"
  );
}

/** True only in a real browser runtime (skipped in jsdom/SSR unless explicitly tested). */
export function shouldPrefetchArtwork(): boolean {
  if (typeof window === "undefined" || !canUseObjectURL() || typeof fetch !== "function") {
    return false;
  }
  const ua = typeof navigator !== "undefined" ? navigator.userAgent : "";
  return !/\bjsdom\b/i.test(ua);
}

function revokeURL(url: string): void {
  if (typeof URL !== "undefined" && typeof URL.revokeObjectURL === "function") {
    URL.revokeObjectURL(url);
  }
}

export function clearArtworkCache(): void {
  for (const objectURL of entries.values()) {
    revokeURL(objectURL);
  }
  entries.clear();
  inflight.clear();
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
  return cached;
}

/** Removes and revokes one cached entry (e.g. if an `<img onError>` fires). */
export function deleteCachedArtworkURL(url: string): void {
  if (!url) return;
  const existing = entries.get(url);
  if (existing) {
    entries.delete(url);
    revokeURL(existing);
  }
}

function putArtworkURL(url: string, objectURL: string): void {
  const existing = entries.get(url);
  if (existing && existing !== objectURL) {
    revokeURL(existing);
  }
  entries.delete(url);
  entries.set(url, objectURL);
  while (entries.size > ARTWORK_CACHE_MAX_ENTRIES) {
    const oldest = entries.entries().next().value as [string, string] | undefined;
    if (!oldest) break;
    entries.delete(oldest[0]);
    revokeURL(oldest[1]);
  }
}

/**
 * Fetches `url` with session credentials and caches a `blob:` URL when the
 * response is 200 OK and not marked `no-store`. Deduplicates concurrent fetches.
 */
export function loadArtworkBlobURL(url: string): Promise<string | null> {
  if (!url || !canUseObjectURL() || typeof fetch !== "function") {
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
      // If cache was cleared while fetching (e.g. profile switch), do not re-populate.
      if (inflight.get(url) !== task) return null;
      const objectURL = URL.createObjectURL(blob);
      putArtworkURL(url, objectURL);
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
