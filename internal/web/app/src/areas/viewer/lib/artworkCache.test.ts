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

function stubObjectURLs() {
  let seq = 0;
  const createObjectURL = vi.fn(() => {
    seq += 1;
    return `blob:https://beamfall.test/art-${seq}`;
  });
  const revokeObjectURL = vi.fn();
  vi.stubGlobal("URL", Object.assign(class extends URL {}, { createObjectURL, revokeObjectURL }));
  return { createObjectURL, revokeObjectURL };
}

describe("artworkCache", () => {
  afterEach(() => {
    clearArtworkCache();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("returns false for shouldPrefetchArtwork in jsdom", () => {
    expect(shouldPrefetchArtwork()).toBe(false);
  });

  it("caches 200 responses as blob: URLs, dedupes concurrent loads, and revokes on viewer cache clear", async () => {
    const { createObjectURL, revokeObjectURL } = stubObjectURLs();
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
    expect(a).toMatch(/^blob:/);
    expect(b).toBe(a);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(createObjectURL).toHaveBeenCalledTimes(1);
    expect(getCachedArtworkURL(url)).toBe(a);
    expect(artworkCacheSize()).toBe(1);
    expect(artworkCacheBytes()).toBe(3);

    clearViewerCache();
    expect(artworkCacheSize()).toBe(0);
    expect(artworkCacheBytes()).toBe(0);
    expect(getCachedArtworkURL(url)).toBeUndefined();
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith(a);
  });

  it("skips no-store, non-200, empty, and oversized responses", async () => {
    const { createObjectURL } = stubObjectURLs();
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
      .mockResolvedValueOnce(new Response(new Uint8Array(0), { status: 200 }))
      .mockResolvedValueOnce(new Response(oversized, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    expect(await loadArtworkBlobURL("/art/nostore")).toBeNull();
    expect(await loadArtworkBlobURL("/art/missing")).toBeNull();
    expect(await loadArtworkBlobURL("/art/empty")).toBeNull();
    expect(await loadArtworkBlobURL("/art/huge")).toBeNull();
    expect(createObjectURL).not.toHaveBeenCalled();
    expect(artworkCacheSize()).toBe(0);
    expect(artworkCacheBytes()).toBe(0);
  });

  it("evicts and revokes the least-recently-used blob URL past ARTWORK_CACHE_MAX_ENTRIES", async () => {
    const { revokeObjectURL } = stubObjectURLs();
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

    const urls: Array<string | null> = [];
    for (let i = 0; i < ARTWORK_CACHE_MAX_ENTRIES; i += 1) {
      urls.push(await loadArtworkBlobURL(`/art/${i}`));
    }
    expect(artworkCacheSize()).toBe(ARTWORK_CACHE_MAX_ENTRIES);

    const zero = getCachedArtworkURL("/art/0");
    const one = urls[1];
    expect(zero).toMatch(/^blob:/);
    expect(one).toMatch(/^blob:/);
    // /art/0 was just touched, so /art/1 is the oldest entry.
    await loadArtworkBlobURL("/art/overflow");

    expect(artworkCacheSize()).toBe(ARTWORK_CACHE_MAX_ENTRIES);
    expect(getCachedArtworkURL("/art/0")).toBe(zero);
    expect(getCachedArtworkURL("/art/1")).toBeUndefined();
    expect(revokeObjectURL).toHaveBeenCalledExactlyOnceWith(one);
  });

  it("evicts and revokes LRU entries when exceeding the byte budget and revokes on delete", async () => {
    const { revokeObjectURL } = stubObjectURLs();
    const chunk = new Uint8Array(400 * 1024);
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
    const loaded: Array<string | null> = [];
    for (let i = 0; i < count; i += 1) {
      loaded.push(await loadArtworkBlobURL(`/art/big/${i}`));
    }

    expect(artworkCacheBytes()).toBeLessThanOrEqual(ARTWORK_CACHE_MAX_BYTES);
    expect(artworkCacheSize()).toBeLessThan(count);
    expect(getCachedArtworkURL("/art/big/0")).toBeUndefined();
    expect(revokeObjectURL).toHaveBeenCalledWith(loaded[0]);

    const newest = `/art/big/${count - 1}`;
    const newestURL = getCachedArtworkURL(newest);
    expect(newestURL).toMatch(/^blob:/);
    const beforeDelete = artworkCacheBytes();
    deleteCachedArtworkURL(newest);
    expect(getCachedArtworkURL(newest)).toBeUndefined();
    expect(artworkCacheBytes()).toBe(beforeDelete - chunk.byteLength);
    expect(revokeObjectURL).toHaveBeenCalledWith(newestURL);
  });

  it("does not allocate or retain an object URL if cleared while fetching", async () => {
    const { createObjectURL } = stubObjectURLs();
    let resolveFetch!: (res: Response) => void;
    vi.stubGlobal(
      "fetch",
      vi.fn(
        () =>
          new Promise<Response>((resolve) => {
            resolveFetch = resolve;
          }),
      ),
    );

    const pending = loadArtworkBlobURL("/art/inflight");
    clearArtworkCache();
    resolveFetch(
      new Response(new TextEncoder().encode("img"), {
        status: 200,
        headers: { "Content-Type": "image/jpeg" },
      }),
    );

    expect(await pending).toBeNull();
    expect(createObjectURL).not.toHaveBeenCalled();
    expect(artworkCacheSize()).toBe(0);
  });
});
