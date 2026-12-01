// Ambient Group slide clock (CORE-2989). Every device in a group shows slide k
// at presentAtMS + k * intervalMS on the server clock, so the shared timeline
// is pure arithmetic once the local-to-server offset is calibrated.

import { GROUP_SYNC_EVENT } from "@/areas/viewer/player/watchPartySync";

/** A group.sync transition that carries a slide timeline. */
export interface SlideGroupFrame {
  groupID: string;
  /** The anchor slide's Media, when the sender named one. */
  item?: string;
  slideIndex: number;
  presentAtMS: number;
  intervalMS: number;
  fadeMS: number;
  paused: boolean;
  queue?: string;
}

/** A slide frame plus the calibrated offset (server clock minus local clock). */
export interface SlideGroupClock extends SlideGroupFrame {
  offsetMS: number;
}

interface SlidePayload {
  groupID?: unknown;
  signal?: unknown;
  slides?: unknown;
  item?: unknown;
  slideIndex?: unknown;
  presentAtMS?: unknown;
  intervalMS?: unknown;
  fadeMS?: unknown;
  paused?: unknown;
  queue?: unknown;
}

function int(value: unknown): number | null {
  return typeof value === "number" && Number.isFinite(value) ? Math.round(value) : null;
}

/**
 * Reads a group.sync slide transition; anything else is null. The wire omits
 * zero values, so a missing slideIndex or fadeMS is 0.
 */
export function parseSlideGroupFrame(event: {
  type: string;
  data: unknown;
}): SlideGroupFrame | null {
  if (event.type !== GROUP_SYNC_EVENT || typeof event.data !== "string") return null;
  let p: SlidePayload | undefined;
  try {
    p = (JSON.parse(event.data) as { payload?: SlidePayload }).payload;
  } catch {
    return null;
  }
  if (!p || p.signal !== "transition" || p.slides !== true) return null;
  if (typeof p.groupID !== "string" || !p.groupID) return null;
  const slideIndex = p.slideIndex === undefined ? 0 : int(p.slideIndex);
  const fadeMS = p.fadeMS === undefined ? 0 : int(p.fadeMS);
  const presentAtMS = int(p.presentAtMS);
  const intervalMS = int(p.intervalMS);
  if (slideIndex === null || slideIndex < 0 || fadeMS === null || fadeMS < 0) return null;
  if (!presentAtMS || presentAtMS <= 0 || !intervalMS || intervalMS <= 0) return null;
  if (fadeMS >= intervalMS) return null;
  return {
    groupID: p.groupID,
    ...(typeof p.item === "string" && p.item ? { item: p.item } : {}),
    slideIndex,
    presentAtMS,
    intervalMS,
    fadeMS,
    paused: p.paused === true,
    ...(typeof p.queue === "string" && p.queue ? { queue: p.queue } : {}),
  };
}

/** The anchor's instant on the local clock. */
export function anchorLocalMS(clock: SlideGroupClock): number {
  return clock.presentAtMS - clock.offsetMS;
}

/** Whole intervals since the anchor; null before it, 0 while paused. */
export function slideSteps(clock: SlideGroupClock, localNowMS: number): number | null {
  const elapsed = localNowMS - anchorLocalMS(clock);
  if (elapsed < 0) return null;
  if (clock.paused) return 0;
  return Math.floor(elapsed / clock.intervalMS);
}

/**
 * The slide to show now in a list of `count`, or null before the anchor. When
 * the anchor's Media is in the list its position wins over slideIndex, so a
 * device whose list differs still lands on the same photo.
 */
export function slideIndexAt(
  clock: SlideGroupClock,
  localNowMS: number,
  count: number,
  anchorItemIndex?: number,
): number | null {
  if (count <= 0) return null;
  const steps = slideSteps(clock, localNowMS);
  if (steps === null) return null;
  const base =
    anchorItemIndex !== undefined && anchorItemIndex >= 0 ? anchorItemIndex : clock.slideIndex;
  return (((base + steps) % count) + count) % count;
}

/** The next local instant the slide changes; null while paused. */
export function nextSlideChangeLocalMS(clock: SlideGroupClock, localNowMS: number): number | null {
  const anchor = anchorLocalMS(clock);
  if (localNowMS < anchor) return anchor;
  if (clock.paused) return null;
  return anchor + (Math.floor((localNowMS - anchor) / clock.intervalMS) + 1) * clock.intervalMS;
}
