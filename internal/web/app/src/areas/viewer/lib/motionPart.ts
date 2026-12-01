import type { GenericMediaInfo } from "@/lib/graphql/types";

// A Live Photo's motion half in the web image viewer (CORE-2987): the server's
// media(id) names an image's paired clip, and a press-and-hold on the image (or
// the LIVE badge) plays it muted in place of the still.

/** An image's paired motion clip. */
export interface MotionPart {
  mediaID: string;
  durationMs: number;
}

/** How long a press must last before the motion clip plays. */
export const MOTION_HOLD_MS = 300;
/** How far a press may wander before it counts as a drag, not a hold. */
export const MOTION_HOLD_SLOP_PX = 4;

/** The motion clip an image carries, or null for anything else. */
export function motionPartOf(
  media: Pick<GenericMediaInfo, "mediaClass" | "motionPart"> | null | undefined,
): MotionPart | null {
  if (!media || media.mediaClass !== "image") return null;
  const part = media.motionPart;
  if (!part || typeof part.mediaID !== "string" || part.mediaID === "") return null;
  const durationMs = Number.isFinite(part.durationMs) && part.durationMs > 0 ? part.durationMs : 0;
  return { mediaID: part.mediaID, durationMs };
}

/** A press-and-hold recognizer for pointer input on the still. */
export interface HoldGesture {
  /** A pointer went down at (x, y): start timing the hold. */
  press(x: number, y: number): void;
  /** The pointer moved: a move past the slop before the hold fires cancels it. */
  move(x: number, y: number): void;
  /** The pointer lifted or was cancelled; true when the hold had fired. */
  release(): boolean;
}

/** A HoldGesture that calls onHold once a press has lasted delayMs. */
export function createHold(onHold: () => void, delayMs = MOTION_HOLD_MS): HoldGesture {
  let timer: ReturnType<typeof setTimeout> | undefined;
  let origin: { x: number; y: number } | null = null;
  let held = false;
  const cancel = () => {
    if (timer !== undefined) clearTimeout(timer);
    timer = undefined;
  };
  return {
    press(x, y) {
      cancel();
      origin = { x, y };
      held = false;
      timer = setTimeout(() => {
        timer = undefined;
        held = true;
        onHold();
      }, delayMs);
    },
    move(x, y) {
      if (!origin || timer === undefined) return;
      if (
        Math.abs(x - origin.x) > MOTION_HOLD_SLOP_PX ||
        Math.abs(y - origin.y) > MOTION_HOLD_SLOP_PX
      ) {
        cancel();
      }
    },
    release() {
      const fired = held;
      cancel();
      origin = null;
      held = false;
      return fired;
    },
  };
}
