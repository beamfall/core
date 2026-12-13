/**
 * A smooth heard-time clock for the visualizer (CORE-3278).
 *
 * AudioContext.currentTime advances in render quanta, so sampling it on each animation frame
 * gives per-frame steps that vary by about 20% and sometimes step back, and every beat-driven
 * motion judders with it. The clock advances by wall time times the playback rate between
 * samples and slews gently toward the reported time, so it tracks the audio without the
 * jitter. A seek, a track change, a pause, a break in sampling or a large error snaps to the
 * reported time.
 */

/** Error beyond which the reported time is taken as a seek or a rate change, in seconds. */
export const SNAP_SECONDS = 0.15;
/** Sampling gap beyond which the extrapolation is not trusted, in seconds. */
export const MAX_GAP_SECONDS = 0.25;
/** Time constant of the slew toward the reported time, in seconds. */
export const SLEW_TAU = 0.5;

export type HeardClock = {
  /** The smoothed heard time for `reported` (seconds) read at `wallMs`. */
  sample(reported: number, wallMs: number, rate: number, playing: boolean, key: string): number;
  reset(): void;
};

export function createHeardClock(): HeardClock {
  let key: string | null = null;
  let value = 0;
  let wall = 0;
  const snap = (reported: number, wallMs: number, k: string) => {
    key = k;
    value = reported;
    wall = wallMs;
    return value;
  };
  return {
    sample(reported, wallMs, rate, playing, k) {
      const dt = (wallMs - wall) / 1000;
      if (key !== k || !playing || !Number.isFinite(reported) || dt <= 0 || dt > MAX_GAP_SECONDS) {
        return snap(reported, wallMs, k);
      }
      const step = Number.isFinite(rate) && rate > 0 ? rate : 1;
      const predicted = value + dt * step;
      const error = reported - predicted;
      if (Math.abs(error) > SNAP_SECONDS) return snap(reported, wallMs, k);
      // Never step back while playing: the slew may stall the clock, not reverse it.
      value = Math.max(value, predicted + error * (1 - Math.exp(-dt / SLEW_TAU)));
      wall = wallMs;
      return value;
    },
    reset() {
      key = null;
    },
  };
}
