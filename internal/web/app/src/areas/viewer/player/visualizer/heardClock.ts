// A smooth heard time for the visuals (CORE-3278). The audio clock advances in render quanta, so
// its per-frame step varies by about 20% and sometimes steps back; beat-driven camera motion
// follows it and judders. The clock here runs on the wall clock at the playback rate and slews
// towards the audio clock, snapping only on a seek, a pause, a rate change or a large error.

/** An error larger than this snaps to the audio clock, seconds: a seek or a latency change. */
export const SNAP_SECONDS = 0.04;
/** The time constant the clock slews towards the audio clock with, seconds. */
export const SLEW_TAU_SECONDS = 0.15;

export class HeardClock {
  private time = 0;
  private wall: number | null = null;
  private rate = 1;
  private key = "";

  /**
   * The smooth heard time for `raw`, the audio clock's reading in seconds, taken at wall time
   * `wallMs`. `key` names the track: a new one snaps. A paused clock holds the audio clock.
   */
  update(raw: number, wallMs: number, rate: number, paused: boolean, key = ""): number {
    const last = this.wall;
    this.wall = wallMs;
    if (last === null || paused || rate !== this.rate || key !== this.key || rate <= 0) {
      this.rate = rate;
      this.key = key;
      this.time = raw;
      return raw;
    }
    const dt = Math.max(0, (wallMs - last) / 1000);
    const predicted = this.time + dt * rate;
    const error = raw - predicted;
    if (Math.abs(error) > SNAP_SECONDS) {
      this.time = raw;
      return raw;
    }
    const next = predicted + error * (1 - Math.exp(-dt / SLEW_TAU_SECONDS));
    this.time = Math.max(next, this.time);
    return this.time;
  }

  /** Forgets the clock: the next reading snaps. */
  reset(): void {
    this.wall = null;
  }
}
