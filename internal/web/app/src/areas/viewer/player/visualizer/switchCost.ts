// Chooses the render scale of a visual switch from GPU costs measured on the device (CORE-4757).
//
// A switch draws two visuals and the blend every frame, then the passes at the canvas size
// (present, the flash limiter, the blit). At 3840 x 2160 the heaviest Oscillux visuals take more
// than a 60 Hz frame on their own, so a switch between two of them cannot keep the refresh rate
// at the render size. A switch predicted over the budget renders both visuals and the blend at
// the largest scale step that fits, never below MIN_SWITCH_SCALE. Detail, the presentation and
// the limiter are unchanged: only pixel count scales the cost.
//
// The renderer times whole frames with fences it polls without waiting. Fences inside a frame
// cannot split it: Chrome on ANGLE Metal reports every fence of a frame signalled at once, flush
// or not. So a frame's time is modelled as T = f * canvasMp + v * renderMp, with f the passes at
// the canvas size and v the visual, both in ms per million pixels. A frame of one visual gives
// that visual's total. A switch frame at a lower scale draws the two visuals again at fewer
// pixels, which with both their totals known separates f from v.

/** The share of a 60 Hz frame a switch may predict, leaving room for the page and compositor. */
export const SWITCH_BUDGET_MS = (1000 / 60) * 0.9;
/** The lowest render scale a switch drops to, per side, whatever the prediction. */
export const MIN_SWITCH_SCALE = 0.5;
/** Scale steps, per side: few, so the targets of a switch are reused between switches. */
export const SWITCH_SCALES: readonly number[] = [1, 0.9, 0.8, 0.7, 0.6, MIN_SWITCH_SCALE];
/** Weight of each new sample in the running estimate. */
const EMA = 0.25;
/** A sample is clamped to this factor of the estimate either way, so a stalled poll or a
 * burst of other GPU work moves it only a step. */
const OUTLIER = 2;
/** The least share of a switch frame's pixel cost that must differ from the two visuals' own
 * frames for it to separate the fixed passes: near a scale of 0.7 per side it cannot. */
const SEPARATION = 0.25;

/**
 * The largest scale step at which the fixed passes plus both visuals and the blend, which cost
 * visualMs at full render size, fit budgetMs. 1 when nothing is known.
 */
export function switchScale(
  fixedMs: number,
  visualMs: number,
  budgetMs = SWITCH_BUDGET_MS,
): number {
  if (!(visualMs > 0) || !Number.isFinite(visualMs)) return 1;
  const fixed = Number.isFinite(fixedMs) && fixedMs > 0 ? fixedMs : 0;
  for (const s of SWITCH_SCALES) if (fixed + s * s * visualMs <= budgetMs) return s;
  return MIN_SWITCH_SCALE;
}

function blend(previous: number | undefined, sample: number): number {
  if (previous === undefined) return sample;
  const clamped = Math.min(previous * OUTLIER, Math.max(previous / OUTLIER, sample));
  return previous + EMA * (clamped - previous);
}

// A visual's whole frame in ms per million canvas pixels, and its render pixels per canvas pixel.
interface Frame {
  total: number;
  ratio: number;
}

const valid = (n: number) => Number.isFinite(n) && n > 0;

export class SwitchCosts {
  private readonly frames = new Map<string, Frame>();
  private fixed: number | undefined;

  /** The passes at the canvas size, in ms per million canvas pixels, once separated. */
  get fixedMsPerMp(): number | undefined {
    return this.fixed;
  }

  /** A visual's own cost, in ms per million render pixels. Until the fixed passes are
   * separated it includes them, which errs towards a lower scale. */
  visualMsPerMp(key: string): number | undefined {
    const frame = this.frames.get(key);
    if (!frame) return undefined;
    return Math.max(0, frame.total - (this.fixed ?? 0)) / frame.ratio;
  }

  /** A frame of one visual: `ms` for `pixels` render pixels on a canvas of `canvas` pixels. */
  recordFrame(key: string, ms: number, pixels: number, canvas: number): void {
    if (!valid(ms) || !valid(pixels) || !valid(canvas)) return;
    const previous = this.frames.get(key);
    this.frames.set(key, {
      total: blend(previous?.total, (ms * 1e6) / canvas),
      ratio: pixels / canvas,
    });
  }

  /**
   * A switch frame: both visuals and the blend over `pixels` render pixels each, then the
   * passes at the canvas size, in `ms`. With both visuals' own frames known it separates the
   * fixed passes. With only the outgoing one known the rest is the incoming one's (the blend,
   * a single texture pass, is folded in, which errs towards a lower scale).
   */
  recordSwitch(outKey: string, inKey: string, ms: number, pixels: number, canvas: number): void {
    const out = this.frames.get(outKey);
    if (!out || !valid(ms) || !valid(pixels) || !valid(canvas)) return;
    const total = (ms * 1e6) / canvas;
    const ratio = pixels / canvas;
    const incoming = this.frames.get(inKey);
    if (incoming) {
      if (inKey === outKey) return;
      // total = f + ratio * ((out.total - f) / out.ratio + (in.total - f) / in.ratio)
      const share = ratio / out.ratio + ratio / incoming.ratio;
      if (1 - share < SEPARATION) return;
      const sample =
        (total - ratio * (out.total / out.ratio + incoming.total / incoming.ratio)) / (1 - share);
      const bounded = Math.min(Math.max(sample, 1e-3), out.total, incoming.total);
      this.fixed = blend(this.fixed, bounded);
      return;
    }
    const f = this.fixed ?? 0;
    const visual = (total - f) / ratio - (out.total - f) / out.ratio;
    if (visual > 0) this.frames.set(inKey, { total: f + visual * out.ratio, ratio: out.ratio });
  }

  /**
   * The scale for a switch from outKey to inKey at `pixels` render pixels on a canvas of
   * `canvas` pixels: 1 while the outgoing visual is unmeasured. An unmeasured incoming visual
   * is assumed to cost as much as the outgoing one.
   */
  scale(outKey: string, inKey: string, pixels: number, canvas: number): number {
    const out = this.visualMsPerMp(outKey);
    if (out === undefined) return 1;
    const incoming = this.visualMsPerMp(inKey) ?? out;
    return switchScale(((this.fixed ?? 0) * canvas) / 1e6, ((out + incoming) * pixels) / 1e6);
  }
}
