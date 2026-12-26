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

  it("never caches /api/*/artwork/* or other /api/* requests and clears legacy artwork caches on activate", async () => {
    const source = workerSource("index bytes");
    const handlers: WorkerHandlers = {};
    const deleted: string[] = [];
    const open = vi.fn();
    const fetchMock = vi.fn();

    runInNewContext(source, {
      URL,
      caches: {
        delete: async (key: string) => {
          deleted.push(key);
          return true;
        },
        keys: async () => [cacheName(source), "beamfall-artwork-v1", "unrelated-cache"],
        open,
      },
      fetch: fetchMock,
      self: {
        addEventListener: <K extends keyof WorkerHandlers>(type: K, handler: WorkerHandlers[K]) => {
          handlers[type] = handler;
        },
        clients: { claim: vi.fn().mockResolvedValue(undefined) },
        location: { origin: "https://beamfall.test" },
        skipWaiting: vi.fn(),
      },
    });

    let activation: Promise<unknown> | undefined;
    handlers.activate?.({
      waitUntil: (p) => {
        activation = p;
      },
    });
    await activation;
    expect(deleted).toEqual(["beamfall-artwork-v1"]);

    for (const path of [
      "/api/media/artwork/media-alpha/poster?v=1",
      "/api/entity/artwork/entity-1/poster",
      "/api/graphql",
    ]) {
      const respondWith = vi.fn();
      handlers.fetch?.({
        request: new Request(`https://beamfall.test${path}`, { method: "GET" }),
        waitUntil: vi.fn(),
        respondWith,
      });
      expect(respondWith).not.toHaveBeenCalled();
    }
    expect(open).not.toHaveBeenCalled();
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
