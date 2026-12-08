import { describe, expect, it } from "vitest";
import {
  acceptRebufferReport,
  createRebufferClock,
  MAX_REBUFFER_REPORT_MS,
  noteRebufferEvent,
  type RebufferMediaState,
  rebufferReportMS,
  rebufferTotalMS,
} from "./rebufferClock";

const playing: RebufferMediaState = {
  paused: false,
  seeking: false,
  readyState: HTMLMediaElement.HAVE_ENOUGH_DATA,
};
const waitingForData: RebufferMediaState = {
  ...playing,
  readyState: HTMLMediaElement.HAVE_CURRENT_DATA,
};
const seeking: RebufferMediaState = { ...waitingForData, seeking: true };
const paused: RebufferMediaState = { ...playing, paused: true };

function startedClock() {
  const clock = createRebufferClock();
  noteRebufferEvent(clock, "playing", playing, 0);
  return clock;
}

describe("rebufferClock (CORE-3847)", () => {
  it("counts a stall from waiting to playing", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "waiting", waitingForData, 10_000);
    // A report mid-stall counts the stall up to now.
    expect(rebufferTotalMS(clock, 12_500)).toBe(2_500);
    noteRebufferEvent(clock, "playing", playing, 14_000);
    expect(rebufferTotalMS(clock, 20_000)).toBe(4_000);
  });

  it("ends a stall on canplay", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "waiting", waitingForData, 1_000);
    noteRebufferEvent(clock, "canplay", playing, 1_750);
    expect(rebufferTotalMS(clock, 5_000)).toBe(750);
  });

  it("does not count the buffering after a seek", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "seeking", seeking, 5_000);
    noteRebufferEvent(clock, "waiting", seeking, 5_010);
    // The seek lands before data arrives: still the seek's wait, not a stall.
    noteRebufferEvent(clock, "seeked", waitingForData, 6_000);
    noteRebufferEvent(clock, "waiting", waitingForData, 6_010);
    noteRebufferEvent(clock, "playing", playing, 9_000);
    expect(rebufferTotalMS(clock, 10_000)).toBe(0);

    // A stall after the seek's playback resumed counts again.
    noteRebufferEvent(clock, "waiting", waitingForData, 10_000);
    noteRebufferEvent(clock, "playing", playing, 11_000);
    expect(rebufferTotalMS(clock, 12_000)).toBe(1_000);
  });

  it("clears a seek that lands inside the buffer without a canplay", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "seeking", seeking, 1_000);
    noteRebufferEvent(clock, "seeked", playing, 1_020);
    noteRebufferEvent(clock, "waiting", waitingForData, 3_000);
    noteRebufferEvent(clock, "playing", playing, 5_000);
    expect(rebufferTotalMS(clock, 6_000)).toBe(2_000);
  });

  it("counts a stall the viewer seeks out of only up to the seek", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "waiting", waitingForData, 1_000);
    noteRebufferEvent(clock, "seeking", seeking, 3_000);
    noteRebufferEvent(clock, "playing", playing, 8_000);
    expect(rebufferTotalMS(clock, 9_000)).toBe(2_000);
  });

  it("stops counting at a pause and never starts while paused", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "waiting", waitingForData, 1_000);
    noteRebufferEvent(clock, "pause", paused, 2_000);
    noteRebufferEvent(clock, "waiting", { ...paused, readyState: 1 }, 3_000);
    noteRebufferEvent(clock, "canplay", paused, 60_000);
    expect(rebufferTotalMS(clock, 61_000)).toBe(1_000);
  });

  it("does not count startup buffering before the first frame plays", () => {
    const clock = createRebufferClock();
    noteRebufferEvent(clock, "waiting", waitingForData, 0);
    noteRebufferEvent(clock, "playing", playing, 4_000);
    expect(rebufferTotalMS(clock, 5_000)).toBe(0);
  });

  it("reports only what the server has not accepted, capped at an hour", () => {
    const clock = startedClock();
    noteRebufferEvent(clock, "waiting", waitingForData, 0);
    noteRebufferEvent(clock, "playing", playing, 3_000);
    // A report carrying 3000 ms fails: nothing is accepted.
    expect(rebufferReportMS(clock, rebufferTotalMS(clock, 3_000))).toBe(3_000);
    noteRebufferEvent(clock, "waiting", waitingForData, 5_000);
    noteRebufferEvent(clock, "playing", playing, 6_000);
    // The next report carries both stalls, and once accepted they are gone.
    const sent = rebufferReportMS(clock, rebufferTotalMS(clock, 7_000));
    expect(sent).toBe(4_000);
    acceptRebufferReport(clock, sent);
    expect(rebufferReportMS(clock, rebufferTotalMS(clock, 8_000))).toBe(0);

    noteRebufferEvent(clock, "waiting", waitingForData, 10_000);
    const total = rebufferTotalMS(clock, 10_000 + MAX_REBUFFER_REPORT_MS + 5_000);
    expect(rebufferReportMS(clock, total)).toBe(MAX_REBUFFER_REPORT_MS);
    acceptRebufferReport(clock, MAX_REBUFFER_REPORT_MS);
    // What the cap held back goes with the following report.
    expect(rebufferReportMS(clock, total)).toBe(5_000);
  });
});
