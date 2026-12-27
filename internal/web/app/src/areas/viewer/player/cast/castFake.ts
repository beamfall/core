import { vi } from "vitest";

// A Cast framework that follows the Web Sender SDK's shape, for tests: no Cast
// device is available to the test suite.

const CHROME_UA =
  "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36";

type Listener = (event: { castState?: string }) => void;

export function fakeCast(
  initialState: string,
  device: { friendlyName?: string; modelName?: string } = { friendlyName: "Lounge screen" },
) {
  const contextListeners = new Map<string, Set<Listener>>();
  const playerListeners = new Set<() => void>();
  const loadMedia = vi.fn(async (_request: unknown) => undefined);
  const session = { loadMedia, getCastDevice: () => device };
  let state = initialState;
  let current: typeof session | null = null;
  const player = {
    isConnected: false,
    isMediaLoaded: false,
    isPaused: true,
    currentTime: 0,
    duration: 0,
  };
  const controller = {
    playOrPause: vi.fn(),
    seek: vi.fn(),
    stop: vi.fn(),
    addEventListener: (_type: string, fn: () => void) => playerListeners.add(fn),
    removeEventListener: (_type: string, fn: () => void) => playerListeners.delete(fn),
  };
  const context = {
    setOptions: vi.fn(),
    getCastState: () => state,
    requestSession: vi.fn(async () => {
      current = session;
      setState("CONNECTED");
      return undefined;
    }),
    getCurrentSession: () => current,
    endCurrentSession: vi.fn(() => {
      current = null;
      setState("NOT_CONNECTED");
    }),
    addEventListener: (type: string, fn: Listener) => {
      const set = contextListeners.get(type) ?? new Set();
      set.add(fn);
      contextListeners.set(type, set);
    },
    removeEventListener: (type: string, fn: Listener) => contextListeners.get(type)?.delete(fn),
  };
  function setState(next: string) {
    state = next;
    for (const fn of contextListeners.get("caststatechanged") ?? []) fn({ castState: next });
  }
  function remoteChange(next: Partial<typeof player>) {
    Object.assign(player, next);
    for (const fn of playerListeners) fn();
  }
  class MediaInfo {
    [key: string]: unknown;
    constructor(
      public contentId: string,
      public contentType: string,
    ) {}
  }
  class LoadRequest {
    [key: string]: unknown;
    constructor(public media: MediaInfo) {}
  }
  class Track {
    [key: string]: unknown;
    constructor(
      public trackId: number,
      public type: string,
    ) {}
  }
  class GenericMediaMetadata {
    [key: string]: unknown;
  }
  const framework = {
    CastContext: { getInstance: () => context },
    CastContextEventType: {
      CAST_STATE_CHANGED: "caststatechanged",
      SESSION_STATE_CHANGED: "sessionstatechanged",
    },
    CastState: {
      NO_DEVICES_AVAILABLE: "NO_DEVICES_AVAILABLE",
      NOT_CONNECTED: "NOT_CONNECTED",
      CONNECTING: "CONNECTING",
      CONNECTED: "CONNECTED",
    },
    SessionState: {},
    RemotePlayer: function RemotePlayer() {
      return player;
    },
    RemotePlayerController: function RemotePlayerController() {
      return controller;
    },
    RemotePlayerEventType: { ANY_CHANGE: "anyChanged" },
  };
  const chromeCast = {
    AutoJoinPolicy: { ORIGIN_SCOPED: "origin_scoped" },
    media: {
      DEFAULT_MEDIA_RECEIVER_APP_ID: "CC1AD845",
      MediaInfo,
      LoadRequest,
      Track,
      GenericMediaMetadata,
      TrackType: { TEXT: "TEXT" },
      TextTrackType: { SUBTITLES: "SUBTITLES", CAPTIONS: "CAPTIONS" },
      StreamType: { BUFFERED: "BUFFERED" },
      HlsSegmentFormat: { FMP4: "fmp4" },
      HlsVideoSegmentFormat: { FMP4: "fmp4" },
    },
  };
  return { framework, chromeCast, context, controller, loadMedia, setState, remoteChange };
}

const win = window as unknown as Record<string, unknown>;
const originalUA = Object.getOwnPropertyDescriptor(window.navigator, "userAgent");

export function installCast(fake: ReturnType<typeof fakeCast> | null, userAgent = CHROME_UA) {
  Object.defineProperty(window, "isSecureContext", { value: true, configurable: true });
  Object.defineProperty(window.navigator, "userAgent", { value: userAgent, configurable: true });
  win.chrome = fake ? { cast: fake.chromeCast } : {};
  win.cast = fake ? { framework: fake.framework } : undefined;
}

export function uninstallCast() {
  delete win.chrome;
  delete win.cast;
  if (originalUA) Object.defineProperty(window.navigator, "userAgent", originalUA);
  else delete (window.navigator as unknown as Record<string, unknown>).userAgent;
  document.head.querySelectorAll("script").forEach((node) => node.remove());
}
