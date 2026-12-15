const REDUCED_MOTION_QUERY = "(prefers-reduced-motion: reduce)";

/**
 * Whether same-document View Transitions are supported and the user has not
 * requested reduced motion.
 */
export function supportsViewTransitions(): boolean {
  if (typeof document === "undefined" || typeof document.startViewTransition !== "function") {
    return false;
  }
  if (typeof window !== "undefined" && typeof window.matchMedia === "function") {
    if (window.matchMedia(REDUCED_MOTION_QUERY).matches) {
      return false;
    }
  }
  return true;
}

/**
 * Wrap a synchronous or async DOM/navigation update in `document.startViewTransition`
 * when supported and motion is allowed; otherwise execute `fn` directly.
 */
export function withViewTransition(fn: () => void | Promise<void>): void {
  if (!supportsViewTransitions()) {
    void fn();
    return;
  }
  try {
    document.startViewTransition(() => fn());
  } catch {
    void fn();
  }
}
