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
