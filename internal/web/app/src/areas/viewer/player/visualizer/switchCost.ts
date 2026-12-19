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
/** Weight of each new sample in the running estimate, once it has SETTLED samples; before
 * that each sample weighs as much as those before it, so the first one does not stick. */
const EMA = 0.25;
const SETTLED = 4;
/** A settled estimate clamps a sample to this factor of itself either way, so a stalled poll or
 * a burst of other GPU work moves it only a step. */
const OUTLIER = 2;
/** The least share of a switch frame's pixel cost that must differ from the two visuals' own
 * frames for it to separate the fixed passes: near a scale of 0.7 per side it cannot. */
const SEPARATION = 0.25;
/** The least share of a visual's own measured frame counted as its cost, whatever the fixed
 * passes' estimate: an estimate that leaves a visual nothing would predict a switch free. */
const VISUAL_FLOOR = 0.25;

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

// A running estimate and the samples it has taken.
interface Estimate {
  value: number;
  samples: number;
}

function blend(previous: Estimate | undefined, sample: number): Estimate {
  if (!previous) return { value: sample, samples: 1 };
  const samples = previous.samples + 1;
  const { value } = previous;
  if (samples <= SETTLED) return { value: value + (sample - value) / samples, samples };
  const clamped = Math.min(value * OUTLIER, Math.max(value / OUTLIER, sample));
  return { value: value + EMA * (clamped - value), samples };
}

// A visual's whole frame in ms per million canvas pixels, and its render pixels per canvas pixel.
interface Frame {
  total: Estimate;
  ratio: number;
}

const valid = (n: number) => Number.isFinite(n) && n > 0;

// A switch frame kept until its incoming visual's own frames are measured.
interface PendingSwitch {
  outKey: string;
  ms: number;
  pixels: number;
  canvas: number;
}

/** Switch frames kept for one incoming visual, and the own frames it needs first. */
const PENDING_LIMIT = 8;
const PENDING_FRAMES = 2;

export class SwitchCosts {
  private readonly frames = new Map<string, Frame>();
  private fixedEstimate: Estimate | undefined;
  // Switch frames into a visual not yet measured. Once its own frames are, they separate the
  // fixed passes: a walk through visuals not seen before has no other switch that can.
  private pending: { inKey: string; switches: PendingSwitch[] } | undefined;

  private get fixed(): number | undefined {
    return this.fixedEstimate?.value;
  }

  /** The passes at the canvas size, in ms per million canvas pixels, once separated. */
  get fixedMsPerMp(): number | undefined {
    return this.fixed;
  }

  /** A visual's own cost, in ms per million render pixels. Until the fixed passes are
   * separated it includes them, which errs towards a lower scale; after, it is never less than
   * VISUAL_FLOOR of the visual's frame. */
  visualMsPerMp(key: string): number | undefined {
    const frame = this.frames.get(key);
    if (!frame) return undefined;
    const total = frame.total.value;
    return Math.max(total * VISUAL_FLOOR, total - (this.fixed ?? 0)) / frame.ratio;
  }

  // The costliest measured visual, assumed for one not yet measured.
  private costliest(): number | undefined {
    let most: number | undefined;
    for (const key of this.frames.keys()) {
      const cost = this.visualMsPerMp(key);
      if (cost !== undefined && (most === undefined || cost > most)) most = cost;
    }
    return most;
  }

  /** A frame of one visual: `ms` for `pixels` render pixels on a canvas of `canvas` pixels. */
  recordFrame(key: string, ms: number, pixels: number, canvas: number): void {
    if (!valid(ms) || !valid(pixels) || !valid(canvas)) return;
    const previous = this.frames.get(key);
    const total = blend(previous?.total, (ms * 1e6) / canvas);
    this.frames.set(key, { total, ratio: pixels / canvas });
    const pending = this.pending;
    if (pending?.inKey !== key || total.samples < PENDING_FRAMES) return;
    this.pending = undefined;
    // The kept frames share one early estimate of this visual, so together they are one sample.
    const samples = pending.switches
      .map((s) => this.separate(s.outKey, key, s.ms, s.pixels, s.canvas))
      .filter((n): n is number => n !== undefined);
    if (samples.length === 0) return;
    const mean = samples.reduce((a, b) => a + b, 0) / samples.length;
    this.fixedEstimate = blend(this.fixedEstimate, mean);
  }

  /**
   * A switch frame: both visuals and the blend over `pixels` render pixels each, then the
   * passes at the canvas size, in `ms`. With both visuals' own frames known it separates the
   * fixed passes; until the incoming visual's are, it keeps the frame for that. The incoming
   * visual's cost comes from its own frames only: at a lower scale the fixed passes' share of
   * a switch frame does not scale with the visuals, so a switch would misjudge it.
   */
  recordSwitch(outKey: string, inKey: string, ms: number, pixels: number, canvas: number): void {
    if (inKey === outKey) return;
    const out = this.frames.get(outKey);
    if (!out || !valid(ms) || !valid(pixels) || !valid(canvas)) return;
    const incoming = this.frames.get(inKey);
    if (!incoming || incoming.total.samples < PENDING_FRAMES) {
      this.keep(outKey, inKey, ms, pixels, canvas);
      return;
    }
    const sample = this.separate(outKey, inKey, ms, pixels, canvas);
    if (sample !== undefined) this.fixedEstimate = blend(this.fixedEstimate, sample);
  }

  // The fixed passes' cost a switch frame gives with both visuals' own frames known.
  private separate(
    outKey: string,
    inKey: string,
    ms: number,
    pixels: number,
    canvas: number,
  ): number | undefined {
    const out = this.frames.get(outKey);
    const incoming = this.frames.get(inKey);
    if (!out || !incoming) return undefined;
    const total = (ms * 1e6) / canvas;
    const ratio = pixels / canvas;
    // total = f + ratio * ((out.total - f) / out.ratio + (in.total - f) / in.ratio)
    const share = ratio / out.ratio + ratio / incoming.ratio;
    if (1 - share < SEPARATION) return undefined;
    const sample =
      (total - ratio * (out.total.value / out.ratio + incoming.total.value / incoming.ratio)) /
      (1 - share);
    // A sample outside what either visual's whole frame allows is noise, not a cost.
    if (!(sample > 0) || sample > Math.min(out.total.value, incoming.total.value)) return undefined;
    return sample;
  }

  private keep(outKey: string, inKey: string, ms: number, pixels: number, canvas: number): void {
    if (this.pending?.inKey !== inKey) this.pending = { inKey, switches: [] };
    const { switches } = this.pending;
    if (switches.length < PENDING_LIMIT) switches.push({ outKey, ms, pixels, canvas });
  }

  /**
   * The scale for a switch from outKey to inKey at `pixels` render pixels on a canvas of
   * `canvas` pixels. A visual not yet measured, as after a rapid change, is assumed to cost as
   * much as the costliest one measured; 1 while none is.
   */
  scale(outKey: string, inKey: string, pixels: number, canvas: number): number {
    const costliest = this.costliest();
    if (costliest === undefined) return 1;
    const out = this.visualMsPerMp(outKey) ?? costliest;
    const incoming = this.visualMsPerMp(inKey) ?? costliest;
    return switchScale(((this.fixed ?? 0) * canvas) / 1e6, ((out + incoming) * pixels) / 1e6);
  }
}
