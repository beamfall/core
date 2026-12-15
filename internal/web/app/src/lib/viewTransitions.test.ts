import { afterEach, describe, expect, it, vi } from "vitest";
import {
  HERO_POSTER_VIEW_TRANSITION_NAME,
  supportsViewTransitions,
  withViewTransition,
} from "./viewTransitions";

describe("viewTransitions", () => {
  const originalStartViewTransition = document.startViewTransition;
  const originalMatchMedia = window.matchMedia;

  afterEach(() => {
    delete document.documentElement.dataset.bfHeroPoster;
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: originalStartViewTransition,
    });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: originalMatchMedia,
    });
    vi.restoreAllMocks();
  });

  it("returns false when document.startViewTransition is unavailable", () => {
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: undefined,
    });
    expect(supportsViewTransitions()).toBe(false);

    const fn = vi.fn();
    withViewTransition(fn);
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("returns false and skips startViewTransition when prefers-reduced-motion: reduce matches", () => {
    const startViewTransition = vi.fn();
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransition,
    });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({
        matches: query === "(prefers-reduced-motion: reduce)",
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    expect(supportsViewTransitions()).toBe(false);
    const fn = vi.fn();
    withViewTransition(fn);
    expect(startViewTransition).not.toHaveBeenCalled();
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("wraps updates in document.startViewTransition when supported and motion is allowed", () => {
    const startViewTransition = vi.fn((cb: () => void) => {
      cb();
      return {} as ViewTransition;
    });
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransition,
    });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({
        matches: false,
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    expect(supportsViewTransitions()).toBe(true);
    const fn = vi.fn();
    withViewTransition(fn);
    expect(startViewTransition).toHaveBeenCalledTimes(1);
    expect(fn).toHaveBeenCalledTimes(1);
  });

  it("passes directional transition types and falls back to callback-only startViewTransition", () => {
    const startViewTransition = vi.fn((arg: unknown) => {
      if (typeof arg === "function") {
        (arg as () => void)();
        return {} as ViewTransition;
      }
      const opts = arg as { update: () => void; types?: string[] };
      opts.update();
      return {} as ViewTransition;
    });
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransition,
    });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({
        matches: false,
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    const forwardFn = vi.fn();
    withViewTransition(forwardFn, { direction: "forward" });
    expect(startViewTransition).toHaveBeenCalledWith(
      expect.objectContaining({ types: ["forward"] }),
    );
    expect(forwardFn).toHaveBeenCalledTimes(1);

    // Simulate a browser where startViewTransition(options) throws TypeError.
    const fallbackStart = vi.fn((arg: unknown) => {
      if (typeof arg !== "function") {
        throw new TypeError("parameter 1 is not of type 'Function'");
      }
      (arg as () => void)();
      return {} as ViewTransition;
    });
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: fallbackStart,
    });

    const backwardFn = vi.fn();
    withViewTransition(backwardFn, { direction: "backward" });
    expect(fallbackStart).toHaveBeenCalledTimes(2);
    expect(backwardFn).toHaveBeenCalledTimes(1);
  });

  it("assigns bf-hero-poster before update, activates destination during update, and cleans up on finish", async () => {
    let resolveFinished!: () => void;
    const finished = new Promise<void>((resolve) => {
      resolveFinished = resolve;
    });
    const poster = document.createElement("div");
    let sourceNameBeforeUpdate = "";
    let sourceNameDuringUpdate = "";
    let rootFlagDuringUpdate: string | undefined;

    const startViewTransition = vi.fn((arg: { update: () => void; types?: string[] }) => {
      sourceNameBeforeUpdate = poster.style.viewTransitionName;
      arg.update();
      return { finished } as unknown as ViewTransition;
    });
    Object.defineProperty(document, "startViewTransition", {
      configurable: true,
      writable: true,
      value: startViewTransition,
    });
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      writable: true,
      value: vi.fn((query: string) => ({
        matches: false,
        media: query,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
      })),
    });

    withViewTransition(
      () => {
        sourceNameDuringUpdate = poster.style.viewTransitionName;
        rootFlagDuringUpdate = document.documentElement.dataset.bfHeroPoster;
      },
      { direction: "forward", heroPoster: poster },
    );

    expect(sourceNameBeforeUpdate).toBe(HERO_POSTER_VIEW_TRANSITION_NAME);
    expect(sourceNameDuringUpdate).toBe("");
    expect(rootFlagDuringUpdate).toBe("1");
    expect(document.documentElement.dataset.bfHeroPoster).toBe("1");

    resolveFinished();
    await finished;
    await Promise.resolve();

    expect(poster.style.viewTransitionName).toBe("");
    expect(document.documentElement.dataset.bfHeroPoster).toBeUndefined();
  });
});
