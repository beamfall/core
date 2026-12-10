import "@testing-library/jest-dom/vitest";
import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { foldPeaks, MORPH_MS, morphFrame, WaveformBars } from "./WaveformBars";

/** Bar heights read back from the unplayed layer's path. */
function heights(): number[] {
  const d = screen.getByTestId("scrubber-waveform").querySelector("path")?.getAttribute("d") ?? "";
  return [...d.matchAll(/v([\d.]+)/g)].map((m) => Number(m[1]));
}

describe("morphFrame", () => {
  it("starts on the old heights, staggers left to right and lands on the new ones", () => {
    const from = [0.2, 0.2, 0.2];
    const to = [1, 1, 1];
    const out = [0, 0, 0];
    expect(morphFrame(from, to, 0, out)).toBe(false);
    expect(out).toEqual(from);
    morphFrame(from, to, MORPH_MS / 2, out);
    expect(out[0]).toBeGreaterThan(out[1]);
    expect(out[1]).toBeGreaterThan(out[2]);
    expect(morphFrame(from, to, MORPH_MS, out)).toBe(true);
    expect(out).toEqual(to);
  });

  it("never draws below the lower of its two ends", () => {
    const from = foldPeaks([], 8);
    const to = foldPeaks([0, 0.5, 1, 0, 0.3, 0.9, 0, 0.1], 8);
    const out = new Array<number>(8).fill(0);
    for (let t = 0; t <= MORPH_MS; t += 25) {
      morphFrame(from, to, t, out);
      out.forEach((h, i) => expect(h).toBeGreaterThanOrEqual(Math.min(from[i], to[i]) - 1e-9));
    }
  });
});

describe("WaveformBars track change", () => {
  let frames: FrameRequestCallback[] = [];
  let now = 0;

  /** Runs queued animation frames `ms` later. */
  function advance(ms: number) {
    now += ms;
    const run = frames;
    frames = [];
    act(() => {
      for (const callback of run) callback(now);
    });
  }

  beforeEach(() => {
    frames = [];
    now = 0;
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      frames.push(callback);
      return frames.length;
    });
    vi.stubGlobal("cancelAnimationFrame", () => {
      frames = [];
    });
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  const quiet = Array.from({ length: 160 }, () => 0.2);
  const loud = Array.from({ length: 160 }, () => 1);

  it("draws the first peaks at once, then morphs to the next track's", () => {
    const { rerender } = render(<WaveformBars points={quiet} progressPercent={90} />);
    expect(heights().every((h) => h === 0.2)).toBe(true);
    expect(frames).toHaveLength(0);

    rerender(<WaveformBars points={loud} progressPercent={0} />);
    const root = screen.getByTestId("scrubber-waveform");
    expect(root).toHaveClass("is-morphing");
    advance(0);
    advance(MORPH_MS / 2);
    const mid = heights();
    expect(mid[0]).toBeGreaterThan(mid[159]);
    expect(mid[0]).toBeLessThanOrEqual(1);
    expect(mid[159]).toBeGreaterThanOrEqual(0.2);

    advance(MORPH_MS);
    expect(heights().every((h) => h === 1)).toBe(true);
    expect(root).not.toHaveClass("is-morphing");
    expect(frames).toHaveLength(0);
  });

  it("settles to the placeholder while peaks load, then morphs to them", () => {
    const { rerender } = render(<WaveformBars points={loud} progressPercent={50} />);
    rerender(<WaveformBars points={null} progressPercent={0} />);
    advance(0);
    advance(MORPH_MS);
    expect(heights().every((h) => h === 0.06)).toBe(true);

    rerender(<WaveformBars points={quiet} progressPercent={0} />);
    advance(0);
    advance(MORPH_MS);
    expect(heights().every((h) => h === 0.2)).toBe(true);
  });

  it("restarts an interrupted morph from the heights on screen", () => {
    const { rerender } = render(<WaveformBars points={quiet} progressPercent={0} />);
    rerender(<WaveformBars points={loud} progressPercent={0} />);
    advance(0);
    advance(MORPH_MS / 2);
    const drawn = heights();

    rerender(<WaveformBars points={quiet} progressPercent={0} />);
    advance(0);
    expect(heights()).toEqual(drawn);
    advance(MORPH_MS);
    expect(heights().every((h) => h === 0.2)).toBe(true);
  });

  it("swaps at once when reduced motion is requested", () => {
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query.includes("reduce"),
      addEventListener: () => {},
      removeEventListener: () => {},
    }));
    const { rerender } = render(<WaveformBars points={quiet} progressPercent={0} />);
    rerender(<WaveformBars points={loud} progressPercent={0} />);
    expect(heights().every((h) => h === 1)).toBe(true);
    expect(screen.getByTestId("scrubber-waveform")).not.toHaveClass("is-morphing");
    expect(frames).toHaveLength(0);
  });
});
