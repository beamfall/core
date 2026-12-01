import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createHold, MOTION_HOLD_MS, motionPartOf } from "./motionPart";

describe("motionPartOf", () => {
  it("reads an image's paired clip", () => {
    expect(
      motionPartOf({ mediaClass: "image", motionPart: { mediaID: "clip-1", durationMs: 3000 } }),
    ).toEqual({ mediaID: "clip-1", durationMs: 3000 });
  });

  it("ignores a non-image, an unpaired image and a malformed part", () => {
    const part = { mediaID: "clip-1", durationMs: 3000 };
    expect(motionPartOf({ mediaClass: "video", motionPart: part })).toBeNull();
    expect(motionPartOf({ mediaClass: "image" })).toBeNull();
    expect(
      motionPartOf({ mediaClass: "image", motionPart: { mediaID: "", durationMs: 1 } }),
    ).toBeNull();
    expect(motionPartOf(null)).toBeNull();
  });

  it("treats an unknown duration as zero", () => {
    expect(
      motionPartOf({ mediaClass: "image", motionPart: { mediaID: "c", durationMs: Number.NaN } }),
    ).toEqual({ mediaID: "c", durationMs: 0 });
  });
});

describe("createHold", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("fires once a press lasts the hold delay and reports it on release", () => {
    const onHold = vi.fn();
    const hold = createHold(onHold);
    hold.press(10, 10);
    vi.advanceTimersByTime(MOTION_HOLD_MS - 1);
    expect(onHold).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(onHold).toHaveBeenCalledTimes(1);
    expect(hold.release()).toBe(true);
    expect(hold.release()).toBe(false);
  });

  it("a short tap never fires", () => {
    const onHold = vi.fn();
    const hold = createHold(onHold);
    hold.press(0, 0);
    vi.advanceTimersByTime(100);
    expect(hold.release()).toBe(false);
    vi.advanceTimersByTime(MOTION_HOLD_MS);
    expect(onHold).not.toHaveBeenCalled();
  });

  it("a drag past the slop cancels; a small wobble does not", () => {
    const onHold = vi.fn();
    const hold = createHold(onHold);
    hold.press(0, 0);
    hold.move(3, -3);
    vi.advanceTimersByTime(MOTION_HOLD_MS);
    expect(onHold).toHaveBeenCalledTimes(1);
    hold.release();
    hold.press(0, 0);
    hold.move(20, 0);
    vi.advanceTimersByTime(MOTION_HOLD_MS);
    expect(onHold).toHaveBeenCalledTimes(1);
    expect(hold.release()).toBe(false);
  });
});
