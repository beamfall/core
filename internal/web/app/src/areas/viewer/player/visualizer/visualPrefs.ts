import { useSyncExternalStore } from "react";
import { hasVisualProfile, putVisual, visualValue, watchVisuals } from "./visualProfile";
import { ROTATE_SECONDS } from "./visuals";

// How the audio player moves between visuals (CORE-2234): when a rotation moves on, and which of
// Oscillux's switch transitions plays, over how long. Host selection policy only: the styles are
// Oscillux's (switch/switch.frag at the pinned rev). The active profile or its device override owns these values.

/**
 * When a rotation moves on: "auto" at each track and after ROTATE_SECONDS of play, "track" at
 * each track only, or a number of minutes of play with the track changes in between ignored.
 */
export const ROTATE_EVERY = ["auto", "track", "2", "5", "10"] as const;
export type RotateEvery = (typeof ROTATE_EVERY)[number];

/** Oscillux's host switch styles, in its style order (OSC_SWITCH_* in switch/switch.frag). */
export const SWITCH_STYLES = ["lumaKey", "photoKey", "melt", "lightLeak", "beatIris"] as const;
export type SwitchStyle = (typeof SWITCH_STYLES)[number];

/** Blend lengths, s, within the 0.8 to 2.5 s Oscillux's scheduler takes without a confident beat. */
export const SWITCH_LENGTHS = [0.8, 1.2, 2, 2.5] as const;

export interface VisualPrefs {
  rotate: RotateEvery;
  style: SwitchStyle;
  seconds: number;
}

const PREFS_KEY = "beamfall.visualPrefs";
const DEFAULT_PREFS: VisualPrefs = { rotate: "auto", style: "lumaKey", seconds: 1.2 };

let prefs: VisualPrefs | null = null;
const listeners = new Set<() => void>();

function oneOf<T>(values: readonly T[], raw: unknown, fallback: T): T {
  return values.includes(raw as T) ? (raw as T) : fallback;
}

function valid(raw: Partial<Record<keyof VisualPrefs, unknown>>): VisualPrefs {
  return {
    rotate: oneOf(ROTATE_EVERY, raw.rotate, DEFAULT_PREFS.rotate),
    style: oneOf(SWITCH_STYLES, raw.style, DEFAULT_PREFS.style),
    seconds: oneOf<number>(SWITCH_LENGTHS, raw.seconds, DEFAULT_PREFS.seconds),
  };
}

function readPrefs(): VisualPrefs {
  try {
    const raw: unknown = JSON.parse(
      (hasVisualProfile() ? visualValue("timing") : window.localStorage.getItem(PREFS_KEY)) ?? "{}",
    );
    return valid(raw && typeof raw === "object" ? raw : {});
  } catch {
    return DEFAULT_PREFS;
  }
}

export function getVisualPrefs(): VisualPrefs {
  prefs ??= readPrefs();
  return prefs;
}

/** Changes and keeps some of the visual preferences; an invalid value keeps its default. */
export function setVisualPrefs(patch: Partial<VisualPrefs>): void {
  const next = valid({ ...getVisualPrefs(), ...patch });
  const current = getVisualPrefs();
  if (
    next.rotate === current.rotate &&
    next.style === current.style &&
    next.seconds === current.seconds
  ) {
    return;
  }
  prefs = next;
  if (hasVisualProfile()) {
    putVisual("timing", JSON.stringify(next));
    return;
  }
  try {
    const isDefault =
      next.rotate === DEFAULT_PREFS.rotate &&
      next.style === DEFAULT_PREFS.style &&
      next.seconds === DEFAULT_PREFS.seconds;
    if (isDefault) window.localStorage.removeItem(PREFS_KEY);
    else window.localStorage.setItem(PREFS_KEY, JSON.stringify(next));
  } catch {
    // The preferences still hold for this page.
  }
  for (const listener of listeners) listener();
}

watchVisuals(() => {
  const next = readPrefs();
  if (
    prefs &&
    prefs.rotate === next.rotate &&
    prefs.style === next.style &&
    prefs.seconds === next.seconds
  )
    return;
  prefs = next;
  for (const fn of listeners) fn();
});
function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** The visual preferences, re-rendering when they change. */
export function useVisualPrefs(): VisualPrefs {
  return useSyncExternalStore(subscribe, getVisualPrefs, getVisualPrefs);
}

/** Seconds of play a rotation holds a visual; Infinity when only a track change moves it on. */
export function rotateSeconds(every: RotateEvery): number {
  if (every === "auto") return ROTATE_SECONDS;
  if (every === "track") return Number.POSITIVE_INFINITY;
  return Number(every) * 60;
}

/** Whether a rotation moves on at each track. */
export function rotatesPerTrack(every: RotateEvery): boolean {
  return every === "auto" || every === "track";
}

/** The style's index in Oscillux's switch pass (SwitchBlock switch1.z). */
export function switchStyleIndex(style: SwitchStyle): number {
  return Math.max(0, SWITCH_STYLES.indexOf(style));
}

/** Test seam: forget the cached preferences, so the next read comes from the store. */
export function resetVisualPrefsForTest(): void {
  prefs = null;
}
