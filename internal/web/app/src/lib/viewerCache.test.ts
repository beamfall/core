import { afterEach, describe, expect, it, vi } from "vitest";
import type { SessionInfo } from "@/lib/graphql/types";
import {
  clearViewerCache,
  dedupeViewerRequest,
  deleteViewerCache,
  isViewerCacheFresh,
  onViewerCacheClear,
  readViewerCache,
  VIEWER_CACHE_MAX_ENTRIES,
  VIEWER_CACHE_STALE_MS,
  viewerCacheEntries,
  viewerCacheSize,
  viewerIdentityKey,
  writeViewerCache,
} from "./viewerCache";

const base: SessionInfo = {
  deviceRole: "viewer",
  profileID: "p1",
  profile: "adult",
  revealed: false,
};

afterEach(() => {
  vi.useRealTimers();
  clearViewerCache();
});

describe("viewerCache", () => {
  it("scopes every identity dimension: Profile, Reveal state and device role", () => {
    const identity = viewerIdentityKey(base);
    const others = [
      { ...base, profileID: "p2" },
      { ...base, revealed: true },
      { ...base, deviceRole: "manager" },
      { ...base, profile: "managed" },
    ].map(viewerIdentityKey);

    writeViewerCache(identity, "section:x", ["a"]);

    expect(readViewerCache(identity, "section:x")).toEqual(["a"]);
    for (const other of others) {
      expect(other).not.toBe(identity);
      expect(readViewerCache(other, "section:x")).toBeUndefined();
      expect(viewerCacheEntries(other)).toEqual([]);
    }
  });

  it("never stores or serves anything without a bound identity", () => {
    expect(viewerIdentityKey(null)).toBeNull();
    writeViewerCache(null, "section:x", ["a"]);
    expect(viewerCacheSize()).toBe(0);
    expect(readViewerCache(null, "section:x")).toBeUndefined();
    expect(viewerCacheEntries(null)).toEqual([]);
  });

  it("is bounded and evicts the least recently used entry first", () => {
    const identity = viewerIdentityKey(base);
    for (let i = 0; i < VIEWER_CACHE_MAX_ENTRIES; i++) writeViewerCache(identity, `k${i}`, i);
    // Touch the oldest so k1 becomes the eviction candidate.
    expect(readViewerCache(identity, "k0")).toBe(0);
    writeViewerCache(identity, "overflow", "x");

    expect(viewerCacheSize()).toBe(VIEWER_CACHE_MAX_ENTRIES);
    expect(readViewerCache(identity, "k0")).toBe(0);
    expect(readViewerCache(identity, "k1")).toBeUndefined();
    expect(readViewerCache(identity, "overflow")).toBe("x");
  });

  it("deletes one entry and clears every identity at once", () => {
    const a = viewerIdentityKey(base);
    const b = viewerIdentityKey({ ...base, revealed: true });
    writeViewerCache(a, "one", 1);
    writeViewerCache(a, "two", 2);
    writeViewerCache(b, "one", 3);

    deleteViewerCache(a, "one");
    expect(readViewerCache(a, "one")).toBeUndefined();
    expect(viewerCacheEntries(a)).toEqual([["two", 2]]);

    clearViewerCache();
    expect(viewerCacheSize()).toBe(0);
    expect(readViewerCache(b, "one")).toBeUndefined();
  });
});

describe("viewer cache clear listeners (CORE-2993)", () => {
  it("runs each listener on a clear until it unsubscribes", () => {
    let runs = 0;
    const stop = onViewerCacheClear(() => {
      runs += 1;
    });
    clearViewerCache();
    expect(runs).toBe(1);
    stop();
    clearViewerCache();
    expect(runs).toBe(1);
  });
});

describe("viewerCache freshness and request deduplication", () => {
  it("caps retained entries at 256", () => {
    expect(VIEWER_CACHE_MAX_ENTRIES).toBe(256);
    expect(VIEWER_CACHE_STALE_MS).toBe(30_000);
  });

  it("tracks write timestamps for freshness without resetting age on reads", () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-15T00:00:00Z"));
    const identity = viewerIdentityKey(base);

    expect(isViewerCacheFresh(null, "k")).toBe(false);
    expect(isViewerCacheFresh(identity, "k")).toBe(false);

    writeViewerCache(identity, "k", "v1");
    expect(isViewerCacheFresh(identity, "k")).toBe(true);

    vi.advanceTimersByTime(VIEWER_CACHE_STALE_MS - 1);
    expect(readViewerCache(identity, "k")).toBe("v1");
    expect(isViewerCacheFresh(identity, "k")).toBe(true);

    vi.advanceTimersByTime(1);
    expect(isViewerCacheFresh(identity, "k")).toBe(false);
    expect(isViewerCacheFresh(identity, "k", VIEWER_CACHE_STALE_MS + 1000)).toBe(true);

    writeViewerCache(identity, "k", "v2");
    expect(isViewerCacheFresh(identity, "k")).toBe(true);
  });

  it("deduplicates concurrent in-flight requests per (identity, key) and cleans up on settle", async () => {
    const a = viewerIdentityKey(base);
    const b = viewerIdentityKey({ ...base, profileID: "p2" });

    let resolveA!: (value: string) => void;
    const fetcherA = vi.fn(
      () =>
        new Promise<string>((resolve) => {
          resolveA = resolve;
        }),
    );
    const fetcherB = vi.fn(async () => "from-b");

    const p1 = dedupeViewerRequest(a, "media:1", fetcherA);
    const p2 = dedupeViewerRequest(a, "media:1", fetcherA);
    const pB = dedupeViewerRequest(b, "media:1", fetcherB);

    expect(p1).toBe(p2);
    expect(pB).not.toBe(p1);
    expect(fetcherA).toHaveBeenCalledTimes(1);
    expect(fetcherB).toHaveBeenCalledTimes(1);

    resolveA("from-a");
    await expect(p1).resolves.toBe("from-a");
    await expect(p2).resolves.toBe("from-a");
    await expect(pB).resolves.toBe("from-b");

    // Cleaned up on settle: a subsequent call invokes fetcherA again.
    const fetcherA2 = vi.fn(async () => "from-a-2");
    await expect(dedupeViewerRequest(a, "media:1", fetcherA2)).resolves.toBe("from-a-2");
    expect(fetcherA2).toHaveBeenCalledTimes(1);
  });

  it("cleans up on rejection and clears in-flight entries on clearViewerCache", async () => {
    const identity = viewerIdentityKey(base);
    const failing = vi.fn(async () => {
      throw new Error("boom");
    });

    await expect(dedupeViewerRequest(identity, "k", failing)).rejects.toThrow("boom");

    let resolveFirst!: (v: string) => void;
    const first = vi.fn(
      () =>
        new Promise<string>((resolve) => {
          resolveFirst = resolve;
        }),
    );
    const firstPromise = dedupeViewerRequest(identity, "k", first);

    clearViewerCache();

    let resolveSecond!: (v: string) => void;
    const second = vi.fn(
      () =>
        new Promise<string>((resolve) => {
          resolveSecond = resolve;
        }),
    );
    const secondPromise = dedupeViewerRequest(identity, "k", second);
    const secondJoined = dedupeViewerRequest(identity, "k", second);

    expect(secondPromise).not.toBe(firstPromise);
    expect(secondJoined).toBe(secondPromise);
    expect(second).toHaveBeenCalledTimes(1);

    // Settling the cleared first promise must not remove the new in-flight entry.
    resolveFirst("old");
    await expect(firstPromise).resolves.toBe("old");
    expect(dedupeViewerRequest(identity, "k", second)).toBe(secondPromise);

    resolveSecond("new");
    await expect(secondPromise).resolves.toBe("new");
  });

  it("does not share requests when identity is null", async () => {
    const fetcher = vi.fn(async () => "ok");
    const p1 = dedupeViewerRequest(null, "k", fetcher);
    const p2 = dedupeViewerRequest(null, "k", fetcher);
    expect(p1).not.toBe(p2);
    expect(fetcher).toHaveBeenCalledTimes(2);
    await Promise.all([p1, p2]);
  });
});
