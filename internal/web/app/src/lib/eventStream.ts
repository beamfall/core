// A kind-agnostic reader for a Server-Sent Events stream.
//
// The browser's EventSource hands a frame that carries an `event: <kind>` line
// only to a listener registered for that exact kind, and never to `onmessage`.
// Core names every event it sends and the set of kinds is open, so a consumer
// that wants "any event" cannot use EventSource. This reader parses the stream
// itself and delivers every frame, with the kind as the event's `type`.

/** The live state of an SSE subscription, surfaced to a connection indicator. */
export type EventStreamState = "live" | "reconnecting";

export interface EventStreamHandlers {
  onEvent: (event: MessageEvent) => void;
  onError?: (err: Event) => void;
  onState?: (state: EventStreamState) => void;
  /** Extra request headers, read again for every connection attempt. */
  headers?: () => Record<string, string>;
  /** A 409 refusal of a connection, with the extra headers it was sent with. */
  onRefused?: (sent: Record<string, string>, status: number, payload: unknown) => void;
  /** Called on 401/403 so the session layer can renew or rebind instead of looping. */
  onAuthError?: (status: number, payload: unknown) => void;
}

const FIRST_RETRY_MS = 1000;
const MAX_RETRY_MS = 30000;

/**
 * The most text the parser holds for one frame: an unterminated line, or the
 * data lines of one frame not yet dispatched. A stream that never ends a line
 * or a frame would otherwise grow the page's memory without bound.
 */
export const MAX_EVENT_FRAME_CHARS = 4 * 1024 * 1024;

/** A frame, or a line within one, grew past MAX_EVENT_FRAME_CHARS. */
export class EventFrameTooLargeError extends Error {
  constructor() {
    super(`event stream frame exceeds ${MAX_EVENT_FRAME_CHARS} characters`);
    this.name = "EventFrameTooLargeError";
  }
}

/** Incremental SSE frame parser (WHATWG HTML §9.2.6); feed it decoded text. */
export function createEventStreamParser(
  onFrame: (frame: { type: string; data: string; lastEventId: string }) => void,
): (chunk: string) => void {
  let buffer = "";
  let type = "";
  let data: string[] = [];
  let dataChars = 0;
  let lastEventId = "";

  const line = (text: string) => {
    if (text === "") {
      if (data.length > 0) onFrame({ type: type || "message", data: data.join("\n"), lastEventId });
      type = "";
      data = [];
      dataChars = 0;
      return;
    }
    if (text.startsWith(":")) return;
    const colon = text.indexOf(":");
    const field = colon === -1 ? text : text.slice(0, colon);
    let value = colon === -1 ? "" : text.slice(colon + 1);
    if (value.startsWith(" ")) value = value.slice(1);
    if (field === "event") type = value;
    else if (field === "data") {
      dataChars += value.length + 1;
      if (dataChars > MAX_EVENT_FRAME_CHARS) throw new EventFrameTooLargeError();
      data.push(value);
    } else if (field === "id" && !value.includes("\0")) lastEventId = value;
  };

  return (chunk) => {
    buffer += chunk;
    for (;;) {
      const match = /\r\n|\n|\r/.exec(buffer);
      // A lone trailing CR may be the first half of a CRLF split across chunks.
      if (!match || (match[0] === "\r" && match.index === buffer.length - 1)) {
        if (buffer.length > MAX_EVENT_FRAME_CHARS) throw new EventFrameTooLargeError();
        return;
      }
      line(buffer.slice(0, match.index));
      buffer = buffer.slice(match.index + match[0].length);
    }
  };
}

/**
 * Open `url` as an SSE stream and deliver every frame, whatever its kind.
 * Reconnects with capped backoff, resuming from the last event id, until the
 * returned function is called.
 */
export function openEventStream(url: string, handlers: EventStreamHandlers): () => void {
  if (typeof fetch === "undefined" || typeof AbortController === "undefined") return () => {};
  const controller = new AbortController();
  const { signal } = controller;
  let lastEventId = "";
  let retryMs = FIRST_RETRY_MS;

  const readOnce = async (signal: AbortSignal): Promise<boolean> => {
    const extra = handlers.headers?.() ?? {};
    const headers: Record<string, string> = { ...extra, Accept: "text/event-stream" };
    if (lastEventId) headers["Last-Event-ID"] = lastEventId;
    const response = await fetch(url, {
      credentials: "include",
      cache: "no-store",
      headers,
      signal,
    });
    if (signal.aborted) return false;
    if (response.status === 409 && handlers.onRefused) {
      const payload = await response.json().catch(() => undefined);
      if (signal.aborted) return false;
      handlers.onRefused(extra, response.status, payload);
    }
    if ((response.status === 401 || response.status === 403) && handlers.onAuthError) {
      const payload = await response.json().catch(() => undefined);
      if (signal.aborted) return false;
      handlers.onAuthError(response.status, payload);
      throw new Error(`event stream unauthorized (${response.status})`);
    }
    const contentType = response.headers.get("content-type") ?? "";
    if (!response.ok || !response.body || !contentType.includes("text/event-stream")) {
      throw new Error(`event stream unavailable (${response.status})`);
    }
    handlers.onState?.("live");
    retryMs = FIRST_RETRY_MS;
    const feed = createEventStreamParser((frame) => {
      // The server answers a cursor it no longer retains with this id-less
      // frame and closes; resending that cursor would only repeat the refusal.
      if (frame.type === "client.fullRefresh") lastEventId = "";
      else if (frame.lastEventId) lastEventId = frame.lastEventId;
      handlers.onEvent(
        new MessageEvent(frame.type, { data: frame.data, lastEventId: frame.lastEventId }),
      );
    });
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) return true;
        feed(decoder.decode(value, { stream: true }));
      }
    } catch (error) {
      // A frame the reader refused, or a consumer that threw, leaves the
      // response open; the reconnect would otherwise stack a second stream.
      await reader.cancel(error).catch(() => {});
      throw error;
    }
  };

  const run = async () => {
    while (!signal.aborted) {
      try {
        const shouldContinue =
          import.meta.env.DEV &&
          typeof navigator !== "undefined" &&
          typeof navigator.locks?.query === "function"
            ? await previewStreamTurn(navigator.locks, signal, readOnce)
            : await readOnce(signal);
        if (shouldContinue === "yield") continue;
        if (!shouldContinue) return;
      } catch {
        // Fall through to the reconnect below; an abort ends the loop.
      }
      if (signal.aborted) return;
      handlers.onError?.(new Event("error"));
      handlers.onState?.("reconnecting");
      await new Promise<void>((resolve) => {
        const wake = () => {
          clearTimeout(timer);
          signal.removeEventListener("abort", wake);
          resolve();
        };
        const timer = setTimeout(wake, retryMs);
        signal.addEventListener("abort", wake, { once: true });
      });
      retryMs = Math.min(retryMs * 2, MAX_RETRY_MS);
    }
  };
  void run();

  return () => controller.abort();
}

// Vite serves HTTP/1.1. Six long-lived requests across tabs can occupy every
// browser connection, including the ones needed to sync or start playback.
// Coordinate capacity only. Each reader keeps its own credentials and cursor.
const previewSlots = ["beamfall.events.1", "beamfall.events.2", "beamfall.events.3"];

async function previewStreamTurn(
  locks: LockManager,
  signal: AbortSignal,
  read: (turn: AbortSignal) => Promise<boolean>,
): Promise<boolean | "yield"> {
  const { held = [], pending = [] } = await locks.query();
  const requests = [...held, ...pending];
  const load = (slot: string) => requests.filter((lock) => lock.name === slot).length;
  const slot = [...previewSlots].sort((a, b) => load(a) - load(b))[0];
  return locks.request(slot, { signal }, async () => {
    const turn = new AbortController();
    const timer = setInterval(async () => {
      const snapshot = await locks.query().catch(() => null);
      if (snapshot?.pending?.some((lock) => lock.name === slot)) turn.abort();
    }, 5000);
    try {
      return await read(AbortSignal.any([signal, turn.signal]));
    } catch (error) {
      if (turn.signal.aborted && !signal.aborted) return "yield" as const;
      throw error;
    } finally {
      clearInterval(timer);
    }
  });
}
