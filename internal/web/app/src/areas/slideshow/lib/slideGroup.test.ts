import { describe, expect, it } from "vitest";

import {
  nextSlideChangeLocalMS,
  parseSlideGroupFrame,
  type SlideGroupClock,
  slideIndexAt,
  slideSteps,
} from "./slideGroup";

function event(payload: Record<string, unknown>) {
  return {
    type: "group.sync",
    data: JSON.stringify({ kind: "group.sync", payload }),
  };
}

const base = {
  groupID: "g1",
  signal: "transition",
  slides: true,
  item: "m3",
  presentAtMS: 10_000,
};

function clock(over: Partial<SlideGroupClock> = {}): SlideGroupClock {
  return {
    groupID: "g1",
    slideIndex: 2,
    presentAtMS: 10_000,
    intervalMS: 1000,
    fadeMS: 200,
    paused: false,
    offsetMS: 0,
    ...over,
  };
}

describe("parseSlideGroupFrame", () => {
  it("reads a slide transition", () => {
    const frame = parseSlideGroupFrame(
      event({
        ...base,
        slideIndex: 4,
        intervalMS: 8000,
        fadeMS: 1000,
        paused: true,
        queue: "/slideshow?collection=c",
      }),
    );
    expect(frame).toEqual({
      groupID: "g1",
      item: "m3",
      slideIndex: 4,
      presentAtMS: 10_000,
      intervalMS: 8000,
      fadeMS: 1000,
      paused: true,
      queue: "/slideshow?collection=c",
    });
  });

  it("treats omitted zero values as zero", () => {
    expect(parseSlideGroupFrame(event({ ...base, intervalMS: 5000 }))).toMatchObject({
      slideIndex: 0,
      fadeMS: 0,
      paused: false,
    });
  });

  it("ignores frames without a usable slide timeline", () => {
    expect(parseSlideGroupFrame(event({ ...base, slides: false, intervalMS: 5000 }))).toBeNull();
    expect(parseSlideGroupFrame(event({ ...base, signal: "nudge", intervalMS: 5000 }))).toBeNull();
    expect(parseSlideGroupFrame(event({ ...base, intervalMS: 5000, fadeMS: 5000 }))).toBeNull();
    expect(parseSlideGroupFrame(event({ ...base, intervalMS: 0 }))).toBeNull();
    expect(parseSlideGroupFrame({ type: "session.command", data: "{}" })).toBeNull();
  });
});

describe("slide clock", () => {
  it("shows nothing new before the anchor", () => {
    expect(slideSteps(clock(), 9_999)).toBeNull();
    expect(slideIndexAt(clock(), 9_999, 10)).toBeNull();
    expect(nextSlideChangeLocalMS(clock(), 9_000)).toBe(10_000);
  });

  it("shows slide k at the anchor plus k intervals", () => {
    expect(slideIndexAt(clock(), 10_000, 10)).toBe(2);
    expect(slideIndexAt(clock(), 12_999, 10)).toBe(4);
    expect(nextSlideChangeLocalMS(clock(), 12_999)).toBe(13_000);
  });

  it("wraps around the list", () => {
    expect(slideIndexAt(clock(), 19_500, 5)).toBe(1);
  });

  it("applies the calibrated offset", () => {
    // The server runs 500 ms ahead, so its anchor is at local 9_500.
    expect(slideIndexAt(clock({ offsetMS: 500 }), 9_600, 10)).toBe(2);
    expect(nextSlideChangeLocalMS(clock({ offsetMS: 500 }), 9_600)).toBe(10_500);
  });

  it("holds the anchor slide while paused", () => {
    expect(slideIndexAt(clock({ paused: true }), 60_000, 10)).toBe(2);
    expect(nextSlideChangeLocalMS(clock({ paused: true }), 60_000)).toBeNull();
  });

  it("realigns on the anchor Media's own position", () => {
    expect(slideIndexAt(clock(), 11_000, 10, 7)).toBe(8);
    expect(slideIndexAt(clock(), 11_000, 10, -1)).toBe(3);
  });
});
