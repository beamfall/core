import { describe, expect, it } from "vitest";

import { createHeardClock, type HeardSample } from "./heardClock";

const FRAME = 1000 / 60;

/** Deterministic pseudo-random in [-1, 1]. */
function rng(seed: number) {
  let s = seed;
  return () => {
    s = (s * 1664525 + 1013904223) % 4294967296;
    return (s / 4294967296) * 2 - 1;
  };
}

function setup() {
  let t = 1000;
  const clock = createHeardClock({ now: () => t });
  return {
    clock,
    tick: (ms = FRAME) => {
      t += ms;
    },
    now: () => t,
  };
}

describe("heardClock", () => {
  it("advances by frame interval x rate within 2% and never steps back under quantised, jittered audio time", () => {
    const { clock, tick } = setup();
    const rand = rng(7);
    const quantum = (128 / 48000) * 1000; // 2.67 ms
    let audio = 5000;
    let prev = clock.update({ audioMs: audio, latencyMs: 30, rate: 1, playing: true });
    for (let i = 0; i < 1200; i++) {
      tick();
      // Quantised advance with +-20% step noise, and an occasional small backward step.
      audio += FRAME * (1 + 0.2 * rand());
      let measured = Math.round(audio / quantum) * quantum;
      if (i % 50 === 25) measured -= 4;
      const h = clock.update({ audioMs: measured, latencyMs: 30, rate: 1, playing: true });
      const step = h - prev;
      expect(step).toBeGreaterThan(0);
      expect(Math.abs(step - FRAME) / FRAME).toBeLessThanOrEqual(0.02);
      prev = h;
    }
  });

  it("scales the step by the playback rate and snaps on a rate change", () => {
    const { clock, tick } = setup();
    let audio = 1000;
    clock.update({ audioMs: audio, latencyMs: 0, rate: 1.5, playing: true });
    let prev = 1000;
    for (let i = 0; i < 120; i++) {
      tick();
      audio += FRAME * 1.5;
      const h = clock.update({ audioMs: audio, latencyMs: 0, rate: 1.5, playing: true });
      expect(Math.abs(h - prev - FRAME * 1.5) / (FRAME * 1.5)).toBeLessThanOrEqual(0.02);
      prev = h;
    }
    tick();
    audio += 40; // a rate change lands on the audio position at once
    expect(clock.update({ audioMs: audio, latencyMs: 0, rate: 1, playing: true })).toBe(audio);
  });

  it("lands on the audio position at once after a seek, a pause and a latency change", () => {
    const { clock, tick } = setup();
    const play = (audioMs: number, latencyMs = 20): HeardSample => ({
      audioMs,
      latencyMs,
      rate: 1,
      playing: true,
    });
    clock.update(play(2000));
    for (let i = 0; i < 30; i++) {
      tick();
      clock.update(play(2000 + (i + 1) * FRAME));
    }

    // Seek: signalled, and also a jump past the snap error without a signal.
    tick();
    clock.snap();
    expect(clock.update(play(9000))).toBe(9000 - 20);
    tick();
    expect(clock.update(play(9000 + FRAME + 500))).toBe(9000 + FRAME + 500 - 20);

    // Pause holds on the audio position, and resuming snaps.
    tick();
    expect(clock.update({ audioMs: 9600, latencyMs: 20, rate: 1, playing: false })).toBe(9580);
    tick();
    expect(clock.update(play(9600))).toBe(9580);

    // Output latency change.
    tick();
    expect(clock.update(play(9600 + FRAME, 45))).toBe(9600 + FRAME - 45);
  });

  it("snaps after a long gap, such as a hidden tab", () => {
    const { clock, tick } = setup();
    clock.update({ audioMs: 100, latencyMs: 0, rate: 1, playing: true });
    tick(5000);
    expect(clock.update({ audioMs: 5100, latencyMs: 0, rate: 1, playing: true })).toBe(5100);
  });
});
