import {
  createContext,
  Fragment,
  type ReactNode,
  useContext,
  useEffect,
  useMemo,
  useRef,
} from "react";
import type { SessionState } from "@/lib/session";
import { SessionContext } from "@/lib/sessionContext";
import { STORY_MANIFEST, STORY_PROFILES, STORY_SESSION } from "./fixtures";
import { createStoryMockFetch, type StoryDataState, type StoryMockHandler } from "./mockApi";

interface StoryDataContextValue {
  active: boolean;
  dataState: StoryDataState;
}

const StoryDataContext = createContext<StoryDataContextValue | null>(null);

/** Read the active Storybook data state when mounted inside StoryDataDecorator. */
export function useStoryDataState(): StoryDataState {
  return useContext(StoryDataContext)?.dataState ?? "populated";
}

/** Whether an ancestor StoryDataDecorator is already installed. */
export function useIsStoryDataDecoratorActive(): boolean {
  return useContext(StoryDataContext)?.active === true;
}

function ensureJsdomGlobals(): void {
  if (typeof globalThis.ResizeObserver === "undefined") {
    globalThis.ResizeObserver = class ResizeObserver {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
  }
  if (typeof globalThis.IntersectionObserver === "undefined") {
    globalThis.IntersectionObserver = class IntersectionObserver {
      readonly root = null;
      readonly rootMargin = "";
      readonly scrollMargin = "";
      readonly thresholds: readonly number[] = [];
      observe() {}
      unobserve() {}
      disconnect() {}
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    };
  }
  if (typeof window !== "undefined" && typeof window.matchMedia !== "function") {
    window.matchMedia = (query: string): MediaQueryList => ({
      matches: false,
      media: query,
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent() {
        return false;
      },
    });
  }
  if (typeof globalThis.EventSource === "undefined") {
    globalThis.EventSource = class StoryEventSource extends EventTarget {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSED = 2;
      readonly CONNECTING = 0;
      readonly OPEN = 1;
      readonly CLOSED = 2;
      readonly url: string;
      readonly withCredentials = false;
      readyState = 1;
      onopen: ((this: EventSource, ev: Event) => unknown) | null = null;
      onmessage: ((this: EventSource, ev: MessageEvent) => unknown) | null = null;
      onerror: ((this: EventSource, ev: Event) => unknown) | null = null;
      constructor(url: string | URL) {
        super();
        this.url = String(url);
      }
      close() {
        this.readyState = 2;
      }
    } as unknown as typeof EventSource;
  }
  if (typeof globalThis.WebSocket === "undefined") {
    globalThis.WebSocket = class StoryWebSocket extends EventTarget {
      static readonly CONNECTING = 0;
      static readonly OPEN = 1;
      static readonly CLOSING = 2;
      static readonly CLOSED = 3;
      readonly CONNECTING = 0;
      readonly OPEN = 1;
      readonly CLOSING = 2;
      readonly CLOSED = 3;
      readonly url: string;
      readonly protocol = "";
      readonly extensions = "";
      readonly bufferedAmount = 0;
      binaryType: BinaryType = "blob";
      readyState = 1;
      onopen: ((this: WebSocket, ev: Event) => unknown) | null = null;
      onmessage: ((this: WebSocket, ev: MessageEvent) => unknown) | null = null;
      onerror: ((this: WebSocket, ev: Event) => unknown) | null = null;
      onclose: ((this: WebSocket, ev: CloseEvent) => unknown) | null = null;
      constructor(url: string | URL) {
        super();
        this.url = String(url);
      }
      send() {}
      close() {
        this.readyState = 3;
      }
    } as unknown as typeof WebSocket;
  }
  if (typeof Element !== "undefined" && typeof Element.prototype.requestFullscreen !== "function") {
    Element.prototype.requestFullscreen = () => Promise.resolve();
  }
  if (typeof document !== "undefined" && typeof document.exitFullscreen !== "function") {
    document.exitFullscreen = () => Promise.resolve();
  }
  if (typeof navigator !== "undefined" && !navigator.mediaDevices) {
    Object.defineProperty(navigator, "mediaDevices", {
      configurable: true,
      value: {
        enumerateDevices: async () => [],
        getUserMedia: async () => {
          throw new DOMException("No media devices in Storybook stub", "NotFoundError");
        },
        addEventListener() {},
        removeEventListener() {},
        dispatchEvent() {
          return false;
        },
      },
    });
  }
  const isJsdom = typeof navigator !== "undefined" && /jsdom/i.test(navigator.userAgent);
  if (isJsdom && typeof HTMLMediaElement !== "undefined") {
    if (!("__storyStubbed" in HTMLMediaElement.prototype.play)) {
      const stubPlay = () => Promise.resolve();
      Object.defineProperty(stubPlay, "__storyStubbed", { value: true });
      HTMLMediaElement.prototype.play = stubPlay;
      HTMLMediaElement.prototype.pause = () => {};
    }
  }
  if (isJsdom && typeof globalThis.Image !== "undefined") {
    const NativeImage = globalThis.Image;
    if (!("__storySvgDecodeStub" in NativeImage)) {
      class StoryJsdomImage {
        decoding = "";
        naturalWidth = 0;
        naturalHeight = 0;
        onload: (() => void) | null = null;
        onerror: (() => void) | null = null;
        private _src = "";
        get src() {
          return this._src;
        }
        set src(url: string) {
          this._src = url;
          if (url.startsWith("data:image/svg+xml")) {
            let decoded = url;
            try {
              decoded = decodeURIComponent(url);
            } catch {
              // ignore malformed encoding
            }
            const widthMatch = /\bwidth="(\d+)"/.exec(decoded);
            const heightMatch = /\bheight="(\d+)"/.exec(decoded);
            this.naturalWidth = widthMatch ? Number(widthMatch[1]) : 1280;
            this.naturalHeight = heightMatch ? Number(heightMatch[1]) : 720;
            queueMicrotask(() => this.onload?.());
          } else if (url) {
            this.naturalWidth = 1280;
            this.naturalHeight = 720;
            queueMicrotask(() => this.onload?.());
          }
        }
      }
      Object.defineProperty(StoryJsdomImage, "__storySvgDecodeStub", { value: true });
      globalThis.Image = StoryJsdomImage as unknown as typeof Image;
    }
  }
}

let baselineOriginalFetch: typeof fetch | undefined;

function getBaselineFetch(): typeof fetch | undefined {
  const current =
    typeof window !== "undefined" && typeof window.fetch === "function"
      ? window.fetch
      : globalThis.fetch;
  if (current && !(current as typeof fetch & { __isStoryMockFetch?: boolean }).__isStoryMockFetch) {
    baselineOriginalFetch = current;
  }
  return baselineOriginalFetch;
}

function installFetch(mockFetch: typeof fetch): () => void {
  const prevGlobal = globalThis.fetch;
  const prevWindow = typeof window !== "undefined" ? window.fetch : undefined;

  globalThis.fetch = mockFetch;
  if (typeof window !== "undefined") {
    window.fetch = mockFetch;
  }

  return () => {
    if (globalThis.fetch === mockFetch) {
      globalThis.fetch = prevGlobal;
    }
    if (typeof window !== "undefined" && window.fetch === mockFetch && prevWindow) {
      window.fetch = prevWindow;
    }
  };
}

export interface StoryDataDecoratorProps {
  dataState?: StoryDataState;
  mockHandlers?: Record<string, StoryMockHandler>;
  children: ReactNode;
}

/**
 * Installs `window.fetch` / `globalThis.fetch` interception for `/api/graphql`
 * and `/api/*` REST routes cleanly on mount and restores the original `fetch`
 * on unmount. Safe in both Storybook browser and `jsdom` Vitest runs.
 */
export function StoryDataDecorator({
  dataState = "populated",
  mockHandlers,
  children,
}: StoryDataDecoratorProps) {
  ensureJsdomGlobals();

  const cleanupRef = useRef<(() => void) | null>(null);
  const installedConfigRef = useRef<{
    dataState: StoryDataState;
    mockHandlers?: Record<string, StoryMockHandler>;
  } | null>(null);

  // Install synchronously before child useEffects fire on the initial render or
  // when dataState / mockHandlers changes.
  if (
    installedConfigRef.current === null ||
    installedConfigRef.current.dataState !== dataState ||
    installedConfigRef.current.mockHandlers !== mockHandlers
  ) {
    cleanupRef.current?.();
    const baseFetch = getBaselineFetch();
    const mockFetch = createStoryMockFetch({
      dataState,
      mockHandlers,
      baseFetch,
    });
    cleanupRef.current = installFetch(mockFetch);
    installedConfigRef.current = { dataState, mockHandlers };
  }

  useEffect(() => {
    // Re-ensure installation if React StrictMode ran a mount -> cleanup -> remount cycle.
    if (!cleanupRef.current) {
      const baseFetch = getBaselineFetch();
      const mockFetch = createStoryMockFetch({
        dataState,
        mockHandlers,
        baseFetch,
      });
      cleanupRef.current = installFetch(mockFetch);
      installedConfigRef.current = { dataState, mockHandlers };
    }
    return () => {
      cleanupRef.current?.();
      cleanupRef.current = null;
      installedConfigRef.current = null;
    };
  }, [dataState, mockHandlers]);

  const contextValue = useMemo<StoryDataContextValue>(
    () => ({ active: true, dataState }),
    [dataState],
  );

  return (
    <StoryDataContext.Provider value={contextValue}>
      <Fragment key={dataState}>{children}</Fragment>
    </StoryDataContext.Provider>
  );
}

/**
 * Lightweight SessionContext provider for Viewer stories that read `useSession()`
 * or `useManifest()`, aligned to the active `StoryDataState`.
 */
export function StorySessionProvider({ children }: { children: ReactNode }) {
  const dataState = useStoryDataState();
  const value = useMemo<SessionState>(
    () => ({
      session: dataState === "loading" ? null : STORY_SESSION,
      manifest:
        dataState === "loading"
          ? null
          : dataState === "empty"
            ? { ...STORY_MANIFEST, libraries: [], navigation: [] }
            : STORY_MANIFEST,
      profiles: dataState === "empty" ? [] : STORY_PROFILES,
      loading: dataState === "loading",
      needsEnroll: false,
      accessEnded: false,
      error: dataState === "error" ? "Simulated session bootstrap error" : null,
      isManager: true,
      revealed: true,
      refresh: async () => {},
      promote: async () => {},
      reveal: async () => true,
      relock: async () => {},
      switchProfile: async () => {},
      refreshProfiles: async () => {},
      refreshSession: async () => {},
    }),
    [dataState],
  );

  return <SessionContext.Provider value={value}>{children}</SessionContext.Provider>;
}
