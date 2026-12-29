import { visualParameters } from "./visuals";
// Draws one Oscillux visual on a WebGL2 canvas. A frame is, in order: the visual's pass into a
// feedback target (during a switch, the outgoing visual's pass too and Oscillux's switch pass
// blending the two), Oscillux's present pass (its overlay block packed by the wasm core) into an
// RGBA8 frame, the six passes of Oscillux's frame flash limiter, and a blit of the limited
// frame to the canvas. The pass order, bindings and limiter clock follow the release's own
// reference hosts (hosts/web/host.js and tools/shader/limiter-check.mjs at the pinned rev).
// Every shader is Oscillux's, unchanged; this file only binds and schedules them. The limiter's
// passes, clock and targets are the shared host helper in limiter.ts.

import { hardwareWebgl } from "@/lib/softwareWebgl";
import type { AudioFrame } from "./analysis";
import { AUDIO_KEYS } from "./analysis";
import { CadenceGate, GPU_BUDGET_MS } from "./cadence";
import {
  BLACK_CREDIT_MS,
  BLACK_S,
  bind,
  CREDIT_MS,
  creditScale,
  FADE_S,
  FrameLimiter,
  filter,
  LIMITER_VERTEX,
  type Limiter,
  limiterSources,
  limiterWindow,
  linkLimiter,
} from "./limiter";
import type { Oscillux } from "./oscillux";
import { shaderSource } from "./oscillux";
import { MIN_SWITCH_SCALE, SwitchCosts } from "./switchCost";
import { AMBIENT, type Visual } from "./visuals";

export { BLACK_S, FADE_S, type LimiterWindow, limiterWindow } from "./limiter";

/** What the host shows wherever the canvas shows no judged pixel (past its edge, through its clip,
 * with no frame on screen): the black every tracker starts at (clearOutput), whatever the theme,
 * so a pixel that comes into view rises from what its tracker holds (Codex round 25). */
export const TRACKED_BLACK = "#000";
/** The limiter's smallest frame: one pixel per sub-block. */
export const MIN_WIDTH = 64;
export const MIN_HEIGHT = 36;
/** The largest frame side the limiter supports: its sub-block counts are 16-bit (Oscillux
 * shaders/limiter/README.md, "Frame size"). Larger canvases render scaled down, keeping aspect. */
export const MAX_SIDE = 8192;

/** The render size for a canvas of `width` x `height`: at least the minimum on each side and at
 * most MAX_SIDE on the longer one, scaled down uniformly so the frame keeps its aspect. */
export function frameSize(width: number, height: number): [number, number] {
  const k = frameScale(width, height);
  return [frameSide(width, k, MIN_WIDTH), frameSide(height, k, MIN_HEIGHT)];
}

function frameScale(width: number, height: number): number {
  return Math.min(1, MAX_SIDE / Math.max(width, height));
}

function frameSide(side: number, k: number, least: number): number {
  return Math.min(MAX_SIDE, Math.max(least, Math.round(side * k)));
}

/** What the viewer sees of a frame: its backing size in texels, the texel's side in physical
 * pixels and the whole texels in view, from the top left. */
interface Geometry {
  width: number;
  height: number;
  texel: number;
  visibleWidth: number;
  visibleHeight: number;
}

// No geometry: no request has one, since a texel is a pixel on a side at least.
const noGeometry = (): Geometry => ({
  width: 0,
  height: 0,
  texel: 0,
  visibleWidth: 0,
  visibleHeight: 0,
});

function wholeTexels(slot: number, texel: number, n: number): number {
  return Math.max(0, Math.min(n, Math.floor(slot / texel + 1e-6)));
}

// Writes into `g` the geometry for a slot of slotWidth x slotHeight physical pixels, so a draw
// allocates none (Codex round 29). A texel the slot cuts is not in view: it is never shown, so
// no pixel is ever seen that the limiter did not judge whole.
function setGeometry(
  g: Geometry,
  width: number,
  height: number,
  texel: number,
  slotWidth: number,
  slotHeight: number,
): Geometry {
  const k = frameScale(width, height);
  g.width = frameSide(width, k, MIN_WIDTH);
  g.height = frameSide(height, k, MIN_HEIGHT);
  g.texel = texel;
  g.visibleWidth = wholeTexels(slotWidth, texel, g.width);
  g.visibleHeight = wholeTexels(slotHeight, texel, g.height);
  return g;
}

function sameGeometry(a: Geometry, b: Geometry): boolean {
  return (
    a.width === b.width &&
    a.height === b.height &&
    a.texel === b.texel &&
    a.visibleWidth === b.visibleWidth &&
    a.visibleHeight === b.visibleHeight
  );
}

type DrawRequest = readonly [
  width: number,
  height: number,
  texel: number,
  slotWidth: number,
  slotHeight: number,
];
// sameFrame's two geometries, written in place.
const frameA = noGeometry();
const frameB = noGeometry();

/** Whether two draw requests would show the same geometry: the same frame to the renderer,
 * whatever the slot's pixels past its last whole texel. A host compares the request it drew
 * with the slot it then observes, so a slot that only gained or lost a pixel no texel fills
 * withdraws nothing (Codex round 26). Numbers compared in two kept objects: an observation
 * allocates nothing (Codex round 30). */
export function sameFrame(a: DrawRequest, b: DrawRequest): boolean {
  return sameGeometry(
    setGeometry(frameA, a[0], a[1], a[2], a[3], a[4]),
    setGeometry(frameB, b[0], b[1], b[2], b[3], b[4]),
  );
}

// The default preset's accent and motion (tools/shader/preset.mjs).
const ACCENT = [0.15, 0.9, 0.72, 1];
const MOTION = [0, 0, 0, 0];
// presentation0 for a visual drawn on its own (no switch in progress).
const PRESENTATION = [0, 1, 0, 0];
// The safe rectangle with no overlay regions tracked (hosts/web/overlay.js).
const SAFE_RECT = [0.05, 0.05, 0.95, 0.95];
// The PresentBlock: present0, the 320-byte overlay block, post0, post1.
const PRESENT_FLOATS = 92;
const OVERLAY_FLOAT = 4;
const OVERLAY_BYTES = 320;
const POST_FLOAT = 84;

// The switch between visuals (CORE-2219): by default Oscillux's Luma Key at full motion, focus
// halfway, over 1.2 s with smoothstep easing, timed by the wasm core's transition scheduler
// (shaders/switch/README.md at the pinned rev). The incoming visual starts at once: no pre-roll.
// The viewer may pick another of Oscillux's styles and length (setSwitch, CORE-2234).
const SWITCH_STYLE = 0;
const SWITCH_SECONDS = 1.2;
const SWITCH_EASING_SMOOTHSTEP = 1;
const SWITCH_FOCUS = 0.5;
const TRANSITION_DONE = 4;

// The quality ladder the Oscillux governor steps through (CORE-2215), as in the reference web
// host (hosts/web/host.js at the pinned rev): the visual's render scale and its detail reduction
// (presentation1.y) per level, lowest quality first.
export const QUALITY_LADDER: readonly { scale: number; reduce: number }[] = [
  { scale: 0.5, reduce: 1 },
  { scale: 0.67, reduce: 0.6 },
  { scale: 0.83, reduce: 0.25 },
  { scale: 1, reduce: 0 },
];
// KHR_parallel_shader_compile's query, and how often a compiling visual is polled.
const COMPLETION_STATUS_KHR = 0x91b1;
const COMPILE_POLL_MS = 32;
const TOP_LEVEL = QUALITY_LADDER.length - 1;

/** The visual's render size and detail reduction for a W x H canvas at a governor level. */
export function renderQuality(
  W: number,
  H: number,
  level: number,
): { width: number; height: number; reduce: number } {
  const step = QUALITY_LADDER[Math.min(TOP_LEVEL, Math.max(0, Math.trunc(level)))];
  return {
    width: Math.max(1, Math.round(W * step.scale)),
    height: Math.max(1, Math.round(H * step.scale)),
    reduce: step.reduce,
  };
}

// Oscillux's transition scheduler for blends of `seconds` without a confident beat.
function makeTransition(osc: Oscillux, seconds: number): InstanceType<Oscillux["Transition"]> {
  const config = new osc.TransitionConfig();
  try {
    config.easing = SWITCH_EASING_SMOOTHSTEP;
    config.fallbackSeconds = seconds;
    config.preRollSeconds = 0;
    config.autoAdvanceBars = 0;
    return new osc.Transition(config);
  } finally {
    config.free();
  }
}

/**
 * What a request for a visual does: nothing ("same"), replace the visual now ("instant": the
 * first visual, before the first frame, or under reduced motion), wait for the switch in
 * progress to end ("queue"), or blend to it ("blend").
 */
export function switchAction(
  current: string | null,
  switching: boolean,
  next: string,
  reducedMotion: boolean,
): "same" | "instant" | "queue" | "blend" {
  if (switching && !reducedMotion) return "queue";
  if (current === next) return "same";
  if (current === null || reducedMotion) return "instant";
  return "blend";
}

interface Layer {
  visual: Visual;
  program: WebGLProgram;
  locations: Map<string, WebGLUniformLocation | null>;
  /** The visual's image input. */
  image: WebGLTexture;
}

interface Target {
  tex: WebGLTexture;
  fbo: WebGLFramebuffer;
}

interface Size extends Geometry {
  /** The visual's render size at the governor's level: its feedback, and a switch's targets. */
  renderWidth: number;
  renderHeight: number;
  /** Current picture, write target and (after the first switch) outgoing picture.
   * All are released together on resize, quality change or disposal. */
  feedback: Target[];
  /** The presented frame, the limiter's input. */
  frame: WebGLTexture;
  /** The present pass's history pair, each framebuffer writing the frame and one history. */
  history: Target[];
  limiter: Limiter;
}

// The targets of a switch rendered below the render size (CORE-4757): [incoming, scratch,
// outgoing], rotated as Size.feedback is during a switch at the render size. Kept between
// switches at the same size and scale and freed with the size.
interface ReducedSwitch {
  targets: Target[];
  renderWidth: number;
  renderHeight: number;
  active: boolean;
}

// A frame whose GPU time is being measured (CORE-4757). Fences inside a frame cannot time it:
// Chrome on ANGLE Metal reports every fence of a frame signalled at once. So the frame is timed
// from its submission, or from the end of the frame before it when the GPU was still on that
// one, to the end of its own last pass. `before` is that earlier frame's fence, and `start` the
// time it was seen signalled; each time is the middle of the poll interval it was seen in.
interface Probe {
  end: WebGLSync;
  before: WebGLSync | null;
  start: number | null;
  submitted: number;
  polled: number;
  outKey: string | null;
  inKey: string;
  pixels: number;
  canvas: number;
}

/** How often a probe's fences are polled, and how long before it is abandoned, in ms. A fence
 * seen after a longer gap between polls (timers held back by other work) times nothing. */
const PROBE_POLL_MS = 2;
const PROBE_GAP_MS = 8;
const PROBE_LIMIT_MS = 250;
/** The least time between measured frames: their extra fences split the GPU's work. */
const PROBE_INTERVAL_MS = 100;

export type FeedbackLabel = "float" | "half-float" | "8-bit";
export interface FeedbackFormat {
  internal: number;
  type: number;
  label: FeedbackLabel;
}

/**
 * The feedback format: RGBA16F where the browser renders to it, through EXT_color_buffer_float
 * or else EXT_color_buffer_half_float, otherwise RGBA8, which clamps HDR feedback and steps
 * gradients (CORE-2481). An enabled extension does not promise a complete framebuffer, so each
 * is probed on a 1x1 attachment, as the reference host does (hosts/web/host.js feedbackFormat).
 */
export function pickFeedbackFormat(gl: WebGL2RenderingContext): FeedbackFormat {
  const candidates: [string, FeedbackLabel][] = [
    ["EXT_color_buffer_float", "float"],
    ["EXT_color_buffer_half_float", "half-float"],
  ];
  for (const [ext, label] of candidates) {
    if (!gl.getExtension(ext)) continue;
    const texture = gl.createTexture();
    const fbo = gl.createFramebuffer();
    let complete = false;
    try {
      gl.bindTexture(gl.TEXTURE_2D, texture);
      gl.texStorage2D(gl.TEXTURE_2D, 1, gl.RGBA16F, 1, 1);
      gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
      gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0, gl.TEXTURE_2D, texture, 0);
      complete = gl.checkFramebufferStatus(gl.FRAMEBUFFER) === gl.FRAMEBUFFER_COMPLETE;
    } finally {
      gl.bindFramebuffer(gl.FRAMEBUFFER, null);
      gl.bindTexture(gl.TEXTURE_2D, null);
      gl.deleteFramebuffer(fbo);
      gl.deleteTexture(texture);
    }
    if (complete) return { internal: gl.RGBA16F, type: gl.HALF_FLOAT, label };
  }
  return { internal: gl.RGBA8, type: gl.UNSIGNED_BYTE, label: "8-bit" };
}

/** A WebGL2 renderer for one canvas, or null where the browser cannot run it. */
export class Renderer {
  private readonly gl: WebGL2RenderingContext;
  private readonly osc: Oscillux;
  private readonly overlay: InstanceType<Oscillux["OverlayConfig"]>;
  private readonly regions: InstanceType<Oscillux["OverlayRegions"]>;
  private readonly feedbackFormat: FeedbackFormat;
  private readonly quad: WebGLBuffer;
  // The current visual's image input; during a switch the outgoing visual keeps the one it had.
  private image: WebGLTexture;
  private transition: InstanceType<Oscillux["Transition"]>;
  // The switch style and length the viewer picked (CORE-2234), the length the scheduler was built
  // with, and the style of the switch in progress.
  private switchStyle = SWITCH_STYLE;
  private switchSeconds = SWITCH_SECONDS;
  private transitionSeconds = SWITCH_SECONDS;
  private blendStyle = SWITCH_STYLE;
  // Oscillux's quality governor and the level the targets are built for (CORE-2215).
  private readonly governor: InstanceType<Oscillux["Governor"]>;
  private readonly cadence = new CadenceGate();
  // The fence after the last frame drawn, when it was submitted, and the time by which the GPU
  // had finished it as of the check GPU_BUDGET_MS later: null if it had not, undefined until
  // that check (CORE-2720).
  private frameSync: WebGLSync | null = null;
  private frameSubmitted = 0;
  private frameGpuMs: number | null | undefined;
  private frameTimer: ReturnType<typeof setTimeout> | undefined;
  // The last frame's fence when the GPU had not finished it at the check, kept for one draw so a
  // probe of the next frame can time that frame from its end (CORE-4757).
  private busyFrame: WebGLSync | null = null;
  // When the busy frame's fence was last seen unsignalled: a probe of the next frame polls on
  // from there, since that frame may have taken longer to issue than a poll's gap.
  private busyCheckedAt = 0;
  private level = TOP_LEVEL;
  // GPU cost per visual on this device and the frame being measured, which pick the scale of
  // each switch, and the targets of a switch rendered below the render size (CORE-4757).
  private readonly costs = new SwitchCosts();
  private probe: Probe | null = null;
  private probeTimer: ReturnType<typeof setTimeout> | undefined;
  private probeAt = 0;
  private reduced: ReducedSwitch | null = null;
  private readonly switchUbo: WebGLBuffer;
  private readonly switchBlock = new Float32Array(12);
  private readonly presentUbo: WebGLBuffer;
  private readonly presentBlock = new Float32Array(PRESENT_FLOATS);
  // Oscillux's vivid colour mode: present-pass saturation and vibrance (CORE-2369).
  private readonly vivid: Float64Array;
  private readonly grantWord = new Uint32Array(4);
  // The grant word is read through a pixel pack buffer and a fence, polled a frame later, so a
  // read never waits for the GPU on the main thread (Codex round 27). One read is in flight at
  // most: grantSync is its fence.
  private readonly grantPbo: WebGLBuffer;
  private grantSync: WebGLSync | null = null;
  private grantSettled = true;
  // The limiter's state before the last frame drawn, until the next draw, when that frame was
  // judged outside a fade (withdraw). `started` marks the frame that started: before it there
  // was no frame, only black.
  private undo: {
    cur: number;
    clockMs: number;
    carry: number;
    spent: boolean;
    started: boolean;
    undrawn: boolean;
  } | null = null;
  private readonly visualVertex: string;
  private present: WebGLProgram;
  private switchPass: WebGLProgram;
  // The frame flash limiter: its passes, clock and refill (limiter.ts).
  private flash: FrameLimiter;
  // Own each program and its shaders together, including partially built programs.
  private readonly linked = new Map<WebGLProgram, WebGLShader[]>();
  private readonly failedNeighbours = new Set<string>();
  private disposed = false;
  private readonly programs = new Map<string, WebGLProgram>();
  // Visuals compiling now, so a second request for one waits on the same program.
  private readonly compiling = new Map<string, Promise<WebGLProgram | null>>();
  // KHR_parallel_shader_compile: a visual compiles off the page's thread and is polled for
  // completion, instead of the page waiting on its status (CORE-2368).
  private parallel = false;
  // Programs the driver is compiling in parallel now: no frame starts meanwhile (draw).
  private building = 0;
  private visual: Layer | null = null;
  private outgoing: Layer | null = null;
  // The visual asked for while a switch runs, started when it ends.
  private pending: { visual: Visual; program: WebGLProgram } | null = null;
  // The visual last asked for: an older request still compiling is dropped.
  private wanted: Visual | null = null;
  private reducedMotion = false;
  // An instant replacement not yet drawn through the limiter: the canvas still shows the previous
  // visual, so canHoldPicture must not keep it on screen (CORE-4757).
  private undrawn = false;
  // The frame on screen: none before the first draw and while black is presented.
  private size: Size | null = null;
  // Seconds left of a geometry change's fade to black, or 0 outside one.
  private fadeLeft = 0;
  // The black credited before a frame starts, counted once black is shown, and its longest
  // interval, in ms (BLACK_S). Black comes first at every start, a mount's and a restored
  // context's included.
  private blackMs = 0;
  private blackLongestMs = 0;
  private blackShown = false;
  // The geometry this draw asks for and the one the last draw asked for, none before the first:
  // a frame starts only at one asked for twice running. Both are written in place.
  private want = noGeometry();
  private asked = noGeometry();
  // Whether a framebuffer the start in progress built is incomplete (framebuffer), and whether
  // a start has checked the limiter's fixed-size targets, which are the same at every start.
  private incomplete = false;
  private fixedChecked = false;
  private time = 0;
  private presented = 0;

  /** Whether the GL context is lost, which a draw can hit before the loss event arrives (CORE-2482). */
  get contextLost(): boolean {
    return this.gl.isContextLost();
  }

  /** The feedback and history format in use, for diagnostics (CORE-2481). */
  get feedbackLabel(): FeedbackLabel {
    return this.feedbackFormat.label;
  }

  /**
   * A renderer on the canvas, or null without a hardware WebGL2 context. A software one
   * (SwiftShader, say) runs every full-frame pass on the CPU and stalls the page, so it is
   * refused rather than used for decoration.
   */
  static async create(canvas: HTMLCanvasElement, osc: Oscillux): Promise<Renderer | null> {
    const gl = hardwareWebgl(
      canvas.getContext("webgl2", {
        failIfMajorPerformanceCaveat: true,
        alpha: false,
        antialias: false,
        depth: false,
        stencil: false,
        preserveDrawingBuffer: false,
      }),
    );
    if (!gl) return null;
    const [vertex, present, blend, limiter] = await Promise.all([
      shaderSource("visuals/vertex.web.vert"),
      shaderSource("post/present.frag"),
      shaderSource("switch/switch.frag"),
      limiterSources(),
    ]);
    return new Renderer(gl, osc, vertex, present, blend, limiter);
  }

  private constructor(
    gl: WebGL2RenderingContext,
    osc: Oscillux,
    vertex: string,
    present: string,
    blend: string,
    limiter: string[],
  ) {
    this.gl = gl;
    this.osc = osc;
    this.vivid = osc.vividPresent();
    // Whatever was allocated before a failure is released here, as no caller holds the
    // instance to dispose it.
    try {
      this.overlay = new osc.OverlayConfig();
      this.overlay.outputLevels = 255;
      this.overlay.intensity = 1;
      this.overlay.alpha = 1;
      this.overlay.contrastRatio = 4.5;
      this.overlay.premultipliedAlpha = false;
      this.regions = new osc.OverlayRegions();
      this.transition = makeTransition(osc, SWITCH_SECONDS);
      // The reference defaults, timed by the frame interval as the reference host does without
      // a GPU timer query, starting at full quality.
      const quality = new osc.GovernorConfig();
      try {
        quality.maxLevel = TOP_LEVEL;
        quality.initialLevel = TOP_LEVEL;
        this.governor = new osc.Governor(quality);
      } finally {
        quality.free();
      }
      this.parallel = !!gl.getExtension("KHR_parallel_shader_compile");
      this.feedbackFormat = pickFeedbackFormat(gl);

      this.quad = must(gl.createBuffer());
      gl.bindBuffer(gl.ARRAY_BUFFER, this.quad);
      gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 3, -1, -1, 3]), gl.STATIC_DRAW);
      gl.enableVertexAttribArray(0);
      gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0);

      // The visual's image input: a neutral stand-in until setImage hands it the artwork.
      this.image = must(gl.createTexture());
      this.setImage(null);

      this.presentUbo = must(gl.createBuffer());
      gl.bindBuffer(gl.UNIFORM_BUFFER, this.presentUbo);
      gl.bufferData(gl.UNIFORM_BUFFER, this.presentBlock.byteLength, gl.DYNAMIC_DRAW);
      this.grantPbo = must(gl.createBuffer());
      gl.bindBuffer(gl.PIXEL_PACK_BUFFER, this.grantPbo);
      gl.bufferData(gl.PIXEL_PACK_BUFFER, this.grantWord.byteLength, gl.STREAM_READ);
      gl.bindBuffer(gl.PIXEL_PACK_BUFFER, null);
      this.switchUbo = must(gl.createBuffer());
      gl.bindBuffer(gl.UNIFORM_BUFFER, this.switchUbo);
      gl.bufferData(gl.UNIFORM_BUFFER, this.switchBlock.byteLength, gl.DYNAMIC_DRAW);

      // Offscreen passes draw into targets read back with a top-left origin, so the visual's
      // vertex shader flips y; the present pass draws in canvas orientation.
      this.visualVertex = vertex.replace(
        "gl_Position = vec4(aPos, 0.0, 1.0);",
        "gl_Position = vec4(aPos.x, -aPos.y, 0.0, 1.0);",
      );
      this.present = this.link(vertex, present);
      gl.useProgram(this.present);
      gl.uniformBlockBinding(
        this.present,
        gl.getUniformBlockIndex(this.present, "PresentBlock"),
        0,
      );
      ["uA", "uB", "uH"].forEach((name, unit) =>
        gl.uniform1i(gl.getUniformLocation(this.present, name), unit),
      );
      gl.uniform1i(gl.getUniformLocation(this.present, "uBloom"), 4);

      // The switch pass works in the offscreen targets' top-left orientation, as its uv does.
      this.switchPass = this.link(LIMITER_VERTEX, blend);
      gl.useProgram(this.switchPass);
      gl.uniformBlockBinding(
        this.switchPass,
        gl.getUniformBlockIndex(this.switchPass, "SwitchBlock"),
        0,
      );
      ["uFrom", "uTo", "uPhoto"].forEach((name, unit) =>
        gl.uniform1i(gl.getUniformLocation(this.switchPass, name), unit),
      );

      this.flash = new FrameLimiter(
        gl,
        linkLimiter(gl, limiter, (v, f) => this.link(v, f)),
      );
    } catch (err) {
      this.dispose();
      throw err;
    }
  }

  /**
   * Compiles a visual (once) and switches to it. The incoming visual starts from black feedback,
   * so nothing of the outgoing one lingers in its trails (CORE-2724), and the clock runs on;
   * Oscillux's switch pass blends the two in the style and length setSwitch picked (CORE-2219,
   * CORE-2234). A request during a switch waits for it to end; under reduced motion the visual
   * changes at once.
   */
  async use(visual: Visual): Promise<void> {
    // A resize can end a blend with a request still pending. The latest choice
    // wins even when it is the layer that survived and needs no new program.
    this.pending = null;
    this.wanted = visual;
    if (!this.outgoing && this.visual?.visual.id === visual.id) return;
    const program = await this.prepare(visual);
    if (!program || this.wanted !== visual) return;
    this.apply(visual, program);
  }

  private apply(visual: Visual, program: WebGLProgram): void {
    const size = this.size;
    const action = switchAction(
      this.visual?.visual.id ?? null,
      !!this.outgoing,
      visual.id,
      this.reducedMotion || !size,
    );
    if (action === "queue") {
      this.pending = this.visual?.visual.id === visual.id ? null : { visual, program };
      return;
    }
    this.pending = null;
    if (action === "same") return;
    if (action === "instant") {
      this.endSwitch();
      if (size && this.visual) this.clearFeedback(size.feedback);
      this.visual = { visual, program, locations: new Map(), image: this.image };
      this.undrawn = true;
      return;
    }
    // blend: the current visual goes out with its feedback and image; the incoming one starts
    // from black feedback of its own and shares the image until setImage hands it its own.
    const s = size as Size;
    const targets = s.feedback;
    // A switch predicted over the frame budget at the render size renders below it (CORE-4757).
    const scale = this.switchScale(s, this.visual, visual);
    if (scale < 1) {
      this.startReduced(s, scale);
    } else {
      if (!targets[2]) {
        const { internal, type } = this.feedbackFormat;
        const tex = this.texture(
          s.renderWidth,
          s.renderHeight,
          internal,
          this.gl.RGBA,
          type,
          this.gl.LINEAR,
        );
        targets[2] = { tex, fbo: this.framebuffer([tex], false) };
      }
      const outgoing = targets[0];
      targets[0] = targets[2];
      targets[2] = outgoing;
      this.clearFeedback([targets[0], targets[1]]);
    }
    this.outgoing = this.visual;
    this.visual = { visual, program, locations: new Map(), image: this.image };
    // No switch is in progress here, so a new length takes a scheduler of its own now.
    if (this.transitionSeconds !== this.switchSeconds) {
      const transition = makeTransition(this.osc, this.switchSeconds);
      this.transition.free();
      this.transition = transition;
      this.transitionSeconds = this.switchSeconds;
    }
    this.blendStyle = this.switchStyle;
    const status = this.transition.request(this.time, 0, 0, 0, 0, 0, 0);
    if (status !== 0) {
      console.warn("visualizer: switch", this.osc.statusString(status));
      this.endSwitch();
    }
  }

  /**
   * Sets the Oscillux switch style (its OSC_SWITCH_* index) and blend length in seconds for the
   * switches that start from now on (CORE-2234); a switch in progress keeps its own.
   */
  setSwitch(style: number, seconds: number): void {
    this.switchStyle = style;
    this.switchSeconds = seconds;
  }

  // Keep the spare target for the next switch at this size. Reallocating
  // full-resolution textures during playback can stall several refreshes.
  private endSwitch(): void {
    const out = this.outgoing;
    if (!out) return;
    this.outgoing = null;
    // A switch below the render size hands the incoming visual's last frame to its feedback at
    // the render size, so its trails carry on.
    const r = this.reduced;
    if (r?.active) {
      r.active = false;
      const size = this.size;
      if (size) {
        this.copy(
          r.targets[0],
          r.renderWidth,
          r.renderHeight,
          size.feedback[0],
          size.renderWidth,
          size.renderHeight,
        );
      }
    }
    this.transition.reset();
    if (out.image !== this.image) this.gl.deleteTexture(out.image);
  }

  // The switch's eased progress this frame, or null with no switch running. A switch that has
  // ended (or that a geometry change cut short) is dropped here, and a visual queued behind it starts.
  private switchProgress(reducedMotion: boolean): number | null {
    if (!this.outgoing && !this.pending) return null;
    if (this.outgoing && !reducedMotion) {
      const status = this.transition.status(this.time);
      if (status === 0 && this.transition.state !== TRANSITION_DONE) {
        return this.transition.progress;
      }
    }
    this.endSwitch();
    const next = this.pending;
    this.pending = null;
    if (next) this.apply(next.visual, next.program);
    return this.outgoing ? 0 : null;
  }

  // Avoid speculative synchronous compilation and stale work after a rapid
  // sequence of choices, including clicks that supersede a pending switch.
  canPrepareNeighbour(current: Visual): boolean {
    return (
      this.parallel &&
      !this.disposed &&
      this.wanted === current &&
      this.visual?.visual === current &&
      !!this.size &&
      !this.outgoing &&
      this.fadeLeft === 0
    );
  }

  /**
   * Compiles a visual ahead of its first use, so switching to it later does not stall a frame.
   * With KHR_parallel_shader_compile the page keeps drawing while the driver compiles.
   */
  prepare(visual: Visual, neighbourOf?: Visual): Promise<WebGLProgram | null> {
    const ready = this.programs.get(visual.id);
    if (ready) return Promise.resolve(ready);
    let compiling = this.compiling.get(visual.id);
    if (!compiling) {
      if (neighbourOf && this.failedNeighbours.has(visual.id)) return Promise.resolve(null);
      compiling = this.compileVisual(visual, neighbourOf)
        .catch((err) => {
          // An explicit selection may still retry a failed speculative load.
          if (neighbourOf) this.failedNeighbours.add(visual.id);
          throw err;
        })
        .finally(() => this.compiling.delete(visual.id));
      this.compiling.set(visual.id, compiling);
    }
    return compiling;
  }

  private async compileVisual(visual: Visual, neighbourOf?: Visual): Promise<WebGLProgram | null> {
    const source = await shaderSource(`visuals/${visual.id}.web.frag`);
    // Disposed while the source loaded: allocate nothing more.
    if (this.disposed) return null;
    // The source can arrive after a resize or a newer selection. A direct use
    // sharing this promise still needs the result.
    if (neighbourOf && this.wanted !== visual && !this.canPrepareNeighbour(neighbourOf))
      return null;
    const program = this.compile(this.visualVertex, source);
    this.building += 1;
    try {
      while (this.parallel && !this.disposed && !this.gl.isContextLost()) {
        if (this.gl.getProgramParameter(program, COMPLETION_STATUS_KHR)) break;
        await new Promise((resolve) => setTimeout(resolve, COMPILE_POLL_MS));
      }
      if (this.disposed) return null;
      this.check(program);
      this.programs.set(visual.id, program);
      return program;
    } catch (err) {
      this.releaseProgram(program);
      throw err;
    } finally {
      this.building -= 1;
    }
  }

  /**
   * Draws one frame at width x height texels, each `texel` physical pixels on a side, dt seconds
   * after the last, in a slot slotWidth x slotHeight physical pixels.
   *
   * One rule covers every change to what the viewer sees, whether the backing size, the texel size
   * or the texels in view: the frame on screen fades to black through the limiter (until a frame
   * of the fade is seen to have shown its black input exactly, FADE_S at most), black is
   * presented (BLACK_S), and a frame starts at the geometry asked for then, black with every
   * budget spent (start). A change during the fade or the black only moves that target: nothing
   * is reallocated, spent or restarted. The black lasts until two draws running ask for one
   * geometry, the first frame after a mount included (Codex round 29), and a started frame
   * withdrawn before its paint costs another BLACK_S of black, so a slot dragged to a new size
   * costs one fade and, while it moves, no allocation at all (Codex round 28). No frame starts
   * while a visual compiles in parallel either: the start's framebuffer checks would wait for
   * the compile on the page's thread, so the black lasts until it is done (Codex round 30). No
   * pixel is carried from one geometry to the next (CORE-2516).
   *
   * The frame on screen keeps the geometry it started with until it is black: the host shows
   * the canvas at that size whatever the slot does meanwhile (shown), so the slot's layout
   * neither hides nor brings back a lit pixel (Codex round 29).
   */
  draw(
    width: number,
    height: number,
    dt: number,
    audio: AudioFrame,
    reducedMotion: boolean,
    // Null excludes a deliberate input hold from the governor only.
    frameMs: number | null = dt * 1000,
    texel = 1,
    shownMs = frameMs ?? 0,
    slotWidth = width * texel,
    slotHeight = height * texel,
    lagMs = 0,
    recentLagMs = lagMs,
  ): void {
    if (!this.visual) return;
    const gl = this.gl;
    const gpuMs = this.frameDone();
    this.reducedMotion = reducedMotion;
    this.undo = null;
    const last = this.asked;
    const want = setGeometry(this.want, width, height, texel, slotWidth, slotHeight);
    const still = sameGeometry(last, want);
    this.asked = want;
    this.want = last;
    // The fade runs on the time the limiter is credited with, the credited share of shownMs up
    // to one token's refill a frame, so the fall's grant has come by the end of the fade whatever
    // the frame rate and paint lag (Codex rounds 18, 22; CORE-2744). The black runs on the same
    // share, BLACK_CREDIT_MS at most a frame.
    const shownS = Math.min(shownMs * creditScale(lagMs, recentLagMs), CREDIT_MS) / 1000;
    let size = this.size;
    let started = false;
    if (size && this.fadeLeft > 0) {
      this.fadeLeft = Math.max(0, this.fadeLeft - shownS);
      // The fade is over once one of its frames showed its input, black, at every pixel: the
      // grant held no direction, so every fall has been granted, and black fed to a black frame
      // stays black. A frame whose trackers hold nothing a step above black gets there in one
      // frame, a frame with luma to drop when the luma tokens are back, and one with saturated red
      // when the red token is. The word read is the last frame's, and only if the GPU has
      // finished that frame by now (readGrant), so the fade ends a frame after the black one.
      // FADE_S, by when the slowest grant has come, is the backstop: the fade of a GPU that
      // runs more than a frame behind ends there.
      if (this.fadeLeft === 0 || this.grantRead() === true) {
        this.fadeLeft = 0;
        // The frame is black by now. A size change ends a switch, as in the reference host.
        this.endSwitch();
        this.freeSize();
        this.resetBlack();
        this.blackShown = false;
        size = null;
      }
    } else if (size && !sameGeometry(size, want)) {
      // The fade starts: from this frame the limiter is fed black, with its budgets written spent
      // and an area limit of zero, so every transition down to black waits for a grant however
      // little of the frame is still in view. A read of an earlier frame's grant says nothing
      // of the fade's.
      this.dropGrantRead();
      this.fadeLeft = FADE_S;
      this.flash.spend(size.limiter);
      size.limiter.window = { ...size.limiter.window, limit: 0 };
    }
    if (!size) {
      // Black for BLACK_S from the first black frame shown, then the start. A slot with no whole
      // texel in view stays black, and so does one that is still changing: a start allocates
      // every target at full resolution, which a drag would otherwise do at every frame. So
      // does any slot while a visual compiles: a start checks its framebuffers, and a check
      // waits for the compile.
      if (this.blackShown && !this.blackOver) {
        const ms = Math.min(shownMs * creditScale(lagMs, recentLagMs), BLACK_CREDIT_MS);
        this.blackMs += ms;
        this.blackLongestMs = Math.max(this.blackLongestMs, ms);
      }
      const wait = !this.blackOver || !still || this.building > 0;
      if (wait || want.visibleWidth < 1 || want.visibleHeight < 1) {
        this.blackShown = true;
        this.presentBlack();
        return;
      }
      size = this.start(want);
      started = true;
    }
    const fading = this.fadeLeft > 0;
    const { width: W, height: H } = size;
    this.time += dt;
    const p = this.switchProgress(reducedMotion);
    // The governor times frames outside a switch only, and its level changes between switches,
    // as in the reference host. It reads the raw frame interval, not the clamped step, so a
    // stall or a throttled page is a pause it ignores rather than a slow frame that steps the
    // render scale down.
    // A steady browser cap at 30 Hz is not overload: the cadence gate scales it to the target
    // (CORE-2483). Nor is a slow interval after a frame the GPU had finished: the browser
    // throttled the page (CORE-2720).
    if (p === null && frameMs !== null) {
      const sample = this.cadence.sample(frameMs, gpuMs);
      if (sample !== null) this.governor.record(sample);
      this.setLevel(size, this.governor.level);
    }
    const layer = this.visual;
    // Every renderer of a canvas shares its one context, and a superseded one can be disposed
    // after this one was built, which takes attribute 0 with its quad: point it here each frame.
    gl.bindBuffer(gl.ARRAY_BUFFER, this.quad);
    gl.vertexAttribPointer(0, 2, gl.FLOAT, false, 0, 0);
    const probe = !fading && !started && !this.probe && performance.now() >= this.probeAt;
    const before = this.takeBusyFrame(probe);

    // 1. The visual at its render size, reading its previous frame; during a switch the
    // outgoing one too, and with both the blend: at the render size, or at a lower scale for a
    // switch that would not fit the frame budget there (CORE-4757).
    const reduced = this.reduced;
    const blending = p !== null && !!this.outgoing;
    const into = blending && reduced?.active ? reduced : size;
    const { renderWidth: rW, renderHeight: rH } = into;
    const targets = blending && reduced?.active ? reduced.targets : size.feedback;
    const [prev, next, outgoing] = targets;
    this.drawVisual(layer, prev, next, rW, rH, dt, audio, reducedMotion);
    // A probed frame on an idle GPU is timed from its first pass's flush: the GPU starts then,
    // while the rest of the frame is still being issued, and not before (CORE-4757).
    let issued = 0;
    if (probe && !before) {
      gl.flush();
      issued = performance.now();
    }
    targets[0] = next;
    targets[1] = prev;
    let shown = next;
    if (blending && this.outgoing && outgoing) {
      // Each pass writes to the target the previous pass has finished reading.
      // Keep both fresh histories intact and reuse the blend as next frame's scratch.
      this.drawVisual(this.outgoing, outgoing, prev, rW, rH, dt, audio, reducedMotion);
      this.blend(into, prev, next, outgoing, p as number, audio);
      targets[2] = prev;
      targets[1] = outgoing;
      shown = outgoing;
    }

    // 2. The present pass at the canvas size, into the frame and the next history. It samples
    // the visual with normalized coordinates, so a smaller render size scales up here.
    this.packPresent(W, H, dt, reducedMotion);
    gl.viewport(0, 0, W, H);
    gl.useProgram(this.present);
    gl.bindBuffer(gl.UNIFORM_BUFFER, this.presentUbo);
    gl.bufferSubData(gl.UNIFORM_BUFFER, 0, this.presentBlock);
    gl.bindBufferBase(gl.UNIFORM_BUFFER, 0, this.presentUbo);
    const [histPrev, histNext] = size.history;
    bind(gl, 0, shown.tex);
    bind(gl, 1, shown.tex);
    bind(gl, 2, histPrev.tex);
    bind(gl, 3, null);
    bind(gl, 4, null);
    gl.bindFramebuffer(gl.FRAMEBUFFER, histNext.fbo);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
    // While fading, the limiter is fed black, so the output falls to black through its grant.
    if (fading) gl.clearBufferfv(gl.COLOR, 0, [0, 0, 0, 1]);
    size.history = [histNext, histPrev];

    // 3. The frame flash limiter, on the time the frames are shown apart (shownMs). A frame of
    // the fade is never withdrawn: under its zero area limit it is safe in any view.
    const L = size.limiter;
    if (!fading) {
      this.dropGrantRead();
      this.undo = {
        cur: L.cur,
        clockMs: this.flash.clockMs,
        carry: this.flash.refillCarry,
        spent: this.flash.spent,
        started,
        undrawn: this.undrawn,
      };
    }
    this.limit(size, shownMs, lagMs, recentLagMs);

    // 4. The limited frame to the canvas. A frame of the fade shows black, not the visual.
    this.showLimited(size);
    if (!fading) this.undrawn = false;
    if (probe) {
      const blended = blending && this.outgoing;
      this.startProbe(
        gl.fenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0) as WebGLSync,
        before,
        issued,
        blended ? this.costKey(this.outgoing as Layer) : null,
        this.costKey(layer),
        rW * rH,
        size.width * size.height,
      );
    }
    this.frameSync = gl.fenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0);
    this.frameSubmitted = performance.now();
    this.frameGpuMs = undefined;
    clearTimeout(this.frameTimer);
    this.frameTimer = setTimeout(() => {
      if (!this.disposed) this.frameGpuMs = this.frameSignalled();
    }, GPU_BUDGET_MS);
    // Every frame of the fade reads its own grant, last of all its commands, in place of a read
    // the GPU had not finished: the next draw takes the word only if the GPU has finished this
    // whole frame, so the read waits behind nothing this renderer drew (Codex round 28).
    if (fading) this.readGrant(L);
  }

  /** Withdraws the last frame drawn, before it is painted: the canvas shows the limiter's previous
   * output again and the limiter's state goes back to before the frame. A host calls it when the
   * slot's size changes between a draw and its paint, so a frame judged against the old area limit
   * is never shown in the new slot (Codex round 18); the next draw starts the fade from the frame
   * that was on screen. Black and the frames of a fade stand. Before the frame that started there
   * was no frame, only black, so withdrawing it leaves black and no frame, with no fade of a
   * frame nobody saw (Codex round 26). The black then runs BLACK_S again before the next start:
   * a slot still moving frees and allocates the targets once in that time at most, not at every
   * frame (Codex round 28). */
  withdraw(): void {
    const u = this.undo;
    const size = this.size;
    this.undo = null;
    if (!u || !size) return;
    this.flash.clockMs = u.clockMs;
    this.flash.refillCarry = u.carry;
    this.flash.spent = u.spent;
    // If the withdrawn frame was a replacement's first draw, that visual is undrawn again. An
    // instant replacement installed after the draw is undrawn too and must stay so: restoring
    // the draw's false would let the old picture be held as the new one's (CORE-4757).
    this.undrawn ||= u.undrawn;
    this.grantSettled = false;
    this.dropGrantRead();
    if (u.started) {
      this.endSwitch();
      this.freeSize();
      this.resetBlack();
      this.blackShown = true;
      this.presentBlack();
      return;
    }
    size.limiter.cur = u.cur;
    this.showLimited(size);
  }

  /** Drops the frame on screen with no fade, for a slot with no pixels (a hidden or docked
   * player): nothing of the frame is in view, so there is nothing to fade, and a frame kept
   * through it would be back, clipped as it was, when the slot has pixels again, with no
   * granted rise (Codex round 30). The canvas is black and the frame's targets and trackers
   * are gone. The next frame starts as the first does: after BLACK_S of black, at a geometry
   * asked for twice running, black with every budget spent. */
  drop(): void {
    this.undo = null;
    // No request has a texel of zero: the next draw's is not the one asked for before.
    this.asked.texel = 0;
    const size = this.size;
    if (size) {
      this.fadeLeft = 0;
      this.endSwitch();
      this.freeSize();
      this.resetBlack();
    }
    if (size || !this.blackShown) this.presentBlack();
    this.blackShown = true;
  }

  // Whether the black before a start has been credited long enough (BLACK_S).
  private get blackOver(): boolean {
    return this.blackMs - this.blackLongestMs >= BLACK_S * 1000 - 1e-3;
  }

  private resetBlack(): void {
    this.blackMs = 0;
    this.blackLongestMs = 0;
  }

  // Black to the canvas: all it shows with no frame on screen.
  private presentBlack(): void {
    const gl = this.gl;
    gl.bindFramebuffer(gl.FRAMEBUFFER, null);
    gl.clearColor(0, 0, 0, 1);
    gl.clear(gl.COLOR_BUFFER_BIT);
  }

  // The limited frame to the canvas: its texels in view only, the rest black, so the canvas shows
  // no texel the limiter has not judged in view (Codex round 17). GL rows run bottom-up, so the
  // top-left anchored visible rows are the top ones.
  private showLimited(size: Size): void {
    const gl = this.gl;
    const L = size.limiter;
    const { height: H, visibleWidth: vw, visibleHeight: vh } = size;
    gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, null);
    gl.clearColor(0, 0, 0, 1);
    gl.clear(gl.COLOR_BUFFER_BIT);
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, L.fOut[L.cur]);
    gl.blitFramebuffer(0, H - vh, vw, H, 0, H - vh, vw, H, gl.COLOR_BUFFER_BIT, gl.NEAREST);
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, null);
  }

  /** The frame on screen, or null while there is none: its size in texels, the texel's side in
   * physical pixels and the whole texels in view, from the top left. Only a start changes it.
   * The host keeps the canvas at this size, clipped to these texels, until the frame is black
   * and gone, whatever size the slot is by then: the canvas's extent follows only what a draw
   * judged, never the slot's layout, so a slot that shrinks and grows neither hides a lit pixel
   * nor brings one back (Codex rounds 24, 29). The same object for as long as the frame stands,
   * so reading it allocates nothing. */
  get shown(): Readonly<Geometry> | null {
    return this.size;
  }

  /** Includes time spent loading a selection before its first blended frame. */
  get switching(): boolean {
    return !!this.outgoing || !!this.pending || this.wanted?.id !== this.visual?.visual.id;
  }

  /** Holding the last limited frame for input needs no GPU readback. A resize,
   * fade or withdrawn picture must still pass through the usual draw path. */
  canHoldPicture(
    width: number,
    height: number,
    texel: number,
    slotWidth: number,
    slotHeight: number,
  ): boolean {
    return (
      !!this.size &&
      !this.undrawn &&
      this.fadeLeft === 0 &&
      !this.flash.spent &&
      sameGeometry(this.size, setGeometry(this.want, width, height, texel, slotWidth, slotHeight))
    );
  }

  /** Whether the picture can be held for this request while playback is paused. */
  settled(
    width: number,
    height: number,
    texel: number,
    slotWidth = width * texel,
    slotHeight = height * texel,
  ): boolean {
    // Written over the request of two draws ago, which no draw reads again.
    const want = setGeometry(this.want, width, height, texel, slotWidth, slotHeight);
    const size = this.size;
    // With no frame the canvas is black: all a slot with no whole texel in view ever shows.
    if (!size) return this.blackOver && (want.visibleWidth < 1 || want.visibleHeight < 1);
    if (this.fadeLeft > 0 || !sameGeometry(size, want)) return false;
    // A grant state the host wrote spent has judged no frame, so its clear held bits say nothing
    // about the input: a withdrawn first draw would otherwise hold black (Codex round 24).
    if (this.flash.spent) return false;
    if (this.grantSettled) return true;
    // A denied direction can leave a steady input held, so the last frame's grant decides
    // whether to stop drawing. Its read takes a frame or more, and the frame is held meanwhile:
    // a draw would make the read stale. An all-admitted result stands until the next draw.
    if (!this.grantSync) {
      this.readGrant(size.limiter);
      return this.grantSync !== null;
    }
    const clear = this.grantRead();
    if (clear === null) return this.grantSync !== null;
    this.grantSettled = clear;
    return clear;
  }

  // Starts a read of the last grant word: into the pack buffer, behind a fence, so nothing waits
  // for the GPU. The caller has issued every command of its frame: the fence is the last of them.
  private readGrant(L: Limiter): void {
    const gl = this.gl;
    this.dropGrantRead();
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, L.fG[L.cur]);
    gl.bindBuffer(gl.PIXEL_PACK_BUFFER, this.grantPbo);
    gl.readPixels(0, 0, 1, 1, gl.RGBA_INTEGER, gl.UNSIGNED_INT, 0);
    gl.bindBuffer(gl.PIXEL_PACK_BUFFER, null);
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, null);
    this.grantSync = gl.fenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0);
    gl.flush();
  }

  // The read in flight, if the GPU has finished it: whether the frame it read showed its input
  // exactly, at every pixel. Null while the GPU has not, or with no read. Called before a draw
  // issues anything, with the fence passed, getBufferSubData has no command of this renderer's
  // frames to wait behind. Commands issued between frames (an artwork upload, a visual's
  // compile) and the browser's own round trip to its GPU process can still delay it.
  private grantRead(): boolean | null {
    const gl = this.gl;
    const sync = this.grantSync;
    if (!sync) return null;
    const status = gl.clientWaitSync(sync, 0, 0);
    if (status === gl.TIMEOUT_EXPIRED) return null;
    gl.deleteSync(sync);
    this.grantSync = null;
    if (status === gl.WAIT_FAILED) return null;
    gl.bindBuffer(gl.PIXEL_PACK_BUFFER, this.grantPbo);
    gl.getBufferSubData(gl.PIXEL_PACK_BUFFER, 0, this.grantWord);
    gl.bindBuffer(gl.PIXEL_PACK_BUFFER, null);
    // Bits 4 to 7 are the directions some pixel fires in that the grant did not admit (Oscillux
    // v0.2.9): clear, the output shows the input exactly (Codex round 18).
    return (this.grantWord[0] & 0xf0) === 0;
  }

  // How long after its submission the GPU had, at most, taken over the last frame drawn; null
  // when it had not finished at the check, or with no frame since the last call. The check at the
  // budget decides; a draw before it (a fast frame, or timers held back with the callbacks) polls
  // now. A check that runs late proves only that the GPU finished by then, so it reports that
  // time, never less (Codex review of CORE-2720). A frame not drawn (black, a withdrawn start)
  // leaves no fence.
  private frameDone(): number | null {
    clearTimeout(this.frameTimer);
    const gpuMs = this.frameGpuMs === undefined ? this.frameSignalled() : this.frameGpuMs;
    this.frameGpuMs = undefined;
    return gpuMs;
  }

  // Polls and releases the frame fence without waiting: the time since submission if the GPU has
  // finished the frame, else null.
  private frameSignalled(): number | null {
    const sync = this.frameSync;
    if (!sync) return null;
    this.frameSync = null;
    const status = this.gl.clientWaitSync(sync, 0, 0);
    if (status === this.gl.TIMEOUT_EXPIRED) {
      if (this.busyFrame) this.gl.deleteSync(this.busyFrame);
      this.busyFrame = sync;
      return null;
    }
    this.gl.deleteSync(sync);
    if (status === this.gl.WAIT_FAILED) return null;
    return performance.now() - this.frameSubmitted;
  }

  // The last frame's fence for a probe of this one, while the GPU is still on that frame; null,
  // and the fence released, when the GPU has finished it or no probe starts.
  private takeBusyFrame(probe: boolean): WebGLSync | null {
    const sync = this.busyFrame;
    this.busyFrame = null;
    if (!sync) return null;
    if (probe && this.gl.clientWaitSync(sync, 0, 0) === this.gl.TIMEOUT_EXPIRED) {
      this.busyCheckedAt = performance.now();
      return sync;
    }
    this.gl.deleteSync(sync);
    return null;
  }

  // Abandons the read in flight: the frame it read is no longer the one on screen.
  private dropGrantRead(): void {
    if (!this.grantSync) return;
    this.gl.deleteSync(this.grantSync);
    this.grantSync = null;
  }

  // Draws a visual from its previous frame into a separate target.
  private drawVisual(
    v: Layer,
    prev: Target,
    next: Target,
    W: number,
    H: number,
    dt: number,
    audio: AudioFrame,
    reducedMotion: boolean,
  ): void {
    const gl = this.gl;
    gl.useProgram(v.program);
    this.setVisualUniforms(v, W, H, dt, audio, reducedMotion);
    bind(gl, 0, v.image);
    bind(gl, 1, prev.tex);
    gl.bindFramebuffer(gl.FRAMEBUFFER, next.fbo);
    gl.viewport(0, 0, W, H);
    gl.drawArrays(gl.TRIANGLES, 0, 3);
  }

  // Oscillux's switch pass from the outgoing frame to the incoming one at progress p, into the
  // blend target at the render size: SwitchBlock switch0 = (p, beatPhase, energy, focus),
  // switch1 = (motion, aspect, style, 0), size = (W, H, 0, 0); textures from, to and photo (the
  // incoming image, which Luma Key does not read).
  private blend(
    size: Pick<Size, "renderWidth" | "renderHeight">,
    from: Target,
    to: Target,
    output: Target,
    p: number,
    audio: AudioFrame,
  ): void {
    const gl = this.gl;
    const W = size.renderWidth;
    const H = size.renderHeight;
    const energy = Math.min(1, Math.max(0, audio.values.level));
    this.switchBlock.set([
      p,
      audio.values.beatPhase,
      energy,
      SWITCH_FOCUS,
      1,
      W / H,
      this.blendStyle,
      0,
      W,
      H,
      0,
      0,
    ]);
    gl.bindBuffer(gl.UNIFORM_BUFFER, this.switchUbo);
    gl.bufferSubData(gl.UNIFORM_BUFFER, 0, this.switchBlock);
    gl.bindBufferBase(gl.UNIFORM_BUFFER, 0, this.switchUbo);
    this.pass(this.switchPass, output.fbo, W, H, [from.tex, to.tex, this.image]);
  }

  /**
   * Sets the visual's image input: the track's artwork, or the neutral stand-in for null. The
   * texture keeps its own copy, so the caller may close the bitmap afterwards. During a switch
   * the outgoing visual keeps the image it had.
   */
  setImage(image: ImageBitmap | null): void {
    if (this.disposed) return;
    const gl = this.gl;
    if (this.outgoing && this.outgoing.image === this.image) {
      this.image = must(gl.createTexture());
      if (this.visual) this.visual.image = this.image;
    }
    gl.bindTexture(gl.TEXTURE_2D, this.image);
    if (image) {
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, gl.RGBA, gl.UNSIGNED_BYTE, image);
    } else {
      const grey = new Uint8Array([128, 128, 128, 255]);
      gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA8, 1, 1, 0, gl.RGBA, gl.UNSIGNED_BYTE, grey);
    }
    filter(gl, gl.LINEAR);
  }

  /** Releases every GL and Oscillux resource; safe on a partly built renderer, and twice. */
  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    const gl = this.gl;
    this.endSwitch();
    this.freeSize();
    clearTimeout(this.frameTimer);
    if (this.frameSync) gl.deleteSync(this.frameSync);
    this.frameSync = null;
    this.takeBusyFrame(false);
    this.endProbe();
    for (const p of this.linked.keys()) this.releaseProgram(p);
    // Fields a failed constructor never reached are undefined; GL treats them as null.
    gl.deleteBuffer(this.quad ?? null);
    gl.deleteBuffer(this.presentUbo ?? null);
    this.flash?.dispose();
    gl.deleteBuffer(this.grantPbo ?? null);
    gl.deleteBuffer(this.switchUbo ?? null);
    gl.deleteTexture(this.image ?? null);
    this.failedNeighbours.clear();
    this.programs.clear();
    this.visual = null;
    this.pending = null;
    this.transition?.free();
    this.governor?.free();
    this.regions?.free();
    this.overlay?.free();
  }

  private setVisualUniforms(
    v: Layer,
    W: number,
    H: number,
    dt: number,
    audio: AudioFrame,
    reducedMotion: boolean,
  ): void {
    const gl = this.gl;
    const at = (name: string) => {
      let loc = v.locations.get(name);
      if (loc === undefined) {
        loc = gl.getUniformLocation(v.program, name);
        v.locations.set(name, loc);
      }
      return loc;
    };
    const t = v.visual;
    gl.uniform2f(at("u.resolution"), W, H);
    gl.uniform1f(at("u.time"), this.time);
    gl.uniform1f(at("u.dt"), dt);
    gl.uniform1f(at("u.sensitivity"), 1);
    const params = visualParameters(t);
    gl.uniform1f(at("u.param0"), params[0]);
    gl.uniform1f(at("u.param1"), params[1]);
    gl.uniform1f(at("u.param2"), params[2]);
    // On RGBA8 the cover's small per-frame steps can round back to black indefinitely.
    const skipCoverEase = t.id === AMBIENT && this.feedbackFormat.internal === gl.RGBA8;
    gl.uniform1f(at("u.trailDecay"), reducedMotion || skipCoverEase ? 0 : t.trailDecay);
    gl.uniform4fv(at("u.accent"), ACCENT);
    gl.uniform4fv(at("u.motion"), MOTION);
    // Oscillux's palette tour: the visual cross-fades through the vivid palettes (CORE-2369).
    gl.uniform4f(at("u.palette"), -1, 0, this.osc.paletteTour(this.time, t.paletteOffset), 0);
    gl.uniform4fv(at("u.presentation0"), PRESENTATION);
    gl.uniform4f(
      at("u.presentation1"),
      this.presentBlock[OVERLAY_FLOAT],
      QUALITY_LADDER[this.level].reduce,
      0,
      0,
    );
    gl.uniform4fv(at("u.safeRect"), SAFE_RECT);
    for (const k of AUDIO_KEYS) gl.uniform1f(at(`u.${k}`), audio.values[k]);
    gl.uniform4fv(at("u.spectrum[0]"), audio.spectrum);
    gl.uniform1i(at("uImage"), 0);
    gl.uniform1i(at("uPrev"), 1);
  }

  // present0 (Oscillux's vivid saturation, no switch, history on, vivid vibrance), the overlay block the wasm
  // core packs for this frame, post0 (no bloom, aberration or grain; dither of one code) and
  // post1 (the frame seed).
  private packPresent(W: number, H: number, dt: number, reducedMotion: boolean): void {
    const o = this.overlay;
    o.viewportWidth = W;
    o.viewportHeight = H;
    o.frameIntervalMs = Math.min(Math.max(dt * 1000, 1e-3), 1000);
    o.reducedMotion = reducedMotion;
    const status = this.regions.pack(o);
    if (status !== 0) throw new Error(`visualizer: overlay ${this.osc.statusString(status)}`);
    const block = this.presentBlock;
    block.set([this.vivid[0], 1, 1, this.vivid[1]]);
    block.set(
      new Float32Array(this.osc.wasmMemory().buffer, this.regions.uniformsPtr(), OVERLAY_BYTES / 4),
      OVERLAY_FLOAT,
    );
    block.set([0, 0, 0, 1, this.presented++ % 16777216, 0, 0, 0], POST_FLOAT);
  }

  private limit(size: Size, shownMs: number, lagMs: number, recentLagMs: number): void {
    // The limiter is fed the presented frame on the time the frames are shown apart, bounded by
    // the paint lag (FrameLimiter.run, CORE-2744); a new judgement means a new grant to read.
    this.flash.run(size.limiter, size.frame, size.width, size.height, shownMs, lagMs, recentLagMs);
    this.grantSettled = false;
  }

  private pass(
    p: WebGLProgram,
    fbo: WebGLFramebuffer,
    w: number,
    h: number,
    inputs: WebGLTexture[],
  ): void {
    const gl = this.gl;
    gl.useProgram(p);
    gl.bindFramebuffer(gl.FRAMEBUFFER, fbo);
    gl.viewport(0, 0, w, h);
    inputs.forEach((t, unit) => bind(gl, unit, t));
    gl.drawArrays(gl.TRIANGLES, 0, 3);
  }

  // Starts a frame at a geometry: new targets, the limiter's output black and tracked black and
  // every budget written spent. This is the only way a frame comes onto the screen, at the first
  // draw and after every black. The host cannot know what the canvas replaces on screen, so the
  // first frame is rationed like any change after a host write, and a resize never hands a strobe
  // a fresh flash budget (CORE-2516, Oscillux shaders/limiter/README.md, "Ping-pong and reset").
  //
  // Its framebuffers are checked complete at every start, every one it allocates
  // (framebuffer): a target whose storage failed is not written, and a limiter that reads its
  // zeros counts nothing over the area limit and passes the frame whole (Codex round 29). With
  // one incomplete the targets are freed, the canvas is black and the start throws: the host
  // turns the visualizer off, or waits for a lost context.
  private start(g: Geometry): Size {
    const gl = this.gl;
    this.incomplete = false;
    const { width: W, height: H } = g;
    const canvas = gl.canvas as HTMLCanvasElement;
    canvas.width = W;
    canvas.height = H;
    const { internal, type } = this.feedbackFormat;
    const render = renderQuality(W, H, this.level);
    const feedback = this.feedbackPair(render.width, render.height, internal, type);
    const frame = this.storage(W, H, gl.RGBA8);
    const history = [0, 1].map(() => {
      const tex = this.texture(W, H, internal, gl.RGBA, type, gl.NEAREST);
      const fbo = this.framebuffer([frame, tex]);
      gl.clearBufferfv(gl.COLOR, 1, [0, 0, 0, 0]);
      return { tex, fbo };
    });
    const window = limiterWindow(W, H, g.texel, g.visibleWidth, g.visibleHeight);
    const { limiter, complete } = this.flash.allocate(W, H, window, !this.fixedChecked);
    if (!complete) this.incomplete = true;
    this.size = {
      ...g,
      renderWidth: render.width,
      renderHeight: render.height,
      feedback,
      frame,
      history,
      limiter,
    };
    if (this.incomplete) {
      this.freeSize();
      this.presentBlack();
      throw new Error("visualizer: incomplete framebuffer");
    }
    this.fixedChecked = true;
    return this.size;
  }

  // Moves the visual to a governor level between switches: only its feedback pair is rebuilt,
  // at the new render size, with the last frame scaled in so the trails carry on. The present
  // history and the flash limiter stay at the canvas size and keep their state.
  private setLevel(size: Size, level: number): void {
    if (level === this.level) return;
    this.level = Math.min(TOP_LEVEL, Math.max(0, level));
    const render = renderQuality(size.width, size.height, this.level);
    if (render.width === size.renderWidth && render.height === size.renderHeight) return;
    const { internal, type } = this.feedbackFormat;
    const feedback = this.feedbackPair(render.width, render.height, internal, type, false);
    this.copy(
      size.feedback[0],
      size.renderWidth,
      size.renderHeight,
      feedback[0],
      render.width,
      render.height,
    );
    for (const t of size.feedback) {
      this.gl.deleteTexture(t.tex);
      this.gl.deleteFramebuffer(t.fbo);
    }
    size.feedback = feedback;
    size.renderWidth = render.width;
    size.renderHeight = render.height;
  }

  // The key of a visual's cost: its id at the current level, whose detail the cost includes.
  private costKey(layer: Layer): string {
    return `${layer.visual.id}|${this.level}`;
  }

  // The scale of a switch from the current visual to `incoming`, from the costs measured so far.
  private switchScale(size: Size, current: Layer | null, incoming: Visual): number {
    if (!this.costs || !current) return 1;
    return this.costs.scale(
      this.costKey(current),
      `${incoming.id}|${this.level}`,
      size.renderWidth * size.renderHeight,
      size.width * size.height,
    );
  }

  // Readies the targets of a switch below the render size: the outgoing visual's last frame
  // scaled into them and the incoming visual's pair black. Targets kept from an earlier switch
  // serve while they are no larger than this one needs and no smaller than MIN_SWITCH_SCALE
  // allows, so the scale only steps down within a render size: allocating at the start of a
  // switch can stall several refreshes, the moment the switch is meant to keep smooth.
  private startReduced(size: Size, scale: number): void {
    const w = Math.max(1, Math.round(size.renderWidth * scale));
    const h = Math.max(1, Math.round(size.renderHeight * scale));
    const minW = Math.round(size.renderWidth * MIN_SWITCH_SCALE);
    const minH = Math.round(size.renderHeight * MIN_SWITCH_SCALE);
    let r = this.reduced;
    const fits = (t: ReducedSwitch) =>
      t.renderWidth <= w && t.renderHeight <= h && t.renderWidth >= minW && t.renderHeight >= minH;
    if (!r || !fits(r)) {
      this.freeReduced();
      const { internal, type } = this.feedbackFormat;
      const targets = [0, 1, 2].map(() => {
        const tex = this.texture(w, h, internal, this.gl.RGBA, type, this.gl.LINEAR);
        return { tex, fbo: this.framebuffer([tex], false) };
      });
      r = { targets, renderWidth: w, renderHeight: h, active: false };
      this.reduced = r;
    }
    // Targets kept from an earlier switch may be smaller than this one asked for: fill them whole.
    this.copy(
      size.feedback[0],
      size.renderWidth,
      size.renderHeight,
      r.targets[2],
      r.renderWidth,
      r.renderHeight,
    );
    this.clearFeedback([r.targets[0], r.targets[1]]);
    r.active = true;
  }

  private freeReduced(): void {
    const r = this.reduced;
    if (!r) return;
    this.reduced = null;
    for (const t of r.targets) {
      this.gl.deleteTexture(t.tex);
      this.gl.deleteFramebuffer(t.fbo);
    }
  }

  // Measures a frame's GPU time from fences polled without waiting (CORE-4757): from its
  // first pass, or from the end of the frame before it if that came later, to its end. That end
  // is placed between the last check that missed it (or the first pass, if none did) and the poll
  // that sees it.
  private startProbe(
    end: WebGLSync,
    before: WebGLSync | null,
    issued: number,
    outKey: string | null,
    inKey: string,
    pixels: number,
    canvas: number,
  ): void {
    const now = performance.now();
    this.probeAt = now + PROBE_INTERVAL_MS;
    // With no frame before, the GPU may have finished the first passes and waited on the rest
    // while they were still being issued: a submission longer than a poll's gap cannot be
    // told apart from GPU time, so it is not timed at all.
    if (!before && now - issued > PROBE_GAP_MS) {
      this.gl.deleteSync(end);
      return;
    }
    this.probe = {
      end,
      before,
      start: before ? null : issued,
      submitted: now,
      // With no frame before, its end is bounded from the first pass.
      polled: before ? this.busyCheckedAt : issued,
      outKey,
      inKey,
      pixels,
      canvas,
    };
    this.probeTimer = setTimeout(() => this.pollProbe(), PROBE_POLL_MS);
  }

  private pollProbe(): void {
    const probe = this.probe;
    if (!probe || this.disposed) return;
    const gl = this.gl;
    const now = performance.now();
    const seen = (probe.polled + now) / 2;
    const precise = now - probe.polled <= PROBE_GAP_MS;
    probe.polled = now;
    const signalled = (sync: WebGLSync): boolean | null => {
      const status = gl.clientWaitSync(sync, 0, 0);
      return status === gl.WAIT_FAILED ? null : status !== gl.TIMEOUT_EXPIRED;
    };
    if (probe.start === null && probe.before) {
      const done = signalled(probe.before);
      if (done === null) return this.endProbe();
      if (done) {
        // Seen with the frame's own end, the two cannot be told apart.
        const ended = signalled(probe.end);
        if (ended !== false || !precise) return this.endProbe();
        probe.start = seen;
      }
    } else if (probe.start !== null) {
      const ended = signalled(probe.end);
      if (ended === null) return this.endProbe();
      if (ended) {
        if (precise) {
          const { outKey, inKey, pixels, canvas } = probe;
          const ms = seen - probe.start;
          if (outKey) this.costs.recordSwitch(outKey, inKey, ms, pixels, canvas);
          else this.costs.recordFrame(inKey, ms, pixels, canvas);
        }
        return this.endProbe();
      }
    }
    if (now - probe.submitted > PROBE_LIMIT_MS) return this.endProbe();
    this.probeTimer = setTimeout(() => this.pollProbe(), PROBE_POLL_MS);
  }

  private endProbe(): void {
    clearTimeout(this.probeTimer);
    const probe = this.probe;
    this.probe = null;
    if (!probe) return;
    this.gl.deleteSync(probe.end);
    if (probe.before) this.gl.deleteSync(probe.before);
  }

  // Copies one target into another, scaling with linear filtering when the sizes differ.
  private copy(from: Target, fw: number, fh: number, to: Target, tw: number, th: number): void {
    const gl = this.gl;
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, from.fbo);
    gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, to.fbo);
    const scaled = fw !== tw || fh !== th;
    gl.blitFramebuffer(
      0,
      0,
      fw,
      fh,
      0,
      0,
      tw,
      th,
      gl.COLOR_BUFFER_BIT,
      scaled ? gl.LINEAR : gl.NEAREST,
    );
    gl.bindFramebuffer(gl.READ_FRAMEBUFFER, null);
    gl.bindFramebuffer(gl.DRAW_FRAMEBUFFER, null);
  }

  // Clears feedback targets to the black a fresh pair starts from.
  private clearFeedback(targets: Target[]): void {
    const gl = this.gl;
    for (const t of targets) {
      gl.bindFramebuffer(gl.FRAMEBUFFER, t.fbo);
      gl.clearBufferfv(gl.COLOR, 0, [0, 0, 0, 1]);
    }
  }

  private feedbackPair(
    W: number,
    H: number,
    internal: number,
    type: number,
    verify = true,
  ): Target[] {
    const gl = this.gl;
    return [0, 1].map(() => {
      const tex = this.texture(W, H, internal, gl.RGBA, type, gl.LINEAR);
      const fbo = this.framebuffer([tex], verify);
      gl.clearBufferfv(gl.COLOR, 0, [0, 0, 0, 1]);
      return { tex, fbo };
    });
  }

  // Frees the frame's targets.
  private freeSize(): void {
    this.dropGrantRead();
    this.freeReduced();
    const s = this.size;
    if (!s) return;
    const gl = this.gl;
    const L = s.limiter;
    for (const t of [...s.feedback, ...s.history]) {
      gl.deleteTexture(t.tex);
      gl.deleteFramebuffer(t.fbo);
    }
    gl.deleteTexture(s.frame);
    this.flash.free(L);
    this.size = null;
  }

  private texture(
    w: number,
    h: number,
    internal: number,
    format: number,
    type: number,
    mode: number,
  ) {
    const gl = this.gl;
    const t = must(gl.createTexture());
    gl.bindTexture(gl.TEXTURE_2D, t);
    gl.texImage2D(gl.TEXTURE_2D, 0, internal, w, h, 0, format, type, null);
    filter(gl, mode);
    return t;
  }

  private storage(w: number, h: number, internal: number): WebGLTexture {
    const gl = this.gl;
    const t = must(gl.createTexture());
    gl.bindTexture(gl.TEXTURE_2D, t);
    gl.texStorage2D(gl.TEXTURE_2D, 1, internal, w, h);
    filter(gl, gl.NEAREST);
    return t;
  }

  // checkFramebufferStatus waits on the GPU process, including any shader still compiling in
  // parallel (over 500 ms seen on a switch), so the targets a switch or a governor level adds
  // skip it: they hold the visual's picture, which the limiter judges whatever it is, in the
  // feedback format start checked. A start checks every target it builds at its size: an
  // allocation that fails at one size can succeed at another (Codex round 29), and either
  // target of a pair can fail alone, which alternating between them would show as a flash
  // (Codex round 31). The limiter's fixed-size targets are the same at every start, so those
  // are checked at the renderer's first start only, and nothing is checked while a visual
  // compiles (draw, Codex round 30). start reads the result.
  private framebuffer(attachments: WebGLTexture[], verify = true): WebGLFramebuffer {
    const gl = this.gl;
    const f = must(gl.createFramebuffer());
    gl.bindFramebuffer(gl.FRAMEBUFFER, f);
    attachments.forEach((t, i) =>
      gl.framebufferTexture2D(gl.FRAMEBUFFER, gl.COLOR_ATTACHMENT0 + i, gl.TEXTURE_2D, t, 0),
    );
    gl.drawBuffers(attachments.map((_, i) => gl.COLOR_ATTACHMENT0 + i));
    if (verify && gl.checkFramebufferStatus(gl.FRAMEBUFFER) !== gl.FRAMEBUFFER_COMPLETE) {
      this.incomplete = true;
    }
    return f;
  }

  private link(vertex: string, fragment: string): WebGLProgram {
    const p = this.compile(vertex, fragment);
    this.check(p);
    return p;
  }

  // Starts compiling and linking a program; check() reads the result, which waits for the
  // driver unless it has finished.
  private compile(vertex: string, fragment: string): WebGLProgram {
    const gl = this.gl;
    const p = must(gl.createProgram());
    const shaders: WebGLShader[] = [];
    this.linked.set(p, shaders);
    try {
      for (const [type, source] of [
        [gl.VERTEX_SHADER, vertex],
        [gl.FRAGMENT_SHADER, fragment],
      ] as const) {
        const s = must(gl.createShader(type));
        shaders.push(s);
        gl.shaderSource(s, source);
        gl.compileShader(s);
        gl.attachShader(p, s);
      }
      gl.bindAttribLocation(p, 0, "aPos");
      gl.linkProgram(p);
      return p;
    } catch (err) {
      this.releaseProgram(p);
      throw err;
    }
  }

  private releaseProgram(program: WebGLProgram): void {
    const shaders = this.linked.get(program);
    if (!shaders) return;
    this.linked.delete(program);
    this.gl.deleteProgram(program);
    for (const shader of shaders) this.gl.deleteShader(shader);
  }

  private check(p: WebGLProgram): void {
    const gl = this.gl;
    if (gl.getProgramParameter(p, gl.LINK_STATUS) || gl.isContextLost()) return;
    for (const s of gl.getAttachedShaders(p) ?? []) {
      if (!gl.getShaderParameter(s, gl.COMPILE_STATUS)) {
        throw new Error(`visualizer: shader: ${gl.getShaderInfoLog(s)}`);
      }
    }
    throw new Error(`visualizer: program: ${gl.getProgramInfoLog(p)}`);
  }
}

function must<T>(value: T | null): T {
  if (value === null) throw new Error("visualizer: WebGL object refused");
  return value;
}
