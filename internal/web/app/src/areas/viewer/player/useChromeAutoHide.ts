import { useCallback, useEffect, useRef, useState } from "react";
import { isAnyGaplessPlaying } from "./useGaplessAudio";
import { ownsKey } from "./usePlayerShortcuts";

// The transport chrome auto-hide, ported from showChrome / hideChrome (app.js):
// the controls fade out after a short idle while playback runs, and reveal on
// any pointer move or press, key press, or focus entering the stage. Chrome never hides
// while a menu/dialog is open (so an open audio menu can't vanish under the
// pointer) and never while the video is paused (a paused player keeps its
// controls). The hook is keyboard- and AT-safe: a focusin reveals chrome, so a
// Tab into a hidden control brings the whole transport back before focus lands.
const IDLE_MS = 3000;

export function useChromeAutoHide({
  stageRef,
  videoRef,
  menuOpen,
  alwaysVisible = false,
  mounted = true,
  sharesPage = false,
}: {
  stageRef: React.RefObject<HTMLElement | null>;
  videoRef: React.RefObject<HTMLVideoElement | null>;
  /** True while any track menu / overlay is open — suppresses hiding. */
  menuOpen: boolean;
  /** True when chromeBehavior is "always-visible" — suppresses idle auto-hide. */
  alwaysVisible?: boolean;
  /**
   * Whether the stage and video are rendered. A playback error swaps the stage
   * for a message and a retry mounts new nodes: the listeners rebind on change.
   */
  mounted?: boolean;
  /** The player shares its page: a key pressed elsewhere leaves its controls alone. */
  sharesPage?: boolean;
}): { chromeHidden: boolean; reveal: () => void } {
  const [chromeHidden, setChromeHidden] = useState(false);
  const timerRef = useRef<number | null>(null);
  const suppressed = menuOpen || alwaysVisible;
  const suppressedRef = useRef(suppressed);
  suppressedRef.current = suppressed;

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  const reveal = useCallback(() => {
    setChromeHidden(false);
    clearTimer();
    const video = videoRef.current;
    // Only schedule a hide while actively playing; a paused or pinned player keeps chrome.
    const playing = Boolean(video && (!video.paused || isAnyGaplessPlaying(video)));
    if (playing && !suppressedRef.current) {
      timerRef.current = window.setTimeout(() => {
        const currentVideo = videoRef.current;
        const stillPlaying = Boolean(
          currentVideo && (!currentVideo.paused || isAnyGaplessPlaying(currentVideo)),
        );
        if (!suppressedRef.current && stillPlaying) {
          setChromeHidden(true);
        }
      }, IDLE_MS);
    }
  }, [clearTimer, videoRef]);

  // While a menu is open or chrome is pinned visible, keep chrome up;
  // reschedule the idle timer when suppression clears.
  useEffect(() => {
    if (suppressed) {
      setChromeHidden(false);
      clearTimer();
    } else {
      reveal();
    }
  }, [suppressed, reveal, clearTimer]);

  // Reveal on stage interaction; reveal (and keep up) whenever playback pauses.
  // The key listener binds on window, where PlayerTransport binds its shortcut
  // handler: a key pressed with body focus must bring chrome back, not only
  // act on playback.
  useEffect(() => {
    const stage = stageRef.current;
    const video = videoRef.current;
    if (!mounted || !stage || !video) return;
    // The top bar (.bf-player-bar) sits inside <main> beside .bf-player-stage;
    // listen on the parent container so keyboard focus or taps on Back wake it too.
    const parent = stage.parentElement;
    const target =
      parent && parent !== document.body && parent !== document.documentElement ? parent : stage;
    reveal();
    const onActivity = () => reveal();
    const onPause = () => {
      if (isAnyGaplessPlaying(video)) return;
      setChromeHidden(false);
      clearTimer();
    };
    target.addEventListener("pointermove", onActivity);
    // A click with no move before it (the pointer parked where a control sat
    // when the chrome faded, or a tap) must also bring the chrome back
    // (CORE-2322); capture runs it before the control's own handler.
    target.addEventListener("pointerdown", onActivity, true);
    target.addEventListener("focusin", onActivity);
    const onKey = (event: KeyboardEvent) => {
      if (!sharesPage || ownsKey(stage, event.target)) reveal();
    };
    window.addEventListener("keydown", onKey);
    video.addEventListener("play", onActivity);
    video.addEventListener("pause", onPause);
    return () => {
      target.removeEventListener("pointermove", onActivity);
      target.removeEventListener("pointerdown", onActivity, true);
      target.removeEventListener("focusin", onActivity);
      window.removeEventListener("keydown", onKey);
      video.removeEventListener("play", onActivity);
      video.removeEventListener("pause", onPause);
      clearTimer();
    };
  }, [mounted, sharesPage, stageRef, videoRef, reveal, clearTimer]);

  return { chromeHidden, reveal };
}

/**
 * The stage class for the idle state. Video hides its chrome; the music stage
 * dims it instead (CORE-3351), unless Ambient mode runs its own idle.
 */
export function idleChromeClass({
  playing,
  chromeHidden,
  audioStage,
  ambient,
  alwaysVisible = false,
}: {
  playing: boolean;
  chromeHidden: boolean;
  audioStage: boolean;
  ambient: boolean;
  alwaysVisible?: boolean;
}): string {
  if (alwaysVisible || !playing || !chromeHidden) return "";
  if (!audioStage) return " is-chrome-hidden";
  return ambient ? "" : " is-chrome-dim";
}
