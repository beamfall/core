// Ambient Group slideshow mutations (CORE-2989). transitionGroup reads the
// slide timeline from extra variables (slideIndex, intervalMS, fadeMS, paused,
// queue), so the query text declares only the group, item and position.

import { graphql } from "@/lib/api";

const JOIN_GROUP_MUTATION = `mutation J($groupID: String!, $clockOffsetMS: Int!, $renderLatencyMS: Int!) {
  joinGroup(groupID: $groupID, clockOffsetMS: $clockOffsetMS, renderLatencyMS: $renderLatencyMS) { groupID }
}`;

const TRANSITION_GROUP_MUTATION = `mutation T($groupID: String!, $item: String!, $positionMS: Int!) {
  transitionGroup(groupID: $groupID, item: $item, positionMS: $positionMS) { groupID item presentAtMS }
}`;

export interface SlideGroupTransition {
  slideIndex: number;
  item: string;
  intervalMS: number;
  fadeMS: number;
  paused: boolean;
  queue: string;
}

/** Joins the group; the server answers with the current slide anchor as a group.sync frame. */
export async function joinSlideGroup(groupID: string, offsetMS: number): Promise<void> {
  await graphql<{ joinGroup: { groupID: string } }>(JOIN_GROUP_MUTATION, {
    groupID,
    clockOffsetMS: Math.round(offsetMS),
    renderLatencyMS: 0,
  });
}

/** Restates the group's slide timeline from this device's slide. */
export async function transitionSlideGroup(
  groupID: string,
  t: SlideGroupTransition,
): Promise<void> {
  await graphql<{ transitionGroup: { groupID: string } }>(TRANSITION_GROUP_MUTATION, {
    groupID,
    positionMS: 0,
    ...t,
  });
}
