import { flushSync } from "react-dom";

const REDUCED_MOTION_QUERY = "(prefers-reduced-motion: reduce)";

export type ViewTransitionDirection = "forward" | "backward";

export const HERO_POSTER_VIEW_TRANSITION_NAME = "bf-hero-poster";

export interface ViewTransitionOptions {
  direction?: ViewTransitionDirection;
  heroPoster?: HTMLElement | null;
  onFinish?: () => void;
}

let activeHeroSource: HTMLElement | null = null;

function clearActiveHeroPoster() {
  if (activeHeroSource) {
    activeHeroSource.style.viewTransitionName = "";
    activeHeroSource = null;
  }
  if (typeof document !== "undefined") {
    delete document.documentElement.dataset.bfHeroPoster;
  }
}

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

type StartViewTransitionWithOptions = (
  arg: (() => void | Promise<void>) | { update: () => void | Promise<void>; types?: string[] },
) => ViewTransition;

/**
 * Wrap a synchronous or async DOM/navigation update in `document.startViewTransition`
 * when supported and motion is allowed; otherwise execute `fn` directly.
 *
 * When `direction` is provided, tries `document.startViewTransition({ update, types: [direction] })`
 * and falls back to `document.startViewTransition(update)` when `types` is unsupported.
 *
 * When `heroPoster` is provided, assigns `view-transition-name: bf-hero-poster` to
 * the source poster container right before starting the transition, activates the
 * destination `.bf-detail-poster` match during the update, and cleans up once
 * `transition.finished` settles.
 */
export function withViewTransition(
  fn: () => void | Promise<void>,
  options?: ViewTransitionOptions,
): void {
  const direction = options?.direction;
  const heroPoster = options?.heroPoster ?? null;
  const onFinish = options?.onFinish;

  if (!supportsViewTransitions()) {
    void fn();
    onFinish?.();
    return;
  }

  clearActiveHeroPoster();
  if (heroPoster) {
    heroPoster.style.viewTransitionName = HERO_POSTER_VIEW_TRANSITION_NAME;
    activeHeroSource = heroPoster;
  }

  let updateStarted = false;
  const update = (): void | Promise<void> => {
    updateStarted = true;
    if (heroPoster) {
      heroPoster.style.viewTransitionName = "";
      document.documentElement.dataset.bfHeroPoster = "1";
    }
    let result: void | Promise<void> = undefined;
    flushSync(() => {
      result = fn();
    });
    return result;
  };

  const cleanup = () => {
    if (heroPoster && activeHeroSource === heroPoster) {
      clearActiveHeroPoster();
    } else if (heroPoster) {
      heroPoster.style.viewTransitionName = "";
    }
    onFinish?.();
  };

  let transition: ViewTransition | undefined;
  const start = document.startViewTransition.bind(
    document,
  ) as unknown as StartViewTransitionWithOptions;

  try {
    transition = direction ? start({ update, types: [direction] }) : start(update);
  } catch {
    if (!updateStarted) {
      try {
        transition = start(update);
      } catch {
        if (!updateStarted) {
          void fn();
        }
        cleanup();
        return;
      }
    } else {
      cleanup();
      return;
    }
  }

  const finished = transition?.finished;
  if (finished && typeof finished.finally === "function") {
    void finished.finally(cleanup);
  } else {
    cleanup();
  }
}
