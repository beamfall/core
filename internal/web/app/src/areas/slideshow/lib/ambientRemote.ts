// The Ambient remote (CORE-2990, photos design T7): a phone or browser drives
// an Ambient Group's slideshow without joining it. The group's slide timeline
// arrives on group.sync frames; commands go back as transitionGroup with a
// slideAction, and "current" names the showing item without moving anything.
import { graphql } from "@/lib/api";

export const GROUP_SYNC_EVENT = "group.sync";

export type SlideAction = "next" | "pause" | "resume" | "hide" | "current";

/** A group's slide timeline as the remote last heard it. */
export interface RemoteSlides {
  groupID: string;
  /** The showing item, "" while the group does not know it. */
  item: string;
  intervalMS: number;
  /** Server instant the showing slide presented, in ms. */
  presentAtMS: number;
  paused: boolean;
  hidden: string[];
}

interface SlidePayload {
  groupID?: unknown;
  signal?: unknown;
  slides?: unknown;
  item?: unknown;
  intervalMS?: unknown;
  presentAtMS?: unknown;
  paused?: unknown;
  hidden?: unknown;
}

/** Reads a slide-timeline group.sync frame; anything else is null. */
export function parseSlideFrame(event: { type: string; data: unknown }): RemoteSlides | null {
  if (event.type !== GROUP_SYNC_EVENT || typeof event.data !== "string") return null;
  let p: SlidePayload | undefined;
  try {
    p = (JSON.parse(event.data) as { payload?: SlidePayload }).payload;
  } catch {
    return null;
  }
  if (!p || p.signal !== "transition" || p.slides !== true) return null;
  if (typeof p.groupID !== "string" || !p.groupID) return null;
  const intervalMS = typeof p.intervalMS === "number" && p.intervalMS > 0 ? p.intervalMS : 0;
  if (!intervalMS) return null;
  return {
    groupID: p.groupID,
    item: typeof p.item === "string" ? p.item : "",
    intervalMS,
    presentAtMS: typeof p.presentAtMS === "number" ? p.presentAtMS : 0,
    paused: p.paused === true,
    hidden: Array.isArray(p.hidden)
      ? p.hidden.filter((h): h is string => typeof h === "string")
      : [],
  };
}

/**
 * Milliseconds from now until the slide after the showing one presents, or
 * null when the show is paused. The remote re-reads the showing item then.
 */
export function msUntilNextSlide(s: RemoteSlides, nowMS: number): number | null {
  if (s.paused) return null;
  if (nowMS < s.presentAtMS) return s.presentAtMS - nowMS;
  return s.intervalMS - ((nowMS - s.presentAtMS) % s.intervalMS);
}

const SLIDE_ACTION_MUTATION =
  "mutation SlideAction($groupID: String!, $slideAction: String!, $item: String) { transitionGroup(groupID: $groupID, slideAction: $slideAction, item: $item) { groupID item presentAtMS } }";

/** Sends one remote command and returns the showing item and its present instant. */
export async function sendSlideAction(
  groupID: string,
  slideAction: SlideAction,
  item = "",
): Promise<{ item: string; presentAtMS: number }> {
  const data = await graphql<{ transitionGroup: { item: string; presentAtMS: number } }>(
    SLIDE_ACTION_MUTATION,
    { groupID, slideAction, item },
  );
  return {
    item: data.transitionGroup.item ?? "",
    presentAtMS: data.transitionGroup.presentAtMS ?? 0,
  };
}
