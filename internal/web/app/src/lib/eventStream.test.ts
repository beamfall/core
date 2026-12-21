import { afterEach, describe, expect, it, vi } from "vitest";
import {
  createEventStreamParser,
  EventFrameTooLargeError,
  MAX_EVENT_FRAME_CHARS,
  openEventStream,
} from "./eventStream";

function streamResponse(chunks: string[], status = 200): Response {
  const encoder = new TextEncoder();
  const body = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(encoder.encode(chunk));
      controller.close();
    },
  });
  return new Response(body, { status, headers: { "content-type": "text/event-stream" } });
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("createEventStreamParser", () => {
  it("delivers named frames, multi-line data and frames split across chunks", () => {
    const frames: { type: string; data: string; lastEventId: string }[] = [];
    const feed = createEventStreamParser((frame) => frames.push(frame));
    feed(": keepalive\n\nid: 7\nevent: client.inval");
    feed('idate\ndata: {"a":1}\r');
    feed("\n\r\ndata: one\ndata: two\n\nevent: ignored-without-data\n\n");
    expect(frames).toEqual([
      { type: "client.invalidate", data: '{"a":1}', lastEventId: "7" },
      { type: "message", data: "one\ntwo", lastEventId: "7" },
    ]);
  });
});

describe("createEventStreamParser limits", () => {
  it("refuses a line that never ends instead of buffering it forever", () => {
    const feed = createEventStreamParser(() => {});
    const piece = "x".repeat(1024 * 1024);
    feed("data: ");
    for (let sent = 0; sent < MAX_EVENT_FRAME_CHARS - piece.length; sent += piece.length) {
      feed(piece);
    }
    expect(() => {
      feed(piece);
      feed(piece);
    }).toThrow(EventFrameTooLargeError);
  });

  it("refuses a frame whose data lines never reach a blank line", () => {
    const feed = createEventStreamParser(() => {});
    const line = `data: ${"y".repeat(1023)}\n`;
    expect(() => {
      for (let sent = 0; sent <= MAX_EVENT_FRAME_CHARS; sent += 1024) feed(line);
    }).toThrow(EventFrameTooLargeError);
  });
});

describe("openEventStream", () => {
  it("closes the response when a frame is refused or the consumer throws", async () => {
    vi.useFakeTimers();
    const cancelled: unknown[] = [];
    const openStream = (chunk: string) =>
      new Response(
        new ReadableStream<Uint8Array>({
          start(controller) {
            controller.enqueue(new TextEncoder().encode(chunk));
          },
          cancel(reason) {
            cancelled.push(reason);
          },
        }),
        { status: 200, headers: { "content-type": "text/event-stream" } },
      );
    const fetchMock = vi
      .fn<(url: string, init: RequestInit) => Promise<Response>>()
      .mockResolvedValueOnce(openStream("event: a\ndata: 1\n\n"))
      .mockResolvedValue(new Response("", { status: 503 }));
    vi.stubGlobal("fetch", fetchMock);
    const close = openEventStream("/api/events", {
      onEvent: () => {
        throw new Error("consumer bug");
      },
    });
    await vi.advanceTimersByTimeAsync(0);
    close();
    expect(cancelled).toHaveLength(1);
  });

  it("delivers a named event that EventSource.onmessage would never see", async () => {
    const fetchMock = vi.fn(async (_url: string, _init: RequestInit) =>
      streamResponse(["id: 3\nevent: scan.finished\ndata: {}\n\n"]),
    );
    vi.stubGlobal("fetch", fetchMock);
    const events: MessageEvent[] = [];
    const states: string[] = [];
    const close = openEventStream("/api/events", {
      onEvent: (event) => events.push(event),
      onState: (state) => states.push(state),
    });
    await vi.waitFor(() => expect(states).toContain("reconnecting"));
    close();
    expect(events.map((event) => [event.type, event.data, event.lastEventId])).toEqual([
      ["scan.finished", "{}", "3"],
    ]);
    expect(states.slice(0, 2)).toEqual(["live", "reconnecting"]);
    expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({ credentials: "include" });
  });

  it("reconnects from the last event id and stops once closed", async () => {
    vi.useFakeTimers();
    const fetchMock = vi
      .fn<(url: string, init: RequestInit) => Promise<Response>>()
      .mockResolvedValueOnce(streamResponse(["id: 9\nevent: a\ndata: 1\n\n"]))
      .mockResolvedValue(streamResponse(["id: 10\nevent: b\ndata: 2\n\n"]));
    vi.stubGlobal("fetch", fetchMock);
    const kinds: string[] = [];
    const errors: Event[] = [];
    const close = openEventStream("/api/events", {
      onEvent: (event) => kinds.push(event.type),
      onError: (err) => errors.push(err),
    });
    await vi.advanceTimersByTimeAsync(1000);
    expect(kinds).toEqual(["a", "b"]);
    expect(errors.length).toBeGreaterThan(0);
    expect((fetchMock.mock.calls[1]?.[1].headers as Record<string, string>)["Last-Event-ID"]).toBe(
      "9",
    );
    close();
    const calls = fetchMock.mock.calls.length;
    await vi.advanceTimersByTimeAsync(120000);
    expect(fetchMock.mock.calls.length).toBe(calls);
  });

  it("drops a cursor the server refused, and keeps one across an id-less frame", async () => {
    vi.useFakeTimers();
    const fetchMock = vi
      .fn<(url: string, init: RequestInit) => Promise<Response>>()
      .mockResolvedValueOnce(streamResponse(["id: 9\nevent: a\ndata: 1\n\n"]))
      .mockResolvedValueOnce(streamResponse(["event: note\ndata: 2\n\n"]))
      .mockResolvedValueOnce(streamResponse(["event: client.fullRefresh\ndata: {}\n\n"]))
      .mockResolvedValue(streamResponse([]));
    vi.stubGlobal("fetch", fetchMock);
    const close = openEventStream("/api/events", { onEvent: () => {} });
    await vi.advanceTimersByTimeAsync(8000);
    close();
    const cursor = (call: number) =>
      (fetchMock.mock.calls[call]?.[1].headers as Record<string, string>)["Last-Event-ID"];
    expect(cursor(1)).toBe("9");
    expect(cursor(2)).toBe("9");
    expect(cursor(3)).toBeUndefined();
  });

  it("leaves no abort listener behind after each retry wait", async () => {
    vi.useFakeTimers();
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => new Response("no", { status: 503 })),
    );
    const added = vi.spyOn(AbortSignal.prototype, "addEventListener");
    const removed = vi.spyOn(AbortSignal.prototype, "removeEventListener");
    const close = openEventStream("/api/events", { onEvent: () => {} });
    await vi.advanceTimersByTimeAsync(7500);
    const waits = added.mock.calls.filter(([kind]) => kind === "abort").length;
    const dropped = removed.mock.calls.filter(([kind]) => kind === "abort").length;
    expect(waits).toBeGreaterThanOrEqual(3);
    // Only the wait still in flight may hold a listener.
    expect(waits - dropped).toBeLessThanOrEqual(1);
    close();
    added.mockRestore();
    removed.mockRestore();
  });

  it("treats a non-stream response as a failed connection", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(
        async () =>
          new Response("{}", { status: 200, headers: { "content-type": "application/json" } }),
      ),
    );
    const states: string[] = [];
    const onEvent = vi.fn();
    const close = openEventStream("/api/events", {
      onEvent,
      onState: (state) => states.push(state),
    });
    await vi.waitFor(() => expect(states).toEqual(["reconnecting"]));
    close();
    expect(onEvent).not.toHaveBeenCalled();
  });

  it("invokes onAuthError and retries with backoff on 401/403", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(
      async () =>
        new Response(JSON.stringify({ message: "unauthorized" }), {
          status: 401,
          headers: { "content-type": "application/json" },
        }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const onAuthError = vi.fn();
    const onState = vi.fn();
    const close = openEventStream("/api/events", {
      onEvent: () => {},
      onState,
      onAuthError,
    });
    await vi.waitFor(() =>
      expect(onAuthError).toHaveBeenCalledWith(401, { message: "unauthorized" }),
    );
    expect(onState).toHaveBeenCalledWith("reconnecting");
    await vi.advanceTimersByTimeAsync(1000);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    close();
  });

  it("suppresses onAuthError and onRefused when closed while reading the error body", async () => {
    let releaseAuthJson!: (value: unknown) => void;
    let releaseRefusedJson!: (value: unknown) => void;
    const authResponse = {
      status: 401,
      ok: false,
      headers: new Headers({ "content-type": "application/json" }),
      json: () =>
        new Promise((resolve) => {
          releaseAuthJson = resolve;
        }),
    } as unknown as Response;
    const refusedResponse = {
      status: 409,
      ok: false,
      headers: new Headers({ "content-type": "application/json" }),
      json: () =>
        new Promise((resolve) => {
          releaseRefusedJson = resolve;
        }),
    } as unknown as Response;

    vi.stubGlobal(
      "fetch",
      vi.fn(async () => authResponse),
    );
    const onAuthError = vi.fn();
    const closeAuth = openEventStream("/api/events", { onEvent: () => {}, onAuthError });
    await vi.waitFor(() => expect(releaseAuthJson).toBeTypeOf("function"));
    closeAuth();
    releaseAuthJson({ message: "unauthorized" });
    await Promise.resolve();
    await Promise.resolve();
    expect(onAuthError).not.toHaveBeenCalled();

    vi.stubGlobal(
      "fetch",
      vi.fn(async () => refusedResponse),
    );
    const onRefused = vi.fn();
    const closeRefused = openEventStream("/api/events", { onEvent: () => {}, onRefused });
    await vi.waitFor(() => expect(releaseRefusedJson).toBeTypeOf("function"));
    closeRefused();
    releaseRefusedJson({ reason: "PROFILE_MISMATCH" });
    await Promise.resolve();
    await Promise.resolve();
    expect(onRefused).not.toHaveBeenCalled();
  });
});

it("leaves capacity for profile reads and yields a busy preview slot without losing the cursor", async () => {
  vi.useFakeTimers();
  let active = "";
  let waiting = false;
  const query = vi.fn(async () => ({
    held: [{ name: "beamfall.events.1" }, { name: "beamfall.events.2" }],
    pending: waiting ? [{ name: active }] : [],
  }));
  const request = vi.fn(async (name: string, _opts: unknown, run: () => Promise<unknown>) => {
    active = name;
    return run();
  });
  vi.stubGlobal("navigator", { locks: { query, request } });
  const cursors: (string | null)[] = [];
  const onError = vi.fn();
  const fetcher = vi.fn(async (_url: string, init: RequestInit) => {
    cursors.push(new Headers(init.headers).get("Last-Event-ID"));
    return new Response(
      new ReadableStream({
        start(controller) {
          controller.enqueue(new TextEncoder().encode("id: 17\ndata: ready\n\n"));
          init.signal?.addEventListener("abort", () => controller.error(new Error("aborted")));
        },
      }),
      { headers: { "content-type": "text/event-stream" } },
    );
  });
  vi.stubGlobal("fetch", fetcher);
  const stop = openEventStream("/api/events", { onEvent: vi.fn(), onError });
  try {
    await vi.advanceTimersByTimeAsync(5100);
    expect(active).toBe("beamfall.events.3");
    expect(cursors).toEqual([null]);
    waiting = true;
    await vi.advanceTimersByTimeAsync(5100);
    expect(cursors).toEqual([null, "17"]);
    expect(onError).not.toHaveBeenCalled();
  } finally {
    stop();
  }
});
