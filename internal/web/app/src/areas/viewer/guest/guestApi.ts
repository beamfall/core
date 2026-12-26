import type { PlaybackInfo, PlaybackTrackChoice } from "../lib/playback";

// The guest's HTTP client for one guest link (CORE-5112). A guest has no
// account, device or cookies: the link's password buys a credential that every
// later call sends in the X-Beamfall-Guest header. The credential lives in
// sessionStorage under its link, so a reload keeps working and a closed tab
// forgets it. It is never logged, put in a URL or given to a Cast receiver.

const GUEST_HEADER = "X-Beamfall-Guest";
const LINK_HEADER = "X-Beamfall-Guest-Link";

export interface GuestItem {
  mediaID: string;
  title: string;
  /** What the item sits in, such as a season's title. */
  group?: string;
  ordinal?: number;
  durationSeconds: number;
  mediaClass: string;
}

export interface GuestView {
  title: string;
  kind: "media" | "entity";
  expiresAt: string;
  items: GuestItem[];
}

export type GuestErrorKind =
  | "refused" // 401: wrong password, or the link has ended
  | "in-use" // 409: every viewer place is taken
  | "not-available" // 404
  | "throttled" // 429
  | "busy" // 503
  | "failed"; // anything else, including offline

export class GuestError extends Error {
  constructor(
    readonly kind: GuestErrorKind,
    /** From a 429's Retry-After. */
    readonly retryAfterSeconds = 0,
  ) {
    super(`guest request failed: ${kind}`);
    this.name = "GuestError";
  }
}

const KIND_BY_STATUS: Record<number, GuestErrorKind> = {
  401: "refused",
  404: "not-available",
  409: "in-use",
  429: "throttled",
  503: "busy",
};

// The wait to show when a 429 names none.
const DEFAULT_RETRY_SECONDS = 60;

// The link this page was opened with. Every call names it, because the server's
// relay answers only calls that belong to a link it verified, and these calls
// send no cookies: an admin's own session must never ride along.
function pageLink(): string {
  return /\/guest\/([\w-]+)\/?$/.exec(window.location.pathname)?.[1] ?? "";
}

// A server or proxy that stops answering must not leave the page waiting.
// Working out how to play a title can take longer than the rest.
const DEADLINE_MS = 30_000;
const PLAYBACK_DEADLINE_MS = 60_000;

// Joined by hand: AbortSignal.any is missing on phones a guest may still use.
function withDeadline(signal: AbortSignal | undefined, ms: number): AbortSignal {
  const deadline = AbortSignal.timeout(ms);
  if (!signal) return deadline;
  const joined = new AbortController();
  for (const source of [signal, deadline]) {
    if (source.aborted) joined.abort(source.reason);
    source.addEventListener("abort", () => joined.abort(source.reason), { once: true });
  }
  return joined.signal;
}

async function send(
  path: string,
  token: string | null,
  {
    body,
    signal,
    keepalive,
    deadlineMs = DEADLINE_MS,
  }: { body?: unknown; signal?: AbortSignal; keepalive?: boolean; deadlineMs?: number } = {},
): Promise<Response> {
  const headers: Record<string, string> = { [LINK_HEADER]: pageLink() };
  if (token) headers[GUEST_HEADER] = token;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let response: Response;
  try {
    response = await fetch(path, {
      method: body === undefined ? "GET" : "POST",
      headers,
      credentials: "omit",
      cache: "no-store",
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: withDeadline(signal, deadlineMs),
      keepalive,
    });
  } catch (error) {
    if (signal?.aborted) throw error;
    throw new GuestError("failed");
  }
  if (response.ok) return response;
  const wait = Number(response.headers.get("Retry-After"));
  throw new GuestError(
    KIND_BY_STATUS[response.status] ?? "failed",
    wait > 0 ? Math.ceil(wait) : DEFAULT_RETRY_SECONDS,
  );
}

async function json<T>(response: Response): Promise<T> {
  try {
    return (await response.json()) as T;
  } catch {
    throw new GuestError("failed");
  }
}

/** The kind of a failure, whatever threw it. */
export function guestErrorKind(error: unknown): GuestErrorKind {
  return error instanceof GuestError ? error.kind : "failed";
}

/** Trades the link and its password for the guest credential. */
export async function openGuestLink(link: string, password: string): Promise<string> {
  const response = await send("/api/guest/open", null, { body: { link, password } });
  return (await json<{ token: string }>(response)).token;
}

export async function fetchGuestView(token: string, signal: AbortSignal): Promise<GuestView> {
  return json(await send("/api/guest/view", token, { signal }));
}

export async function fetchGuestPlaybackInfo<T = PlaybackInfo>(
  token: string,
  request: { mediaID: string; capabilityProfile: object } & PlaybackTrackChoice,
  signal?: AbortSignal,
): Promise<T> {
  return json(
    await send("/api/guest/playback-info", token, {
      body: request,
      signal,
      deadlineMs: PLAYBACK_DEADLINE_MS,
    }),
  );
}

/** Keeps (or, with `watching` false, gives up) this guest's viewer place. */
export async function sendGuestHeartbeat(
  token: string,
  mediaID: string,
  watching: boolean,
): Promise<void> {
  // The last beat has to outlive the page it leaves.
  await send("/api/guest/heartbeat", token, { body: { mediaID, watching }, keepalive: !watching });
}

/** The item's poster, or null when it has none. */
export async function fetchGuestPoster(
  token: string,
  mediaID: string,
  signal: AbortSignal,
): Promise<Blob | null> {
  try {
    const path = `/api/guest/artwork/${encodeURIComponent(mediaID)}?slot=poster`;
    return await (await send(path, token, { signal })).blob();
  } catch {
    return null;
  }
}

const storageKey = (link: string) => `beamfall.guestLink.${link}`;

// Storage can be blocked; the link then just asks for its password on a reload.
export function loadGuestToken(link: string): string | null {
  try {
    return sessionStorage.getItem(storageKey(link));
  } catch {
    return null;
  }
}

export function saveGuestToken(link: string, token: string): void {
  try {
    sessionStorage.setItem(storageKey(link), token);
  } catch {
    // Kept in memory for this page only.
  }
}

export function forgetGuestToken(link: string): void {
  try {
    sessionStorage.removeItem(storageKey(link));
  } catch {
    // Nothing was stored.
  }
}
