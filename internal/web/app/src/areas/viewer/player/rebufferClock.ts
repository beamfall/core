// The time one play spends rebuffering, reported with every progress report as
// rebufferMS: the milliseconds since the last report the server accepted
// (CORE-3847). A client that sends it has its stall incidents taken from its
// reports instead of inferred from position progress (CORE-3842).
//
// A stall runs from the media element's `waiting` to the next `playing` or
// `canplay`. The buffering after a seek, time paused by the viewer and the
// buffering before the play's first frame plays are not stalls.

/** The most one report may carry; the server refuses more. */
export const MAX_REBUFFER_REPORT_MS = 3_600_000;

export interface RebufferClock {
  // Milliseconds of finished stalls, and the performance.now() the current
  // stall began (null: not stalled).
  stalledMS: number;
  stallSince: number | null;
  // The play has presented its first frame: buffering before it is startup.
  started: boolean;
  // A seek is waiting for data at its target: that wait is not a stall.
  seekPending: boolean;
  // The part of the stalled time the server has accepted. Only an accepted
  // report moves it, so a failed report's time goes with the next one.
  acceptedMS: number;
}

export interface RebufferMediaState {
  paused: boolean;
  seeking: boolean;
  readyState: number;
}

export function createRebufferClock(): RebufferClock {
  return { stalledMS: 0, stallSince: null, started: false, seekPending: false, acceptedMS: 0 };
}

function endStall(clock: RebufferClock, now: number): void {
  if (clock.stallSince === null) return;
  clock.stalledMS += Math.max(0, now - clock.stallSince);
  clock.stallSince = null;
}

/** The media events that start or end a stall. */
export const REBUFFER_EVENTS = [
  "waiting",
  "playing",
  "canplay",
  "seeking",
  "seeked",
  "pause",
  "ended",
  "emptied",
] as const;

// noteRebufferEvent advances the clock for one media element event.
export function noteRebufferEvent(
  clock: RebufferClock,
  type: string,
  media: RebufferMediaState,
  now: number,
): void {
  switch (type) {
    case "waiting":
      if (
        clock.started &&
        !clock.seekPending &&
        !media.paused &&
        !media.seeking &&
        clock.stallSince === null
      ) {
        clock.stallSince = now;
      }
      return;
    case "seeking":
      // A stall the viewer seeks out of counts up to the seek.
      endStall(clock, now);
      clock.seekPending = true;
      return;
    case "seeked":
      // A seek inside the buffer can play at once and fires no canplay.
      if (media.readyState >= HTMLMediaElement.HAVE_FUTURE_DATA) clock.seekPending = false;
      return;
    case "playing":
      clock.started = true;
      endStall(clock, now);
      clock.seekPending = false;
      return;
    case "canplay":
      endStall(clock, now);
      clock.seekPending = false;
      return;
    case "pause":
      endStall(clock, now);
      return;
    case "ended":
    case "emptied":
      endStall(clock, now);
      clock.seekPending = false;
      return;
  }
}

/** All the time stalled so far, the current stall included, in whole ms. */
export function rebufferTotalMS(clock: RebufferClock, now: number): number {
  const current = clock.stallSince === null ? 0 : Math.max(0, now - clock.stallSince);
  return Math.round(clock.stalledMS + current);
}

/** The rebufferMS for a report made when the total stood at totalMS. */
export function rebufferReportMS(clock: RebufferClock, totalMS: number): number {
  return Math.min(MAX_REBUFFER_REPORT_MS, Math.max(0, totalMS - clock.acceptedMS));
}

/** Records that the server accepted a report carrying rebufferMS. */
export function acceptRebufferReport(clock: RebufferClock, rebufferMS: number): void {
  clock.acceptedMS += rebufferMS;
}
