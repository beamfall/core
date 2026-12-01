// Follows an Ambient Group's slide clock (CORE-2989): calibrate against the
// server, listen for the group's slide frames, join, and start the show from
// this device when nobody has yet.

import { useCallback, useEffect, useRef, useState } from "react";

import { subscribeEvents } from "@/lib/api";
import {
  joinSlideGroup,
  type SlideGroupTransition,
  transitionSlideGroup,
} from "@/lib/graphql/slideGroup";
import { calibrateWatchPartyClock } from "@/lib/graphql/watchparty";

import { parseSlideGroupFrame, type SlideGroupClock } from "./lib/slideGroup";

/** How long to wait for the group's anchor before starting one. */
export const SLIDE_GROUP_START_MS = 2000;
/** How often to restate while no anchor has arrived. */
export const SLIDE_GROUP_RETRY_MS = 5000;

export interface SlideGroup {
  clock: SlideGroupClock | null;
  /** Restates the group timeline from this device (step, pause, start). */
  restate: (t: SlideGroupTransition) => void;
}

/**
 * `start` builds the opening timeline when the group has none; it may return
 * null while the slides are still loading, and is asked again later.
 */
export function useSlideGroup(
  groupID: string | null,
  start: () => SlideGroupTransition | null,
): SlideGroup {
  const [clock, setClock] = useState<SlideGroupClock | null>(null);
  const startRef = useRef(start);
  startRef.current = start;
  const hasClock = useRef(false);

  const restate = useCallback(
    (t: SlideGroupTransition) => {
      if (groupID) void transitionSlideGroup(groupID, t).catch(() => undefined);
    },
    [groupID],
  );

  useEffect(() => {
    if (!groupID) return;
    let cancelled = false;
    let close: (() => void) | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    hasClock.current = false;
    setClock(null);
    const startIfIdle = () => {
      if (cancelled || hasClock.current) return;
      const t = startRef.current();
      if (t) restate(t);
      // Ask again until an anchor arrives: the slides may still be loading.
      timer = setTimeout(startIfIdle, SLIDE_GROUP_RETRY_MS);
    };
    void (async () => {
      let offsetMS = 0;
      try {
        offsetMS = (await calibrateWatchPartyClock()).offsetMS;
      } catch {
        // Off the home network the server clock is unknown; follow it uncorrected.
      }
      if (cancelled) return;
      close = subscribeEvents((event) => {
        const frame = parseSlideGroupFrame(event);
        if (!frame || frame.groupID !== groupID) return;
        hasClock.current = true;
        setClock({ ...frame, offsetMS });
      });
      try {
        await joinSlideGroup(groupID, offsetMS);
      } catch {
        // A refused join leaves the page showing its own slideshow.
        return;
      }
      if (!cancelled) timer = setTimeout(startIfIdle, SLIDE_GROUP_START_MS);
    })();
    return () => {
      cancelled = true;
      if (timer) clearTimeout(timer);
      close?.();
    };
  }, [groupID, restate]);

  return { clock, restate };
}
