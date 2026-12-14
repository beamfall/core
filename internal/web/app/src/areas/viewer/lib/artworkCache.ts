import { onViewerCacheClear } from "@/lib/viewerCache";

/** Upper bound on cached poster data: URLs; least-recently-used entries are evicted first. */
export const ARTWORK_CACHE_MAX_ENTRIES = 200;
/** Approximate byte budget (total data: URL string length) across cached entries. */
export const ARTWORK_CACHE_MAX_BYTES = 16 * 1024 * 1024;
/** Individual responses larger than this skip the in-memory data: URL cache. */
export const ARTWORK_CACHE_MAX_ITEM_BYTES = 512 * 1024;

const entries = new Map<string, string>();
const inflight = new Map<string, Promise<string | null>>();
let totalBytes = 0;

function canReadAsDataURL(): boolean {
  return typeof FileReader === "function";
}

async function blobToDataURL(blob: Blob): Promise<string | null> {
  if (!canReadAsDataURL()) return null;
  // Node's Response.blob() in jsdom tests returns a Node Blob, which jsdom's
  // FileReader rejects unless wrapped in the runtime's own Blob constructor.
  const target =
    typeof Blob === "function" && !(blob instanceof Blob)
      ? new Blob([await (blob as Blob).arrayBuffer()], { type: (blob as Blob).type })
      : blob;
  return new Promise((resolve) => {
    const reader = new FileReader();
    reader.onload = () => {
      resolve(
        typeof reader.result === "string" && reader.result.startsWith("data:")
          ? reader.result
          : null,
      );
    };
    reader.onerror = () => resolve(null);
    reader.onabort = () => resolve(null);
    reader.readAsDataURL(target);
  });
}

/** True only in a real browser runtime (skipped in jsdom/SSR unless explicitly tested). */
export function shouldPrefetchArtwork(): boolean {
  if (typeof window === "undefined" || !canReadAsDataURL() || typeof fetch !== "function") {
    return false;
  }
  const ua = typeof navigator !== "undefined" ? navigator.userAgent : "";
  return !/\bjsdom\b/i.test(ua);
}

export function clearArtworkCache(): void {
  entries.clear();
  inflight.clear();
  totalBytes = 0;
}

onViewerCacheClear(clearArtworkCache);

/**
 * Returns the cached `data:` URL for `url` if present, refreshing its LRU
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

/** Removes one cached entry (e.g. if an `<img onError>` fires). */
export function deleteCachedArtworkURL(url: string): void {
  if (!url) return;
  const existing = entries.get(url);
  if (existing !== undefined) {
    entries.delete(url);
    totalBytes = Math.max(0, totalBytes - existing.length);
  }
}

function putArtworkURL(url: string, dataURL: string): void {
  const existing = entries.get(url);
  if (existing !== undefined) {
    entries.delete(url);
    totalBytes = Math.max(0, totalBytes - existing.length);
  }
  entries.set(url, dataURL);
  totalBytes += dataURL.length;
  while (entries.size > ARTWORK_CACHE_MAX_ENTRIES || totalBytes > ARTWORK_CACHE_MAX_BYTES) {
    const oldest = entries.entries().next().value as [string, string] | undefined;
    if (!oldest) break;
    entries.delete(oldest[0]);
    totalBytes = Math.max(0, totalBytes - oldest[1].length);
  }
}

/**
 * Fetches `url` with session credentials and caches a `data:` URL when the
 * response is 200 OK, not marked `no-store`, and within the item byte limit.
 * Deduplicates concurrent fetches.
 */
export function loadArtworkBlobURL(url: string): Promise<string | null> {
  if (!url || !canReadAsDataURL() || typeof fetch !== "function") {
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
      if (blob.size > ARTWORK_CACHE_MAX_ITEM_BYTES) return null;
      const dataURL = await blobToDataURL(blob);
      // If cache was cleared while fetching or reading (e.g. profile switch), do not re-populate.
      if (!dataURL || inflight.get(url) !== task) return null;
      putArtworkURL(url, dataURL);
      return dataURL;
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

/** Test-only view of the retained `data:` entry count. */
export function artworkCacheSize(): number {
  return entries.size;
}

/** Test-only view of the retained `data:` URL character length budget. */
export function artworkCacheBytes(): number {
  return totalBytes;
}
