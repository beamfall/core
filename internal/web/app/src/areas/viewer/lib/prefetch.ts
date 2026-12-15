import { fetchEntity } from "@/lib/graphql";
import {
  dedupeViewerRequest,
  isViewerCacheFresh,
  onViewerCacheClear,
  readViewerCache,
  writeViewerCache,
} from "@/lib/viewerCache";
import { fetchMedia, type MediaDetail, mediaDetailCacheKey } from "./mediaDetail";

const entityCacheKey = (id: string) => `entity:${id}`;

let cacheGeneration = 0;
onViewerCacheClear(() => {
  cacheGeneration += 1;
});

/**
 * Warms the identity-scoped viewer cache with a Media item's detail payload on
 * hover/focus intent. Never throws; skips when unauthenticated, empty, or fresh.
 */
export function prefetchMediaDetail(identity: string | null, mediaID: string): void {
  if (!identity || !mediaID) return;
  const cacheKey = mediaDetailCacheKey(mediaID);
  if (isViewerCacheFresh(identity, cacheKey)) return;
  const gen = cacheGeneration;
  void dedupeViewerRequest(identity, cacheKey, async () => {
    const media = await fetchMedia(mediaID);
    if (!media || gen !== cacheGeneration) return null;
    const existing = readViewerCache<MediaDetail>(identity, cacheKey);
    const detail: MediaDetail = { media, fields: existing?.fields ?? [] };
    writeViewerCache(identity, cacheKey, detail);
    return detail;
  }).catch(() => {});
}

/**
 * Warms the identity-scoped viewer cache with an Entity's detail payload on
 * hover/focus intent. Never throws; skips when unauthenticated, empty, or fresh.
 */
export function prefetchEntityDetail(identity: string | null, entityID: string): void {
  if (!identity || !entityID) return;
  const cacheKey = entityCacheKey(entityID);
  if (isViewerCacheFresh(identity, cacheKey)) return;
  const gen = cacheGeneration;
  void dedupeViewerRequest(identity, cacheKey, async () => {
    const entity = await fetchEntity(entityID);
    if (!entity || gen !== cacheGeneration) return null;
    writeViewerCache(identity, cacheKey, entity);
    return entity;
  }).catch(() => {});
}
