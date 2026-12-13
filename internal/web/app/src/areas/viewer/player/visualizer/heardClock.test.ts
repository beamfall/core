import { describe, expect, it } from "vitest";
import { createHeardClock } from "./heardClock";

const FRAME = 1000 / 60;

/** Audio time quantised to 128-sample quanta at 48k with scheduling jitter, like currentTime. */
function audioAt(wallMs: number, offset = 0): number {
  const quantum = 128 / 48000;
  return offset + Math.floor(wallMs / 1000 / quantum) * quantum;
}

describe("heardClock", () => {
  it("is monotonic and steps by the frame interval times the rate within 2%", () => {
    for (const rate of [1, 1.5]) {
      const clock = createHeardClock();
      let prev = clock.sample(audioAt(0), 0, rate, true, "a");
      for (let i = 1; i < 600; i++) {
        const wall = i * FRAME;
        // reported time runs at the rate, quantised, and jittered by up to a quantum
        const reported = audioAt(wall * rate + (i % 3) * 1.2);
        const t = clock.sample(reported, wall, rate, true, "a");
        const step = t - prev;
        expect(step).toBeGreaterThanOrEqual(0);
        if (i > 5)
          expect(Math.abs(step - (FRAME / 1000) * rate)).toBeLessThanOrEqual(
            (FRAME / 1000) * rate * 0.02,
          );
        prev = t;
      }
    }
  });

  it("tracks the audio", () => {
    const clock = createHeardClock();
    let t = 0;
    for (let i = 0; i < 600; i++) t = clock.sample(audioAt(i * FRAME), i * FRAME, 1, true, "a");
    expect(Math.abs(t - audioAt(599 * FRAME))).toBeLessThan(0.02);
  });

  it("snaps on a seek, a track change and a pause", () => {
    const clock = createHeardClock();
    for (let i = 0; i < 60; i++) clock.sample((i * FRAME) / 1000, i * FRAME, 1, true, "a");
    const wall = 60 * FRAME;
    expect(clock.sample(30, wall, 1, true, "a")).toBe(30);
    expect(clock.sample(5, wall + FRAME, 1, true, "a")).toBe(5);
    expect(clock.sample(7, wall + 2 * FRAME, 1, true, "b")).toBe(7);
    expect(clock.sample(7.5, wall + 3 * FRAME, 1, false, "b")).toBe(7.5);
  });
});
