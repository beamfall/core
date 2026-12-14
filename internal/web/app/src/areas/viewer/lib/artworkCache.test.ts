import { afterEach, describe, expect, it, vi } from "vitest";
import { clearViewerCache } from "@/lib/viewerCache";
import {
  ARTWORK_CACHE_MAX_BYTES,
  ARTWORK_CACHE_MAX_ENTRIES,
  ARTWORK_CACHE_MAX_ITEM_BYTES,
  artworkCacheBytes,
  artworkCacheSize,
  clearArtworkCache,
  deleteCachedArtworkURL,
  getCachedArtworkURL,
  loadArtworkBlobURL,
  shouldPrefetchArtwork,
} from "./artworkCache";

describe("artworkCache", () => {
  afterEach(() => {
    clearArtworkCache();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("returns false for shouldPrefetchArtwork in jsdom", () => {
    expect(shouldPrefetchArtwork()).toBe(false);
  });

  it("caches 200 responses as data: URLs, dedupes concurrent loads, and clears on viewer cache clear", async () => {
    const fetchMock = vi.fn(
      async () =>
        new Response(new TextEncoder().encode("img"), {
          status: 200,
          headers: {
            "Content-Type": "image/jpeg",
            "Cache-Control": "private, max-age=31536000, immutable",
          },
        }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const url = "/api/media/artwork/m1/poster?v=1&bucket=w320";
    const [a, b] = await Promise.all([loadArtworkBlobURL(url), loadArtworkBlobURL(url)]);
    expect(a).toMatch(/^data:image\/jpeg;base64,/);
    expect(b).toBe(a);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(getCachedArtworkURL(url)).toBe(a);
    expect(artworkCacheSize()).toBe(1);
    expect(artworkCacheBytes()).toBe(a?.length ?? 0);

    clearViewerCache();
    expect(artworkCacheSize()).toBe(0);
    expect(artworkCacheBytes()).toBe(0);
    expect(getCachedArtworkURL(url)).toBeUndefined();
  });

  it("skips no-store, non-200, and oversized responses", async () => {
    const oversized = new Uint8Array(ARTWORK_CACHE_MAX_ITEM_BYTES + 1);
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(new TextEncoder().encode("secret"), {
          status: 200,
          headers: { "Cache-Control": "no-store" },
        }),
      )
      .mockResolvedValueOnce(new Response(null, { status: 404 }))
      .mockResolvedValueOnce(new Response(oversized, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    expect(await loadArtworkBlobURL("/art/nostore")).toBeNull();
    expect(await loadArtworkBlobURL("/art/missing")).toBeNull();
    expect(await loadArtworkBlobURL("/art/huge")).toBeNull();
    expect(artworkCacheSize()).toBe(0);
    expect(artworkCacheBytes()).toBe(0);
  });

  it("evicts the least-recently-used data URL past ARTWORK_CACHE_MAX_ENTRIES", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(
        async () =>
          new Response(new TextEncoder().encode("x"), {
            status: 200,
            headers: { "Content-Type": "image/png" },
          }),
      ),
    );

    for (let i = 0; i < ARTWORK_CACHE_MAX_ENTRIES; i += 1) {
      await loadArtworkBlobURL(`/art/${i}`);
    }
    expect(artworkCacheSize()).toBe(ARTWORK_CACHE_MAX_ENTRIES);

    const zero = getCachedArtworkURL("/art/0");
    expect(zero).toMatch(/^data:/);
    // Touch /art/0 so /art/1 becomes the oldest entry.
    await loadArtworkBlobURL("/art/overflow");

    expect(artworkCacheSize()).toBe(ARTWORK_CACHE_MAX_ENTRIES);
    expect(getCachedArtworkURL("/art/0")).toBe(zero);
    expect(getCachedArtworkURL("/art/1")).toBeUndefined();
  });

  it("evicts LRU entries when exceeding the byte budget and updates bytes on delete", async () => {
    const chunk = new Uint8Array(400 * 1024); // ~533 KB base64 each
    vi.stubGlobal(
      "fetch",
      vi.fn(
        async () =>
          new Response(chunk, {
            status: 200,
            headers: { "Content-Type": "image/jpeg" },
          }),
      ),
    );

    const count = Math.ceil(ARTWORK_CACHE_MAX_BYTES / (400 * 1024)) + 4;
    for (let i = 0; i < count; i += 1) {
      await loadArtworkBlobURL(`/art/big/${i}`);
    }

    expect(artworkCacheBytes()).toBeLessThanOrEqual(ARTWORK_CACHE_MAX_BYTES);
    expect(artworkCacheSize()).toBeLessThan(count);
    expect(getCachedArtworkURL("/art/big/0")).toBeUndefined();

    const newest = `/art/big/${count - 1}`;
    expect(getCachedArtworkURL(newest)).toMatch(/^data:/);
    const beforeDelete = artworkCacheBytes();
    deleteCachedArtworkURL(newest);
    expect(getCachedArtworkURL(newest)).toBeUndefined();
    expect(artworkCacheBytes()).toBeLessThan(beforeDelete);
  });
});
