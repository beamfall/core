// Pure guide math for the Live TV area (ADR-0244 D5, CORE-3778): which Library
// is live, the scrollable time window, where each Schedule Slot sits in it and
// how the keyboard moves through the grid. Nothing here names a provider.

import { useExperienceLens } from "@/components/chrome/experienceLens";
import type { ScheduleSlot } from "@/lib/graphql/live";
import { useSession } from "@/lib/session";

/** The plugin capability a live Library's plugin declares (sdk.FeatureLiveSource). */
export const LIVE_SOURCE_CAPABILITY = "live-source";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** The guide shows this much time at once. */
export const GUIDE_SPAN_MS = 4 * HOUR;
/** Earlier and Later move the window by this much. */
export const GUIDE_STEP_MS = 2 * HOUR;
/** Time-header ticks fall on these boundaries. */
export const GUIDE_TICK_MS = 30 * MINUTE;
/** How far back the server keeps a schedule (graph_live.go KeepBehind). */
export const GUIDE_KEEP_BEHIND_MS = 6 * HOUR;
/** How far ahead a guide read may reach (graph_live.go MaxWindow less KeepBehind). */
export const GUIDE_KEEP_AHEAD_MS = 14 * 24 * HOUR;

interface LibraryRef {
  id: string;
  pluginID: string | null;
}

interface PluginRef {
  id: string;
  capabilities?: string[];
}

/**
 * Whether a Library is live: its bound plugin declares the live-source
 * capability. Core has no live Library kind, so the plugin is the signal.
 */
export function isLiveLibrary(
  manifest: { libraries?: LibraryRef[] | null } | null | undefined,
  plugins: readonly PluginRef[],
  libraryID: string,
): boolean {
  if (!libraryID) return false;
  const library = (manifest?.libraries ?? []).find((entry) => entry.id === libraryID);
  if (!library?.pluginID) return false;
  const plugin = plugins.find((entry) => entry.id === library.pluginID);
  return plugin?.capabilities?.includes(LIVE_SOURCE_CAPABILITY) ?? false;
}

/** {@link isLiveLibrary} against the session manifest and the viewer's plugins. */
export function useIsLiveLibrary(libraryID: string): boolean {
  const { manifest } = useSession();
  const { plugins } = useExperienceLens();
  return isLiveLibrary(manifest, plugins, libraryID);
}

export function slotStart(slot: ScheduleSlot): number {
  return Date.parse(slot.start);
}

export function slotEnd(slot: ScheduleSlot): number {
  return Date.parse(slot.end);
}

/**
 * The guide window's start: half an hour before now, on a half-hour boundary,
 * moved by `steps` pages and kept inside what the server holds.
 */
export function guideWindowStart(now: number, steps = 0): number {
  const home = Math.floor(now / GUIDE_TICK_MS) * GUIDE_TICK_MS - GUIDE_TICK_MS;
  const earliest = Math.ceil((now - GUIDE_KEEP_BEHIND_MS) / GUIDE_TICK_MS) * GUIDE_TICK_MS;
  const latest = now + GUIDE_KEEP_AHEAD_MS - GUIDE_SPAN_MS;
  return Math.min(latest, Math.max(earliest, home + steps * GUIDE_STEP_MS));
}

/** Whether Earlier and Later may page further. */
export function guidePaging(now: number, steps: number): { earlier: boolean; later: boolean } {
  const here = guideWindowStart(now, steps);
  return {
    earlier: guideWindowStart(now, steps - 1) < here,
    later: guideWindowStart(now, steps + 1) > here,
  };
}

/** Header ticks from `from` (inclusive) to `to` (exclusive). */
export function guideTicks(from: number, to: number, step = GUIDE_TICK_MS): number[] {
  const ticks: number[] = [];
  for (let at = Math.ceil(from / step) * step; at < to; at += step) ticks.push(at);
  return ticks;
}

/** A slot's place in the window as fractions of its span, or null when outside it. */
export function placeSlot(
  slot: ScheduleSlot,
  from: number,
  to: number,
): { left: number; width: number } | null {
  const span = to - from;
  const start = Math.max(slotStart(slot), from);
  const end = Math.min(slotEnd(slot), to);
  if (!(span > 0) || !(end > start)) return null;
  return { left: (start - from) / span, width: (end - start) / span };
}

/** A time's place in the window as a fraction, or null when outside it. */
export function placeTime(at: number, from: number, to: number): number | null {
  if (at < from || at >= to) return null;
  return (at - from) / (to - from);
}

/** Slots grouped per Live Source, each row in start order and inside the window. */
export function slotsBySource(
  slots: readonly ScheduleSlot[],
  from: number,
  to: number,
): Map<string, ScheduleSlot[]> {
  const rows = new Map<string, ScheduleSlot[]>();
  for (const slot of slots) {
    if (!placeSlot(slot, from, to)) continue;
    const row = rows.get(slot.liveSourceID);
    if (row) row.push(slot);
    else rows.set(slot.liveSourceID, [slot]);
  }
  for (const row of rows.values()) row.sort((a, b) => slotStart(a) - slotStart(b));
  return rows;
}

/** Whether a slot is airing at `at`. */
export function isAiring(slot: ScheduleSlot | null | undefined, at: number): boolean {
  return !!slot && slotStart(slot) <= at && at < slotEnd(slot);
}

/** How far through its airing a slot is at `at`, from 0 to 1. */
export function airingProgress(slot: ScheduleSlot, at: number): number {
  const span = slotEnd(slot) - slotStart(slot);
  if (!(span > 0)) return 0;
  return Math.min(1, Math.max(0, (at - slotStart(slot)) / span));
}

/** Whole minutes left in a slot's airing at `at`, at least 0. */
export function minutesLeft(slot: ScheduleSlot, at: number): number {
  return Math.max(0, Math.ceil((slotEnd(slot) - at) / MINUTE));
}

/** A focused guide cell: a row (Live Source) and the slot index in that row. */
export interface GuideCell {
  sourceID: string;
  index: number;
}

export type GuideMove = "left" | "right" | "up" | "down" | "home" | "end";

/**
 * The cell a key moves focus to, or null at an edge. Left and right walk a
 * row; up and down take the next row with slots, at the slot airing at the
 * middle of the focused one (or the nearest by time).
 */
export function moveGuideFocus(
  order: readonly string[],
  rows: ReadonlyMap<string, readonly ScheduleSlot[]>,
  cell: GuideCell,
  move: GuideMove,
): GuideCell | null {
  const row = rows.get(cell.sourceID) ?? [];
  const current = row[cell.index];
  if (!current) return null;
  if (move === "left") return cell.index > 0 ? { ...cell, index: cell.index - 1 } : null;
  if (move === "right")
    return cell.index < row.length - 1 ? { ...cell, index: cell.index + 1 } : null;
  if (move === "home") return cell.index > 0 ? { ...cell, index: 0 } : null;
  if (move === "end")
    return cell.index < row.length - 1 ? { ...cell, index: row.length - 1 } : null;
  const anchor = (slotStart(current) + slotEnd(current)) / 2;
  const delta = move === "up" ? -1 : 1;
  for (let at = order.indexOf(cell.sourceID) + delta; at >= 0 && at < order.length; at += delta) {
    const target = rows.get(order[at]);
    if (target?.length) return { sourceID: order[at], index: nearestSlot(target, anchor) };
  }
  return null;
}

/** The index of the slot covering `at`, else the one whose middle is nearest. */
export function nearestSlot(row: readonly ScheduleSlot[], at: number): number {
  let best = 0;
  let bestDistance = Number.POSITIVE_INFINITY;
  for (const [index, slot] of row.entries()) {
    if (isAiring(slot, at)) return index;
    const distance = Math.abs((slotStart(slot) + slotEnd(slot)) / 2 - at);
    if (distance < bestDistance) {
      best = index;
      bestDistance = distance;
    }
  }
  return best;
}

/** The full-screen live player's address for one Live Source. */
export function livePlayerPath(libraryID: string, liveSourceID: string): string {
  return `/live/${encodeURIComponent(libraryID)}/${encodeURIComponent(liveSourceID)}`;
}
