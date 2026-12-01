import { describe, expect, it } from "vitest";
import { msUntilNextSlide, parseSlideFrame } from "./ambientRemote";

const frame = (payload: Record<string, unknown>) => ({
  type: "group.sync",
  data: JSON.stringify({ payload }),
});

describe("parseSlideFrame", () => {
  it("reads a slide transition with its hidden items", () => {
    const got = parseSlideFrame(
      frame({
        groupID: "g1",
        signal: "transition",
        slides: true,
        item: "m2",
        intervalMS: 10000,
        presentAtMS: 5000,
        hidden: ["m1", 7],
      }),
    );
    expect(got).toEqual({
      groupID: "g1",
      item: "m2",
      intervalMS: 10000,
      presentAtMS: 5000,
      paused: false,
      hidden: ["m1"],
    });
  });

  it("ignores audio transitions, other events and malformed frames", () => {
    expect(parseSlideFrame(frame({ groupID: "g1", signal: "transition", item: "a" }))).toBeNull();
    expect(parseSlideFrame(frame({ groupID: "g1", signal: "roster", slides: true }))).toBeNull();
    expect(parseSlideFrame({ type: "media.updated", data: "{}" })).toBeNull();
    expect(parseSlideFrame({ type: "group.sync", data: "{" })).toBeNull();
  });
});

describe("msUntilNextSlide", () => {
  const s = {
    groupID: "g",
    item: "",
    intervalMS: 10000,
    presentAtMS: 1000,
    paused: false,
    hidden: [],
  };
  it("waits for the next boundary on the shared schedule", () => {
    expect(msUntilNextSlide(s, 500)).toBe(500);
    expect(msUntilNextSlide(s, 1000)).toBe(10000);
    expect(msUntilNextSlide(s, 24000)).toBe(7000);
    expect(msUntilNextSlide({ ...s, paused: true }, 24000)).toBeNull();
  });
});
