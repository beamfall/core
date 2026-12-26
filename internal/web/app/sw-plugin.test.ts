import { runInNewContext } from "node:vm";
import { describe, expect, it, vi } from "vitest";
import { renderShellServiceWorker } from "./sw-plugin";

type ExtendableEvent = {
  waitUntil(promise: Promise<unknown>): void;
};

type FetchEvent = {
  request: Request;
  waitUntil(promise: Promise<unknown>): void;
  respondWith(promise: Promise<unknown>): void;
};

type WorkerHandlers = {
  activate?: (event: ExtendableEvent) => void;
  fetch?: (event: FetchEvent) => void;
  install?: (event: ExtendableEvent) => void;
  message?: (event: ExtendableEvent & { data: unknown }) => void;
  push?: (event: ExtendableEvent & { data: { json(): unknown } }) => void;
  notificationclick?: (
    event: ExtendableEvent & {
      notification: { data: unknown; close(): void };
    },
  ) => void;
};

function cacheName(source: string): string {
  const match = source.match(/const CACHE = CACHE_PREFIX \+ "([^"]+)"/);
  if (!match?.[1]) throw new Error("generated worker has no cache version");
  return `beamfall-shell-${match[1]}`;
}

function workerSource(indexSource: string): string {
  return renderShellServiceWorker("/web/", [
    { fileName: "assets/app.js", source: "app bytes" },
    { fileName: "index.html", source: indexSource },
  ]);
}

describe("Beamfall shell service worker", () => {
  it("shows an opaque push and opens only its authenticated inbox link", async () => {
    const handlers: WorkerHandlers = {};
    const showNotification = vi.fn().mockResolvedValue(undefined);
    const openWindow = vi.fn().mockResolvedValue(undefined);
    runInNewContext(workerSource("index"), {
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        registration: { showNotification },
        clients: { openWindow },
      },
    });

    const waitUntil = vi.fn();
    const eventId = "ABCDEFGHIJKLMNOPQRSTUVWXYZ";
    handlers.push?.({
      waitUntil,
      data: { json: () => ({ type: "subscription-new", eventId, title: "Private" }) },
    });
    expect(showNotification).toHaveBeenCalledExactlyOnceWith("Beamfall", {
      tag: eventId,
      data: { eventId },
    });
    const close = vi.fn();
    handlers.notificationclick?.({ waitUntil, notification: { close, data: { eventId } } });
    expect(close).toHaveBeenCalledOnce();
    expect(openWindow).toHaveBeenCalledExactlyOnceWith(`/web/notifications?eventId=${eventId}`);

    handlers.push?.({
      waitUntil,
      data: { json: () => ({ type: "subscription-new", eventId: "../admin" }) },
    });
    expect(showNotification).toHaveBeenCalledOnce();
    handlers.push?.({ waitUntil, data: { json: () => ({ type: "unsupported", eventId }) } });
    expect(showNotification).toHaveBeenCalledOnce();
    for (const type of [
      "access_request",
      "extension_request",
      "message",
      "event",
      "watchlist-arrival",
      "watch-party-invite",
      "watch-party-request",
      "item-report",
      "system",
    ]) {
      showNotification.mockClear();
      handlers.push?.({
        waitUntil,
        data: { json: () => ({ type, eventId, title: "Private", body: "Secret" }) },
      });
      expect(showNotification).toHaveBeenCalledExactlyOnceWith("Beamfall", {
        tag: eventId,
        data: { eventId },
      });
    }
  });

  it("changes cache names when bytes change behind the same filenames", () => {
    expect(cacheName(workerSource("first bytes"))).not.toBe(
      cacheName(workerSource("changed bytes")),
    );
  });

  it("deletes only stale owned caches during activation", async () => {
    const source = workerSource("index bytes");
    const current = cacheName(source);
    const stale = "beamfall-shell-stale";
    const unrelated = "another-app-cache";
    const similarlyNamed = "beamfall-shells-unrelated";
    const deleted: string[] = [];
    const handlers: WorkerHandlers = {};
    let activation: Promise<unknown> | undefined;

    runInNewContext(source, {
      URL,
      caches: {
        delete: async (key: string) => {
          deleted.push(key);
          return true;
        },
        keys: async () => [current, stale, unrelated, similarlyNamed],
      },
      fetch: vi.fn(),
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn().mockResolvedValue(undefined) },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn(),
      },
    });

    handlers.activate?.({
      waitUntil(promise) {
        activation = promise;
      },
    });
    await activation;

    expect(deleted).toEqual([stale]);
  });

  it("serves a navigation from the network ahead of a cached shell", async () => {
    const source = workerSource("index bytes");
    const handlers: WorkerHandlers = {};
    const staleShell = new Response("previous build shell");
    const freshShell = new Response("current build shell");
    const match = vi.fn().mockResolvedValue(staleShell);
    const networkFetch = vi.fn().mockResolvedValue(freshShell);
    let response: Promise<unknown> | undefined;

    runInNewContext(source, {
      Response,
      URL,
      caches: { match },
      fetch: networkFetch,
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn() },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn(),
      },
    });

    const request = new Request("https://beamfall.test/web/manage/libraries");
    Object.defineProperty(request, "mode", { value: "navigate" });
    handlers.fetch?.({
      request,
      waitUntil: vi.fn(),
      respondWith(promise) {
        response = promise;
      },
    });

    await expect(response).resolves.toBe(freshShell);
    expect(networkFetch).toHaveBeenCalledWith(request);
    expect(match).not.toHaveBeenCalled();
  });

  it("precaches current assets and serves the app shell offline", async () => {
    const source = workerSource("index bytes");
    const handlers: WorkerHandlers = {};
    const cachedShell = new Response("offline shell");
    const addAll = vi.fn().mockResolvedValue(undefined);
    const match = vi.fn().mockResolvedValue(cachedShell);
    const networkFetch = vi.fn().mockRejectedValue(new Error("offline"));
    let installation: Promise<unknown> | undefined;
    let response: Promise<unknown> | undefined;

    runInNewContext(source, {
      Response,
      URL,
      caches: {
        match,
        open: vi.fn().mockResolvedValue({ addAll }),
      },
      fetch: networkFetch,
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn() },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn().mockResolvedValue(undefined),
      },
    });

    handlers.install?.({
      waitUntil(promise) {
        installation = promise;
      },
    });
    await installation;
    expect(addAll).toHaveBeenCalledWith(["/web/assets/app.js", "/web/index.html"]);

    const request = new Request("https://beamfall.test/web/deep/link");
    Object.defineProperty(request, "mode", { value: "navigate" });
    handlers.fetch?.({
      request,
      waitUntil: vi.fn(),
      respondWith(promise) {
        response = promise;
      },
    });

    await expect(response).resolves.toBe(cachedShell);
    expect(networkFetch).toHaveBeenCalledWith(request);
    expect(match).toHaveBeenCalledWith("/web/index.html");
  });

  it("stores fetched lazy /assets/ chunks and skips other responses", async () => {
    const source = workerSource("index bytes");
    const handlers: WorkerHandlers = {};
    const put = vi.fn().mockResolvedValue(undefined);
    const open = vi.fn().mockResolvedValue({ put });
    const basic = (status: number, type = "basic") => {
      const res = new Response("chunk", { status });
      Object.defineProperty(res, "type", { value: type });
      return res;
    };
    const networkFetch = vi.fn();
    const held: Promise<unknown>[] = [];

    runInNewContext(source, {
      Response,
      URL,
      caches: { match: vi.fn().mockResolvedValue(undefined), open },
      fetch: networkFetch,
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn() },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn(),
      },
    });

    const run = async (path: string, res: Response) => {
      networkFetch.mockResolvedValueOnce(res);
      const request = new Request(`https://beamfall.test${path}`);
      let response: Promise<unknown> | undefined;
      handlers.fetch?.({
        request,
        waitUntil(promise) {
          held.push(promise);
        },
        respondWith(promise) {
          response = promise;
        },
      });
      await expect(response).resolves.toBe(res);
      await new Promise((resolve) => setTimeout(resolve, 0));
      return request;
    };

    const request = await run("/web/assets/lazy-Ab3dEf9_.js", basic(200));
    expect(put).toHaveBeenCalledTimes(1);
    expect(put.mock.calls[0]?.[0]).toBe(request);
    // The cache write is held on the event lifetime, not left floating.
    expect(held).toHaveLength(1);

    await run("/web/assets/missing-Ab3dEf9_.js", basic(404));
    await run("/web/assets/redirected-Ab3dEf9_.js", basic(200, "opaque"));
    await run("/web/other.json", basic(200));
    expect(put).toHaveBeenCalledTimes(1);
    expect(held).toHaveLength(1);
  });

  it("caches artwork 200 responses in beamfall-artwork-v1, serves ?v= cache-first, SWRs unversioned, and skips non-cacheable/range/other /api/*", async () => {
    const source = workerSource("index bytes");
    const handlers: WorkerHandlers = {};
    const store = new Map<string, Response>();
    const artworkCache = {
      match: vi.fn(async (req: Request) => store.get(req.url)),
      put: vi.fn(async (req: Request, res: Response) => {
        store.set(req.url, res);
      }),
      delete: vi.fn(async (req: Request | string) => {
        const key = typeof req === "string" ? req : req.url;
        return store.delete(key);
      }),
      keys: vi.fn(async () => [...store.keys()].map((url) => new Request(url))),
    };
    const open = vi.fn(async (name: string) => {
      if (name === "beamfall-artwork-v1") return artworkCache;
      throw new Error(`unexpected cache open: ${name}`);
    });
    const deleteCache = vi.fn().mockResolvedValue(true);
    const networkFetch = vi.fn();

    const basic = (
      body: string,
      status = 200,
      headers: Record<string, string> = {},
      type = "basic",
    ) => {
      const res = new Response(body, { status, headers });
      Object.defineProperty(res, "type", { value: type });
      return res;
    };

    runInNewContext(source, {
      Request,
      Response,
      URL,
      caches: { open, delete: deleteCache },
      fetch: networkFetch,
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn() },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn(),
      },
    });

    const dispatchFetch = async (url: string, headers?: Record<string, string>) => {
      const request = new Request(`https://beamfall.test${url}`, { headers });
      const held: Promise<unknown>[] = [];
      let responded = false;
      let response: Promise<unknown> | undefined;
      handlers.fetch?.({
        request,
        waitUntil(promise) {
          held.push(promise);
        },
        respondWith(promise) {
          responded = true;
          response = promise;
        },
      });
      if (!responded) return { responded: false as const, res: undefined, held };
      const res = (await response) as Response;
      await Promise.all(held);
      return { responded: true as const, res, held };
    };

    // 1. Immutable ?v= media artwork: cache miss -> fetch & store; second hit -> cache-first.
    networkFetch.mockResolvedValueOnce(
      basic("poster-v1", 200, { "Cache-Control": "private, max-age=31536000, immutable" }),
    );
    const first = await dispatchFetch("/api/media/artwork/m1/poster?v=abc&bucket=w320");
    expect(first.responded).toBe(true);
    expect(await first.res?.text()).toBe("poster-v1");
    expect(networkFetch).toHaveBeenCalledTimes(1);
    expect(artworkCache.put).toHaveBeenCalledTimes(1);

    const hit = await dispatchFetch("/api/media/artwork/m1/poster?v=abc&bucket=w320");
    expect(hit.responded).toBe(true);
    expect(await hit.res?.text()).toBe("poster-v1");
    expect(networkFetch).toHaveBeenCalledTimes(1);

    // 2. Unversioned entity artwork: SWR returns cached immediately and revalidates in background.
    networkFetch.mockResolvedValueOnce(basic("entity-old", 200));
    await dispatchFetch("/api/entity/artwork/e1/poster?bucket=w320");
    expect(networkFetch).toHaveBeenCalledTimes(2);

    networkFetch.mockResolvedValueOnce(basic("entity-new", 200));
    const swrHit = await dispatchFetch("/api/entity/artwork/e1/poster?bucket=w320");
    expect(await swrHit.res?.text()).toBe("entity-old");
    expect(networkFetch).toHaveBeenCalledTimes(3);
    expect(
      store.get("https://beamfall.test/api/entity/artwork/e1/poster?bucket=w320"),
    ).toBeDefined();
    expect(
      await store.get("https://beamfall.test/api/entity/artwork/e1/poster?bucket=w320")?.text(),
    ).toBe("entity-new");

    // 3. Revalidation returning 401/403/404 evicts the cached entry.
    networkFetch.mockResolvedValueOnce(basic("unauthorized", 401));
    await dispatchFetch("/api/entity/artwork/e1/poster?bucket=w320");
    expect(store.has("https://beamfall.test/api/entity/artwork/e1/poster?bucket=w320")).toBe(false);

    // 4. Skips 401/403/404, 206, opaque, and no-store on miss.
    networkFetch.mockResolvedValueOnce(basic("nope", 401));
    await dispatchFetch("/api/media/artwork/m2/poster?v=1&bucket=w320");
    networkFetch.mockResolvedValueOnce(basic("forbidden", 403));
    await dispatchFetch("/api/media/artwork/m3/poster?v=1&bucket=w320");
    networkFetch.mockResolvedValueOnce(basic("missing", 404));
    await dispatchFetch("/api/media/artwork/m4/poster?v=1&bucket=w320");
    networkFetch.mockResolvedValueOnce(basic("partial", 206));
    await dispatchFetch("/api/media/artwork/m5/poster?v=1&bucket=w320");
    networkFetch.mockResolvedValueOnce(basic("opaque", 200, {}, "opaque"));
    await dispatchFetch("/api/media/artwork/m6/poster?v=1&bucket=w320");
    networkFetch.mockResolvedValueOnce(
      basic("secret", 200, { "Cache-Control": "private, no-store" }),
    );
    await dispatchFetch("/api/media/artwork/m7/poster?v=1&bucket=w320");
    expect(store.size).toBe(1);

    // 5. Range requests and non-artwork /api/* routes pass straight through untouched.
    expect(
      (await dispatchFetch("/api/media/artwork/m1/poster?bucket=w320", { Range: "bytes=0-10" }))
        .responded,
    ).toBe(false);
    expect((await dispatchFetch("/api/graphql")).responded).toBe(false);
    expect((await dispatchFetch("/api/media/hls/m1/master.m3u8")).responded).toBe(false);

    // 6. clear-artwork-cache message deletes beamfall-artwork-v1.
    let cleared: Promise<unknown> | undefined;
    handlers.message?.({
      data: { type: "clear-artwork-cache" },
      waitUntil(promise) {
        cleared = promise;
      },
    });
    await cleared;
    expect(deleteCache).toHaveBeenCalledWith("beamfall-artwork-v1");
  });

  it("evicts oldest artwork cache entries past 300 items", async () => {
    const source = workerSource("index bytes");
    const handlers: WorkerHandlers = {};
    const store = new Map<string, Response>();
    const artworkCache = {
      match: vi.fn(async () => undefined),
      put: vi.fn(async (req: Request, res: Response) => {
        store.set(req.url, res);
      }),
      delete: vi.fn(async (req: Request) => store.delete(req.url)),
      keys: vi.fn(async () => [...store.keys()].map((url) => new Request(url))),
    };

    runInNewContext(source, {
      Request,
      Response,
      URL,
      caches: { open: vi.fn().mockResolvedValue(artworkCache) },
      fetch: vi.fn(async () => {
        const res = new Response("img", { status: 200 });
        Object.defineProperty(res, "type", { value: "basic" });
        return res;
      }),
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn() },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn(),
      },
    });

    for (let i = 0; i < 305; i += 1) {
      const held: Promise<unknown>[] = [];
      let response: Promise<unknown> | undefined;
      handlers.fetch?.({
        request: new Request(
          `https://beamfall.test/api/media/artwork/m${i}/poster?v=1&bucket=w320`,
        ),
        waitUntil(promise) {
          held.push(promise);
        },
        respondWith(promise) {
          response = promise;
        },
      });
      await response;
      await Promise.all(held);
    }

    expect(store.size).toBe(300);
    expect(store.has("https://beamfall.test/api/media/artwork/m0/poster?v=1&bucket=w320")).toBe(
      false,
    );
    expect(store.has("https://beamfall.test/api/media/artwork/m4/poster?v=1&bucket=w320")).toBe(
      false,
    );
    expect(store.has("https://beamfall.test/api/media/artwork/m5/poster?v=1&bucket=w320")).toBe(
      true,
    );
    expect(store.has("https://beamfall.test/api/media/artwork/m304/poster?v=1&bucket=w320")).toBe(
      true,
    );
  });
});
