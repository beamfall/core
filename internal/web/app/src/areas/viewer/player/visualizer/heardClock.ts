// Heard-time smoother (CORE-3278). Host glue: media/AudioContext `currentTime` advances in render
// quanta, so its per-frame step varies by about ±20% and sometimes goes back a few ms. Beat-driven
// camera motion sampled at that time judders. This presents a smooth heard time instead: it
// extrapolates with an injected monotonic clock at the playback rate, slews gently toward the
// measured audio position minus output latency, and snaps on a seek, pause, rate or latency
// change, a stall, or a large error. The beat analysis itself stays in Oscillux.

export type HeardClockOptions = {
  /** Monotonic clock, ms (performance.now or the rAF timestamp). */
  now: () => number;
  /** Error beyond which the clock snaps to the audio position, ms. Default 100. */
  snapErrorMs?: number;
  /** Largest gap between updates that is still extrapolated, ms; a longer one snaps. Default 250. */
  maxGapMs?: number;
  /** Largest slew as a fraction of the elapsed step, so each step stays within it. Default 0.015. */
  maxSlew?: number;
  /** Slew gain: the fraction of the error corrected per second, capped by `maxSlew`. Default 4. */
  gainPerSecond?: number;
};

export type HeardSample = {
  /** Measured audio position, ms (media or context currentTime). */
  audioMs: number;
  /** Output latency, ms; the heard time is the audio position minus this. */
  latencyMs: number;
  /** Playback rate (1 = normal). */
  rate: number;
  playing: boolean;
};

export type HeardClock = {
  /** Feeds one measurement and returns the smooth heard time, ms. Call once per frame. */
  update(sample: HeardSample): number;
  /** Forces the next update to land on the audio position (seek, stall, track change). */
  snap(): void;
};

export function createHeardClock(options: HeardClockOptions): HeardClock {
  const snapErrorMs = options.snapErrorMs ?? 100;
  const maxGapMs = options.maxGapMs ?? 250;
  const maxSlew = options.maxSlew ?? 0.015;
  const gain = options.gainPerSecond ?? 4;
  let heard = 0;
  let lastNow = 0;
  let lastRate = 1;
  let lastLatency = 0;
  let wasPlaying = false;
  let primed = false;
  let forceSnap = true;

  return {
    snap() {
      forceSnap = true;
    },
    update(sample) {
      const now = options.now();
      const target = sample.audioMs - sample.latencyMs;
      const gap = now - lastNow;
      const discontinuity =
        forceSnap ||
        !primed ||
        !sample.playing ||
        !wasPlaying ||
        sample.rate !== lastRate ||
        sample.latencyMs !== lastLatency ||
        gap < 0 ||
        gap > maxGapMs;
      const step = gap * sample.rate;
      let next: number;
      if (discontinuity) {
        next = target;
      } else {
        const predicted = heard + step;
        const error = target - predicted;
        if (Math.abs(error) > snapErrorMs) {
          next = target;
        } else {
          const limit = maxSlew * step;
          next = predicted + Math.max(-limit, Math.min(limit, error * gain * (gap / 1000)));
        }
      }
      heard = next;
      lastNow = now;
      lastRate = sample.rate;
      lastLatency = sample.latencyMs;
      wasPlaying = sample.playing;
      primed = true;
      forceSnap = false;
      return heard;
    },
  };
}
