import { useSyncExternalStore } from "react";
import { hasVisualProfile, putVisual, visualValue, watchVisuals } from "./visualProfile";
import { AMBIENT, festiveSeason, inSeason, steppedVisual, visualById } from "./visuals";

// Keep the existing browser key and "off" value for Artwork. A missing key
// used to imply rotation, so it carries no explicit preference to migrate.
export type VisualChoice = "rotate" | "album" | "off" | (string & {});

const CHOICE_KEY = "beamfall.visualChoice";
const DEFAULT_CHOICE: VisualChoice = "off";

let choice: VisualChoice | null = null;
let lastVisualizer: VisualChoice = "waveform";
let shown: string | null = null;
let lastEffect = "waveform";
const listeners = new Set<() => void>();

function notify(): void {
  for (const listener of listeners) listener();
}

function valid(raw: unknown): VisualChoice {
  if (raw === "rotate" || raw === "album" || raw === "off") return raw;
  if (typeof raw === "string" && visualById(raw)) return raw;
  return DEFAULT_CHOICE;
}

function readChoice(): VisualChoice {
  if (hasVisualProfile()) return valid(visualValue("choice"));
  try {
    return valid(window.localStorage.getItem(CHOICE_KEY));
  } catch {
    return DEFAULT_CHOICE;
  }
}

watchVisuals(() => {
  choice = null;
  notify();
});
export function clearVisualHistory() {
  lastVisualizer = "waveform";
  lastEffect = "waveform";
  shown = null;
  choice = null;
  notify();
}
/** The choice in effect today. A saved seasonal visual stays saved for its next season. */
export function getVisualChoice(): VisualChoice {
  choice ??= readChoice();
  return inSeason(choice);
}

/** Sets and keeps the visual choice. */
export function setVisualChoice(next: VisualChoice): void {
  const value = valid(next);
  // The saved choice, not the one in effect, so a seasonal visual survives a change of mode.
  const saved = choice ?? readChoice();
  if (modeFor(saved) === "visualizer") lastVisualizer = saved;
  choice = value;
  if (hasVisualProfile()) {
    putVisual("choice", value);
    return;
  }
  try {
    if (value === DEFAULT_CHOICE) window.localStorage.removeItem(CHOICE_KEY);
    else window.localStorage.setItem(CHOICE_KEY, value);
  } catch {
    // The choice still holds for this page.
  }
  notify();
}

export function modeFor(value: VisualChoice) {
  return value === "off" ? "artwork" : value === AMBIENT ? "ambient" : "visualizer";
}

export function setListeningMode(mode: string) {
  if (mode === modeFor(getVisualChoice())) return;
  setVisualChoice(mode === "visualizer" ? lastVisualizer : mode === "ambient" ? AMBIENT : "off");
}

/** Step within the curated list, leaving either background mode on the first step. */
export function stepVisual(step: 1 | -1, reducedMotion = prefersReducedMotion()): void {
  const current = getVisualChoice();
  if (modeFor(current) !== "visualizer") {
    const last = visualById(lastVisualizer) ?? visualById(lastEffect);
    setVisualChoice(
      last && last.id !== AMBIENT && (!reducedMotion || last.calm)
        ? last.id
        : steppedVisual(null, 1, reducedMotion).id,
    );
    return;
  }
  setVisualChoice(steppedVisual(visualById(current)?.id ?? shown, step, reducedMotion).id);
}

function prefersReducedMotion(): boolean {
  return !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
}

/** The Visualizer reports the visual it shows, or is about to. */
export function setShownVisual(id: string): void {
  if (shown === id) return;
  shown = id;
  if (id !== AMBIENT && visualById(id)) lastEffect = id;
  notify();
}

function getShownVisual(): string | null {
  return shown;
}

/** The id of the visual on screen, or shown last; null before any. */
export function useShownVisual(): string | null {
  return useSyncExternalStore(subscribe, getShownVisual, getShownVisual);
}

const SEASON_CHECK_MS = 60_000;
let seasonTimer: number | undefined;

// A page can stay open across the end of a season, so while anything listens, a change of season
// is announced like a change of choice. Checking each minute also covers sleep and clock changes.
function watchSeason(): void {
  let season = festiveSeason();
  seasonTimer = window.setInterval(() => {
    const now = festiveSeason();
    if (now === season) return;
    season = now;
    notify();
  }, SEASON_CHECK_MS);
}

function subscribe(listener: () => void): () => void {
  if (listeners.size === 0) watchSeason();
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0) window.clearInterval(seasonTimer);
  };
}

/** Whether it is the Christmas season, re-rendering when that changes. */
export function useFestiveSeason(): boolean {
  return useSyncExternalStore(subscribe, festiveSeason, festiveSeason);
}

/** The visual choice, re-rendering when it changes. */
export function useVisualChoice(): VisualChoice {
  return useSyncExternalStore(subscribe, getVisualChoice, getVisualChoice);
}

/** Test seam: forget the cached choice, so the next read comes from the store, and the shown visual. */
export function resetVisualChoiceForTest(): void {
  choice = null;
  lastVisualizer = "waveform";
  shown = null;
  lastEffect = "waveform";
}

/**
 * True where this browser can draw an Oscillux visual. A ResizeObserver is required: it withdraws
 * a frame drawn at a size the slot left before the paint, which the flash limiter relies on
 * (Codex round 19). Every browser with WebGL2 has one. The analysis hears the playing sound
 * through Web Audio (CORE-2209).
 */
export function canVisualize(): boolean {
  return (
    typeof WebGL2RenderingContext !== "undefined" &&
    typeof AudioContext !== "undefined" &&
    typeof ResizeObserver !== "undefined"
  );
}
