import { describe, expect, it } from "vitest";
import { HeardClock } from "./heardClock";

// The audio clock as it reads: it advances in 10 ms render quanta.
function quantised(trueSeconds: number): number {
  return Math.floor(trueSeconds / 0.01) * 0.01;
}

describe("HeardClock", () => {
  it("advances by the frame interval within 2% and never steps back at a steady rate", () => {
    const clock = new HeardClock();
    const frame = 1000 / 60;
    let previous = clock.update(quantised(1), 0, 1, false);
    for (let i = 1; i < 600; i++) {
      const wall = i * frame;
      const heard = clock.update(quantised(1 + wall / 1000), wall, 1, false);
      if (i > 60) {
        expect(heard - previous).toBeGreaterThanOrEqual(0);
        expect(Math.abs(heard - previous - frame / 1000)).toBeLessThan(
          (frame / 1000) * 0.02 + 1e-9,
        );
      }
      previous = heard;
    }
  });

  it("scales the step by the playback rate", () => {
    const clock = new HeardClock();
    clock.update(10, 0, 2, false);
    const next = clock.update(10 + 2 * 0.016, 16, 2, false);
    expect(next).toBeCloseTo(10.032, 3);
  });

  it("snaps to the audio clock on a seek, a pause, a rate change and a new track", () => {
    const clock = new HeardClock();
    clock.update(5, 0, 1, false, "a");
    expect(clock.update(60, 16, 1, false, "a")).toBe(60);
    expect(clock.update(60.5, 32, 1, true, "a")).toBe(60.5);
    expect(clock.update(61, 48, 1.5, false, "a")).toBe(61);
    expect(clock.update(3, 64, 1.5, false, "b")).toBe(3);
  });
});
