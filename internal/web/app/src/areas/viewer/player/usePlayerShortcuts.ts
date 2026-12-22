import { useEffect, useRef } from "react";
import type { PlaybackMarker } from "@/lib/graphql/types";
import type { InputAction } from "../lib/playerSpec";
import { chapterSeekTarget } from "../lib/transport";
import type { PartPlayback } from "./partTimeline";
import {
  arrowShortcut,
  type FrameClock,
  frameStepTarget,
  JUMP_SECONDS,
  nextTrackId,
  type ResolvedShortcut,
  resolvePlayerShortcut,
  stepSpeed,
  subtitleToggleId,
} from "./playerShortcuts";
import { fadeBaseVolume } from "./trackFade";
import type { MenuOption } from "./useLiveTracks";
import { seekFromControls } from "./viewerSeek";

// The player's window keydown listener (CORE-1682). Keys resolve through the
// shared shortcut table; input aimed at a control, field, menu or dialog stays
// native. The latest handlers ride a ref so the listener subscribes once.
export interface PlayerShortcutHandlers {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  /** Set where the player shares its page (CORE-4977): only keys pressed inside it count. */
  within?: React.RefObject<HTMLElement | null>;
  skipBack: number;
  skipForward: number;
  /** The Player Spec's ← / → actions with the chrome hidden (ADR-0246); unset, they skip. */
  horizontal?: { left: InputAction; right: InputAction };
  speeds: readonly number[];
  /** Where a speed step goes when the player keeps a persisted speed (CORE-2960). */
  setSpeed?: (speed: number) => void;
  markers: PlaybackMarker[];
  /** Song seconds per stream second under an applied tempo; Marker times are song seconds. */
  songScale?: number;
  multipart?: PartPlayback;
  togglePlay: () => void;
  toggleFullscreen: () => void;
  toggleMute: () => void;
  seekBy: (seconds: number) => void;
  /** Stream-second seek callback (routes through gapless seek when active); falls back to video.currentTime. */
  seekTo?: (seconds: number) => void;
  /** Current stream seconds (reads heardTime when gapless is active); falls back to video.currentTime. */
  streamTime?: () => number;
  /** Total stream seconds (reads server/heard duration when gapless is active); falls back to video.duration. */
  streamDuration?: () => number;
  setVolume: (volume: number) => void;
  subtitleOptions: MenuOption[];
  audioOptions: MenuOption[];
  selectSubtitle: (id: string) => void;
  selectAudio: (id: string) => void;
  onPreviousInQueue?: () => void;
  onNextInQueue?: () => void;
  /** The audio visualizer's previous and next visual (CORE-2814); unset where none draws. */
  onPreviousVisual?: () => void;
  onNextVisual?: () => void;
  onHelp: () => void;
}

const INTERACTIVE =
  'button, a, input, select, textarea, menu, dialog, [role="menu"]:not([data-hover-only]), [role="listbox"], [role="dialog"], [role="alertdialog"], [role="slider"], [contenteditable]:not([contenteditable="false"])';

const NON_SLIDER_INTERACTIVE =
  'button, a, select, textarea, menu, dialog, [role="menu"]:not([data-hover-only]), [role="listbox"], [role="dialog"], [role="alertdialog"], [role="button"], [role="checkbox"], [role="radio"], [role="switch"], [role="menuitem"], [role="menuitemcheckbox"], [role="menuitemradio"], [role="option"], [role="tab"], [contenteditable]:not([contenteditable="false"])';

const OPEN_PLAYER_OVERLAY =
  'dialog[open]:not([hidden]), [role="dialog"]:not([hidden]):not([aria-hidden="true"]), [role="alertdialog"][aria-modal="true"]:not([hidden]):not([aria-hidden="true"]), [role="menu"]:not([hidden]):not([aria-hidden="true"]):not([data-hover-only]), [role="listbox"]:not([hidden]):not([aria-hidden="true"])';

/** True when a player dialog, modal, or menu is open in the document. */
export function hasOpenPlayerOverlay(): boolean {
  return Boolean(document.querySelector(OPEN_PLAYER_OVERLAY));
}

/** Toggle play/pause on a media element, ignoring rejected autoplay promises. */
export function toggleVideoPlayback(video: HTMLVideoElement | null): void {
  if (!video) return;
  if (video.paused) {
    const started = video.play();
    if (started && typeof started.catch === "function") void started.catch(() => {});
  } else {
    video.pause();
  }
}

function isSpaceKey(event: Pick<KeyboardEvent, "key" | "code">): boolean {
  return event.key === " " || event.key.toLowerCase() === "spacebar" || event.code === "Space";
}

function isRangeControl(element: HTMLElement): boolean {
  const input = element.closest("input");
  if (input) return input.type === "range";
  return Boolean(element.closest('[role="slider"]'));
}

function interactive(target: EventTarget | null, event: KeyboardEvent) {
  if (hasOpenPlayerOverlay()) return true;
  const element = target instanceof Element ? target : document.activeElement;
  if (!(element instanceof HTMLElement)) return false;
  if (element.isContentEditable) return true;
  if (isSpaceKey(event) && !event.shiftKey && !event.altKey && !event.ctrlKey && !event.metaKey) {
    if (isRangeControl(element) && !element.closest(NON_SLIDER_INTERACTIVE)) {
      return false;
    }
  }
  return Boolean(element.closest(INTERACTIVE));
}

/** The key was pressed inside the player, or while the player fills the screen. */
export function ownsKey(player: HTMLElement | null, target: EventTarget | null): boolean {
  if (!player) return false;
  if (document.fullscreenElement && player.contains(document.fullscreenElement)) return true;
  return target instanceof Node && player.contains(target);
}

export function usePlayerShortcuts(handlers: PlayerShortcutHandlers) {
  const handlersRef = useRef(handlers);
  handlersRef.current = handlers;
  // The subtitle track C brings back; follows whatever track was last shown.
  const lastSubtitleRef = useRef<string | null>(null);
  const shown = handlers.subtitleOptions.find((option) => option.selected && option.id !== "off");
  if (shown) lastSubtitleRef.current = shown.id;
  const frameClock = useFrameClock(handlers.videoRef);

  useEffect(() => {
    const keydown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || interactive(event.target, event)) return;
      const within = handlersRef.current.within;
      if (within && !ownsKey(within.current, event.target)) return;
      const shortcut = resolvePlayerShortcut(event);
      if (!shortcut) return;
      event.preventDefault();
      apply(shortcut, handlersRef.current, lastSubtitleRef, frameClock.current);
    };
    window.addEventListener("keydown", keydown);
    return () => window.removeEventListener("keydown", keydown);
  }, [frameClock]);
}

// Frame timing from the frames the browser presents (requestVideoFrameCallback):
// the media-time step between consecutive frames while playing steadily at 1x,
// the lower median of the last few such steps (so it follows a cadence change
// yet ignores one dropped frame), and the timestamp of the
// frame on screen, cleared by a seek until the seek presents its frame.
// Browsers without frame callbacks fall back to 1/30 s.
const FRAME_STEP_WINDOW = 5;
const FRAME_STEP_MIN = 1 / 240;
// Slow sources (under 1 fps) still step one frame; longer gaps are not cadence.
const FRAME_STEP_MAX = 10;

function lowerMedian(steps: number[]): number {
  const sorted = [...steps].sort((a, b) => a - b);
  return sorted[Math.floor((sorted.length - 1) / 2)];
}

function useFrameClock(videoRef: React.RefObject<HTMLVideoElement | null>) {
  const clock = useRef<FrameClock>({ frame: null, mediaTime: null });
  useEffect(() => {
    const video = videoRef.current;
    if (!video || typeof video.requestVideoFrameCallback !== "function") return;
    let last: VideoFrameCallbackMetadata | null = null;
    let handle = 0;
    let steps: number[] = [];
    const reset = () => {
      clock.current = { frame: null, mediaTime: null };
      last = null;
      steps = [];
    };
    const seeking = () => {
      clock.current.mediaTime = null;
    };
    const onFrame: VideoFrameRequestCallback = (_now, meta) => {
      const steady = !video.paused && !video.seeking && video.playbackRate === 1;
      if (steady && last && meta.presentedFrames === last.presentedFrames + 1) {
        const step = meta.mediaTime - last.mediaTime;
        if (step > FRAME_STEP_MIN && step <= FRAME_STEP_MAX) {
          steps = [...steps, step].slice(-FRAME_STEP_WINDOW);
          clock.current.frame = lowerMedian(steps);
        }
      }
      last = meta;
      clock.current.mediaTime = meta.mediaTime;
      handle = video.requestVideoFrameCallback(onFrame);
    };
    handle = video.requestVideoFrameCallback(onFrame);
    video.addEventListener("emptied", reset);
    video.addEventListener("seeking", seeking);
    return () => {
      video.cancelVideoFrameCallback(handle);
      video.removeEventListener("emptied", reset);
      video.removeEventListener("seeking", seeking);
    };
  }, [videoRef]);
  return clock;
}

function apply(
  shortcut: ResolvedShortcut,
  h: PlayerShortcutHandlers,
  lastSubtitleRef: React.RefObject<string | null>,
  frameClock: FrameClock,
) {
  const video = h.videoRef.current;
  const seekTo = (seconds: number | null) => {
    if (!video || seconds === null || !Number.isFinite(seconds)) return;
    if (h.seekTo) {
      h.seekTo(seconds);
      return;
    }
    const duration = Number.isFinite(video.duration) ? video.duration : Infinity;
    seekFromControls(video, Math.max(0, Math.min(duration, seconds)));
  };
  switch (shortcut.action) {
    case "togglePlay":
      return h.togglePlay();
    case "jumpBack":
      return h.seekBy(-JUMP_SECONDS);
    case "jumpForward":
      return h.seekBy(JUMP_SECONDS);
    case "skipBack":
    case "skipForward": {
      // Only the arrows resolve to a skip; the spec says what they do. A skip
      // moves by the resolved pair, so the viewer's own interval still wins.
      const back = shortcut.action === "skipBack";
      const arrow = arrowShortcut(h.horizontal?.[back ? "left" : "right"], back ? -1 : 1);
      if (arrow?.action === "skipBack") return h.seekBy(-h.skipBack);
      if (arrow?.action === "skipForward") return h.seekBy(h.skipForward);
      if (arrow) apply(arrow, h, lastSubtitleRef, frameClock);
      return;
    }
    case "volumeUp":
      return h.setVolume((video ? fadeBaseVolume(video) : 0) + 0.05);
    case "volumeDown":
      return h.setVolume((video ? fadeBaseVolume(video) : 0) - 0.05);
    case "toggleMute":
      return h.toggleMute();
    case "toggleFullscreen":
      return h.toggleFullscreen();
    case "frameBack":
    case "frameForward":
      if (video?.paused) {
        // A seek still in flight has not shown its frame yet; step from its target.
        const clock = video.seeking ? { ...frameClock, mediaTime: null } : frameClock;
        seekTo(frameStepTarget(clock, video.currentTime, shortcut.action === "frameBack" ? -1 : 1));
      }
      return;
    case "slower":
    case "faster": {
      if (!video) return;
      const next = stepSpeed(h.speeds, video.playbackRate, shortcut.action === "faster" ? 1 : -1);
      if (next === null) return;
      if (h.setSpeed) h.setSpeed(next);
      else video.playbackRate = next;
      return;
    }
    case "toggleSubtitles": {
      const id = subtitleToggleId(h.subtitleOptions, lastSubtitleRef.current);
      if (id !== null) h.selectSubtitle(id);
      return;
    }
    case "nextSubtitle": {
      const id = nextTrackId(h.subtitleOptions);
      if (id !== null) h.selectSubtitle(id);
      return;
    }
    case "nextAudio": {
      const id = nextTrackId(h.audioOptions);
      if (id !== null) h.selectAudio(id);
      return;
    }
    case "previousChapter":
    case "nextChapter": {
      // Markers and the multipart position are song seconds; the <video> plays stream seconds.
      const scale =
        h.songScale && h.songScale > 0 && Number.isFinite(h.songScale) ? h.songScale : 1;
      const currentStream = h.streamTime ? h.streamTime() : (video?.currentTime ?? 0);
      const target = chapterSeekTarget(
        h.markers,
        h.multipart?.position() ?? currentStream * scale,
        shortcut.action === "nextChapter" ? 1 : -1,
      );
      if (video && h.multipart && target !== null)
        return seekFromControls(video, target, h.multipart);
      return seekTo(target === null ? null : target / scale);
    }
    case "previousItem":
      return h.onPreviousInQueue?.();
    case "nextItem":
      return h.onNextInQueue?.();
    case "previousVisual":
      return h.onPreviousVisual?.();
    case "nextVisual":
      return h.onNextVisual?.();
    case "seekPercent": {
      if (video && h.multipart)
        return seekFromControls(
          video,
          (h.multipart.durationSeconds * (shortcut.percent ?? 0)) / 100,
          h.multipart,
        );
      const dur = h.streamDuration ? h.streamDuration() : (video?.duration ?? 0);
      if (video && Number.isFinite(dur) && dur > 0) {
        seekTo((dur * (shortcut.percent ?? 0)) / 100);
      }
      return;
    }
    case "help":
      return h.onHelp();
  }
}
