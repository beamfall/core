import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { clearViewerCache } from "@/lib/viewerCache";
import {
  ARTWORK_CACHE_MAX_ENTRIES,
  artworkCacheSize,
  clearArtworkCache,
  getCachedArtworkURL,
  loadArtworkBlobURL,
} from "./artworkCache";

describe("artworkCache", () => {
  let nextID = 0;
  let created: string[];
  let revoked: string[];

  beforeEach(() => {
    nextID = 0;
    created = [];
    revoked = [];
    vi.stubGlobal("URL", {
      ...URL,
      createObjectURL: vi.fn(() => {
        nextID += 1;
        const u = `blob:test/${nextID}`;
        created.push(u);
        return u;
      }),
      revokeObjectURL: vi.fn((u: string) => {
        revoked.push(u);
      }),
    });
  });

  afterEach(() => {
    clearArtworkCache();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it("caches 200 responses, dedupes concurrent loads, and revokes on viewer cache clear", async () => {
    const fetchMock = vi.fn(
      async () =>
        new Response(new Blob(["img"]), {
          status: 200,
          headers: { "Cache-Control": "private, max-age=31536000, immutable" },
        }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const [a, b] = await Promise.all([
      loadArtworkBlobURL("/api/media/artwork/m1/poster?v=1&bucket=w320"),
      loadArtworkBlobURL("/api/media/artwork/m1/poster?v=1&bucket=w320"),
    ]);
    expect(a).toBe("blob:test/1");
    expect(b).toBe("blob:test/1");
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(getCachedArtworkURL("/api/media/artwork/m1/poster?v=1&bucket=w320")).toBe("blob:test/1");
    expect(artworkCacheSize()).toBe(1);

    clearViewerCache();
    expect(artworkCacheSize()).toBe(0);
    expect(revoked).toEqual(["blob:test/1"]);
  });

  it("skips no-store and non-200 responses", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(new Blob(["secret"]), {
          status: 200,
          headers: { "Cache-Control": "no-store" },
        }),
      )
      .mockResolvedValueOnce(new Response(null, { status: 404 }));
    vi.stubGlobal("fetch", fetchMock);

    expect(await loadArtworkBlobURL("/art/nostore")).toBeNull();
    expect(await loadArtworkBlobURL("/art/missing")).toBeNull();
    expect(artworkCacheSize()).toBe(0);
    expect(created).toEqual([]);
  });

  it("evicts the least-recently-used blob URL past 250 entries", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response(new Blob(["x"]), { status: 200 })),
    );

    for (let i = 0; i < ARTWORK_CACHE_MAX_ENTRIES; i += 1) {
      await loadArtworkBlobURL(`/art/${i}`);
    }
    expect(artworkCacheSize()).toBe(ARTWORK_CACHE_MAX_ENTRIES);

    // Touch /art/0 so /art/1 becomes the oldest entry.
    expect(getCachedArtworkURL("/art/0")).toBe("blob:test/1");
    await loadArtworkBlobURL("/art/overflow");

    expect(artworkCacheSize()).toBe(ARTWORK_CACHE_MAX_ENTRIES);
    expect(getCachedArtworkURL("/art/0")).toBe("blob:test/1");
    expect(getCachedArtworkURL("/art/1")).toBeUndefined();
    expect(revoked).toEqual(["blob:test/2"]);
  });
});
