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
// or not. So a frame of one visual is modelled as T = f * canvasMp + v * renderMp, with f the
// passes at the canvas size and v the visual, both in ms per million pixels; a switch frame adds
// the other visual and the blend, b * switchMp, at the switch's scale. A frame of one visual
// gives that visual's total. Less the two visuals' totals at its scale, a switch frame leaves
// f * (1 - share) + b * ratio: switches at two scales tell f from b. Until then the prediction
// takes whichever share between them costs more at the scale it predicts.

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
/** The least share of a switch frame that the fixed passes' own pixels make up for a single
 * scale's switches to report them: near a scale of 0.7 per side they cannot. */
const SEPARATION = 0.25;
/** How far apart, as 1 - cos^2 of the angle between them, two scales' switches must be to fit
 * the fixed passes and the blend apart. */
const DISTINCT = 0.05;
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

// A switch frame less its two visuals' own frames at its scale, per million canvas pixels:
// y = f * x1 + b * x2, with x1 = 1 - share and x2 = its render pixels per canvas pixel. `total`
// is the switch frame itself, which bounds how far one sample moves a settled step.
interface Residual {
  x1: number;
  x2: number;
  y: number;
  total: number;
}

// The running mean of one scale step's residuals: samples weigh alike until SETTLED, then EMA,
// and a settled step moves only a step on an outlier. The step is a share of the switch frame, not
// of y, which may sit near or cross zero: a step bounded by |y| could never change its sign.
interface Step {
  mean: Residual;
  samples: number;
}

function addStep(step: Step | undefined, r: Residual): Step {
  if (!step) return { mean: r, samples: 1 };
  const samples = step.samples + 1;
  const w = samples <= SETTLED ? 1 / samples : EMA;
  const { mean } = step;
  const settled = samples > SETTLED;
  const clamp = (v: number, at: number, span: number) =>
    settled ? Math.min(at + span, Math.max(at - span, v)) : v;
  const span = mean.total * (OUTLIER - 1);
  return {
    mean: {
      x1: mean.x1 + w * (r.x1 - mean.x1),
      x2: mean.x2 + w * (r.x2 - mean.x2),
      y: mean.y + w * (clamp(r.y, mean.y, span) - mean.y),
      total: mean.total + w * (clamp(r.total, mean.total, span) - mean.total),
    },
    samples,
  };
}

// The mean of residuals, each weighted alike.
function meanOf(residuals: Residual[]): Residual {
  const n = residuals.length;
  return residuals.reduce(
    (m, r) => ({
      x1: m.x1 + r.x1 / n,
      x2: m.x2 + r.x2 / n,
      y: m.y + r.y / n,
      total: m.total + r.total / n,
    }),
    { x1: 0, x2: 0, y: 0, total: 0 },
  );
}

// The fixed passes, f in ms per million canvas pixels, and the blend, b in ms per million
// switch render pixels.
interface Split {
  f: number;
  b: number;
}

// The splits a residual allows with f in [0, fMax] and b >= 0: the ends of a segment, or none.
function segment(r: Residual, fMax: number): Split[] {
  const bAt = (f: number) => (r.y - f * r.x1) / r.x2;
  // b(f) >= 0 holds for f <= y / x1 when x1 > 0, f >= y / x1 when x1 < 0, and wherever y >= 0
  // when x1 is 0.
  let lo = 0;
  let hi = fMax;
  if (r.x1 > 0) hi = Math.min(hi, r.y / r.x1);
  else if (r.x1 < 0) lo = Math.max(lo, r.y / r.x1);
  else if (r.y < 0) return [];
  if (!(hi >= lo)) return [];
  return [
    { f: lo, b: Math.max(0, bAt(lo)) },
    { f: hi, b: Math.max(0, bAt(hi)) },
  ];
}

// The least-squares split over two or more scale steps, with f in [0, fMax] and b >= 0; none
// when the steps lie too near one direction to tell f from b.
function fit(steps: Residual[], fMax: number): Split | undefined {
  let s11 = 0;
  let s12 = 0;
  let s22 = 0;
  let s1y = 0;
  let s2y = 0;
  for (const { x1, x2, y } of steps) {
    s11 += x1 * x1;
    s12 += x1 * x2;
    s22 += x2 * x2;
    s1y += x1 * y;
    s2y += x2 * y;
  }
  const det = s11 * s22 - s12 * s12;
  if (!(s11 > 0 && s22 > 0) || det / (s11 * s22) < DISTINCT) return undefined;
  const clampF = (f: number) => Math.min(fMax, Math.max(0, f));
  const sse = ({ f, b }: Split) => steps.reduce((e, r) => e + (r.y - f * r.x1 - b * r.x2) ** 2, 0);
  const free = { f: (s1y * s22 - s2y * s12) / det, b: (s2y * s11 - s1y * s12) / det };
  if (free.f >= 0 && free.f <= fMax && free.b >= 0) return free;
  // On a bound: the best split along each edge of the feasible region.
  const edges: Split[] = [0, fMax].map((f) => ({ f, b: Math.max(0, (s2y - f * s12) / s22) }));
  edges.push({ f: clampF(s1y / s11), b: 0 });
  return edges.reduce((best, e) => (sse(e) < sse(best) ? e : best));
}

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
  // Switch residuals by scale step and governor level.
  private readonly steps = new Map<string, Step>();
  // Switch frames into a visual not yet measured. Once its own frames are, they become a
  // residual: a walk through visuals not seen before has no other switch that gives one.
  private pending: { inKey: string; switches: PendingSwitch[] } | undefined;

  // No fixed cost exceeds the cheapest whole frame of one visual.
  private fMax(): number {
    let least = Number.POSITIVE_INFINITY;
    for (const frame of this.frames.values()) least = Math.min(least, frame.total.value);
    return least;
  }

  // The steps' means that some split allows with the fixed passes under fMax. A cheaper visual
  // measured later lowers fMax and can leave a step that needed more fixed cost than that, a
  // switch timed too fast, which would otherwise drag the fit's blend to zero.
  private residuals(fMax: number): Residual[] {
    return [...this.steps.values()].map((s) => s.mean).filter((r) => segment(r, fMax).length > 0);
  }

  // The splits a prediction considers: the fit once two scales tell f from b; while one scale
  // cannot, the ends of what it allows; with no switch measured, everything is the visuals'.
  private splits(): Split[] {
    const fMax = this.fMax();
    const residuals = this.residuals(fMax);
    if (residuals.length === 0) return [{ f: 0, b: 0 }];
    const fitted = residuals.length > 1 ? fit(residuals, fMax) : undefined;
    if (fitted) return [fitted];
    // One direction only: its mean, weighted alike per step.
    const mean = meanOf(residuals);
    const ends = segment(mean, fMax);
    return ends.length > 0 ? ends : [{ f: 0, b: 0 }];
  }

  // The fixed passes as reported: fitted, or from one scale's switches at the end that gives
  // the visuals the least, once their own pixels make up enough of the frame to tell.
  private get fixed(): number | undefined {
    const fMax = this.fMax();
    const residuals = this.residuals(fMax);
    if (residuals.length === 0) return undefined;
    const fitted = residuals.length > 1 ? fit(residuals, fMax) : undefined;
    if (fitted) return fitted.f;
    if (residuals.length > 1 || residuals[0].x1 < SEPARATION) return undefined;
    const ends = segment(residuals[0], fMax);
    return ends.length > 0 ? ends[1].f : undefined;
  }

  /** The passes at the canvas size, in ms per million canvas pixels, once separated. */
  get fixedMsPerMp(): number | undefined {
    return this.fixed;
  }

  /** The blend, in ms per million switch render pixels, once switches at two scales tell it
   * from the passes at the canvas size. */
  get blendMsPerMp(): number | undefined {
    const fMax = this.fMax();
    const residuals = this.residuals(fMax);
    return residuals.length > 1 ? fit(residuals, fMax)?.b : undefined;
  }

  /** A visual's own cost, in ms per million render pixels. Until the fixed passes are
   * separated it includes them, which errs towards a lower scale; after, it is never less than
   * VISUAL_FLOOR of the visual's frame. */
  visualMsPerMp(key: string): number | undefined {
    return this.visualAt(key, this.fixed ?? 0);
  }

  private visualAt(key: string, f: number): number | undefined {
    const frame = this.frames.get(key);
    if (!frame) return undefined;
    const total = frame.total.value;
    return Math.max(total * VISUAL_FLOOR, total - f) / frame.ratio;
  }

  // The costliest measured visual with fixed passes f, assumed for one not yet measured.
  private costliest(f: number): number | undefined {
    let most: number | undefined;
    for (const key of this.frames.keys()) {
      const cost = this.visualAt(key, f);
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
    const residuals = pending.switches
      .map((s) => this.residual(s.outKey, key, s.ms, s.pixels, s.canvas))
      .filter((r): r is Residual => r !== undefined);
    if (residuals.length === 0) return;
    this.add(meanOf(residuals));
  }

  /**
   * A switch frame: both visuals and the blend over `pixels` render pixels each, then the
   * passes at the canvas size, in `ms`. With both visuals' own frames known it adds a residual
   * at its scale; until the incoming visual's are, it keeps the frame for that. The incoming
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
    const r = this.residual(outKey, inKey, ms, pixels, canvas);
    if (r) this.add(r);
  }

  private add(r: Residual): void {
    // A step per switch scale and governor level: scale steps differ in share by at least 0.2
    // (2 s^2 per side), and a full-size switch at a lower level has the share of one at the
    // render size but blends fewer of the canvas's pixels.
    const key = `${Math.round((1 - r.x1) * 20)}|${Math.round(r.x2 * 20)}`;
    // A step a cheaper visual has since shown too fast is left out of the fit: it restarts from
    // this sample rather than pull it back in.
    const previous = this.steps.get(key);
    const kept = previous && segment(previous.mean, this.fMax()).length > 0 ? previous : undefined;
    this.steps.set(key, addStep(kept, r));
  }

  // A switch frame less its two visuals' own frames, with both known.
  private residual(
    outKey: string,
    inKey: string,
    ms: number,
    pixels: number,
    canvas: number,
  ): Residual | undefined {
    const out = this.frames.get(outKey);
    const incoming = this.frames.get(inKey);
    if (!out || !incoming) return undefined;
    const total = (ms * 1e6) / canvas;
    const ratio = pixels / canvas;
    // total = f + ratio * ((out.total - f) / out.ratio + (in.total - f) / in.ratio + b)
    const share = ratio / out.ratio + ratio / incoming.ratio;
    const r = {
      x1: 1 - share,
      x2: ratio,
      y: total - ratio * (out.total.value / out.ratio + incoming.total.value / incoming.ratio),
      total,
    };
    // A residual no fixed cost within any visual's whole frame and no blend could leave is
    // noise, not a cost.
    if (!Number.isFinite(r.y) || r.y > total) return undefined;
    if (segment(r, this.fMax()).length === 0) return undefined;
    return r;
  }

  private keep(outKey: string, inKey: string, ms: number, pixels: number, canvas: number): void {
    if (this.pending?.inKey !== inKey) this.pending = { inKey, switches: [] };
    const { switches } = this.pending;
    if (switches.length < PENDING_LIMIT) switches.push({ outKey, ms, pixels, canvas });
  }

  /**
   * The scale for a switch from outKey to inKey at `pixels` render pixels on a canvas of
   * `canvas` pixels: the lowest any split the measurements allow calls for. A visual not yet
   * measured, as after a rapid change, is assumed to cost as much as the costliest one
   * measured; 1 while none is.
   */
  scale(outKey: string, inKey: string, pixels: number, canvas: number): number {
    if (this.frames.size === 0) return 1;
    let scale = 1;
    for (const { f, b } of this.splits()) {
      const costliest = this.costliest(f) as number;
      const out = this.visualAt(outKey, f) ?? costliest;
      const incoming = this.visualAt(inKey, f) ?? costliest;
      const s = switchScale((f * canvas) / 1e6, ((out + incoming + b) * pixels) / 1e6);
      scale = Math.min(scale, s);
    }
    return scale;
  }
}
