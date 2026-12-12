// The visualizer's audio analysis (CORE-2209): Oscillux's DSP, mapper and reaction sampler fed,
// frame by frame, with the sound the player is making. The sound is read from the Web Audio
// node that carries it (the gapless player's decoded track, or the element's own source node)
// through an AnalyserNode, so every item the player can route gets a reacting visual, at bounded
// memory and with no second fetch of the track.
import type { Oscillux } from "./oscillux";

/** Samples the tap holds: the most a frame can read, about 0.17 s at 48 kHz. */
export const TAP_SIZE = 8192;
const CHUNK = 4096;
// A heard time this far from what is analysed (a seek, a track change) restarts the chain there.
const JUMP_MS = 2000;
// Audio a new chain analyses before it is shown, so its levels and beat clock settle first.
const SETTLE_MS = 500;

/** The mapped values a visual reads, in the sampler's output order. */
const MAPPED = [
  "amplitude",
  "level",
  "bass",
  "mid",
  "treble",
  "onset",
  "bassImpact",
  "flux",
  "spectralCentroid",
] as const;

/** Every scalar audio uniform a visual declares. */
export const AUDIO_KEYS = [
  ...MAPPED,
  "beat",
  "beatPhase",
  "beatCount",
  "barPhase",
  "downbeat",
] as const;
export type AudioKey = (typeof AUDIO_KEYS)[number];

export interface AudioFrame {
  values: Record<AudioKey, number>;
  /** 64 spectrum bands. */
  spectrum: Float32Array;
}

/** A silent frame, for a visual drawn while no analysis is ready. */
export function silentFrame(): AudioFrame {
  const values = Object.fromEntries(AUDIO_KEYS.map((k) => [k, 0])) as Record<AudioKey, number>;
  return { values, spectrum: new Float32Array(64) };
}

interface Chain {
  rate: number;
  config: InstanceType<Oscillux["DspConfig"]>;
  dsp: InstanceType<Oscillux["Dsp"]>;
  mapper: InstanceType<Oscillux["Mapper"]>;
  sampler: InstanceType<Oscillux["ReactionSampler"]>;
  latencyMs: number;
  /** The media time the chain started at, ms. */
  start: number;
  /** The media time of the newest analysed frame, ms. */
  last: number;
  /** Whether the sampler has given a frame since the chain started. */
  sampled: boolean;
}

interface Tap {
  node: AudioNode;
  analyser: AnalyserNode;
  /** The context time of the last read. */
  at: number;
}

/** Oscillux's reaction values for the sound the player is making, read as it plays. */
export class LiveAnalysis {
  private readonly osc: Oscillux;
  private chain: Chain | null = null;
  private tap: Tap | null = null;
  private readonly pcm = new Float32Array(TAP_SIZE);
  private readonly frame = silentFrame();

  constructor(osc: Oscillux) {
    this.osc = osc;
  }

  /**
   * The reaction values for the sound `source` carries, heard at media time `heardMs`, or null
   * before the analysis has any. The sound read since the last call is analysed first while
   * `playing`; a paused player feeds nothing.
   */
  sample(source: AudioNode | null, heardMs: number, playing: boolean): AudioFrame | null {
    if (!source) {
      this.dropTap();
      return null;
    }
    const tap = this.tapFor(source);
    const rate = source.context.sampleRate;
    let chain = this.chain;
    if (
      !chain ||
      chain.rate !== rate ||
      heardMs < chain.last - JUMP_MS ||
      heardMs > chain.last + JUMP_MS
    ) {
      chain = this.restart(heardMs, rate);
    }
    const now = source.context.currentTime;
    const fresh = playing ? Math.round((now - tap.at) * rate) : 0;
    tap.at = now;
    if (fresh > 0) {
      const n = Math.min(fresh, TAP_SIZE);
      tap.analyser.getFloatTimeDomainData(this.pcm);
      this.feed(chain, this.pcm.subarray(TAP_SIZE - n));
    }
    return this.read(chain);
  }

  free(): void {
    this.dropTap();
    this.dropChain();
  }

  // The tap on `node`, made when the sound moves to it. Its first read takes nothing: the
  // analyser's history is from before the move.
  private tapFor(node: AudioNode): Tap {
    if (this.tap?.node === node) return this.tap;
    this.dropTap();
    const analyser = node.context.createAnalyser();
    analyser.fftSize = TAP_SIZE;
    node.connect(analyser);
    this.tap = { node, analyser, at: node.context.currentTime };
    return this.tap;
  }

  // A new chain at the heard time and the tap's rate.
  private restart(startMs: number, rate: number): Chain {
    this.dropChain();
    const osc = this.osc;
    const config = new osc.DspConfig();
    config.behaviorVersion = 4;
    config.sampleRateHz = rate;
    config.spectrumMaxHz = Math.min(config.spectrumMaxHz, rate / 2);
    const problem = config.validate();
    if (problem !== undefined) {
      config.free();
      throw new Error(`visualizer: DSP config ${problem}`);
    }
    const dsp = new osc.Dsp(config, CHUNK, Math.ceil(CHUNK / config.hopSamples) + 2);
    if (dsp.beginSegment(startMs, false) !== 0) {
      dsp.free();
      config.free();
      throw new Error("visualizer: DSP segment refused");
    }
    const mapping = osc.MappingConfig.fromDsp(config);
    const mapper = new osc.Mapper(mapping);
    mapping.free();
    mapper.setLevelSource(osc.LevelSource.Relative);
    const reaction = new osc.ReactionConfig(4, rate);
    reaction.capacity = 1024;
    reaction.outputLatencyMs = 0;
    const latencyMs = reaction.analysisLatencyMs;
    const sampler = new osc.ReactionSampler(reaction);
    reaction.free();
    this.chain = {
      rate,
      config,
      dsp,
      mapper,
      sampler,
      latencyMs,
      start: startMs,
      last: startMs,
      sampled: false,
    };
    return this.chain;
  }

  // Analyses `pcm`, which follows what the chain was last fed.
  private feed(chain: Chain, pcm: Float32Array): void {
    const { dsp, mapper, sampler } = chain;
    let at = 0;
    while (at < pcm.length) {
      const n = Math.min(CHUNK, pcm.length - at);
      new Float32Array(this.osc.wasmMemory().buffer, dsp.inputPtr(), n).set(
        pcm.subarray(at, at + n),
      );
      if (dsp.pushExt(n, 1) !== 0) throw new Error("visualizer: DSP push refused");
      const view = new DataView(this.osc.wasmMemory().buffer);
      const frameBytes = dsp.frameBytes();
      for (let i = 0; i < dsp.produced(); i++) {
        mapper.processExt(dsp, i, false);
        const mediaTime = view.getFloat64(dsp.outputPtr() + i * frameBytes + 16, true);
        if (sampler.pushWithBeat(mediaTime, mapper, dsp, i) !== 0) {
          sampler.reset();
          sampler.pushWithBeat(mediaTime, mapper, dsp, i);
        }
        chain.last = mediaTime;
      }
      const consumed = dsp.consumed();
      if (consumed <= 0) break;
      at += consumed;
    }
  }

  // The values of the newest frame the analysis can describe: the sound arrives as it is
  // heard, so the reaction trails it by the analysis latency. A new chain shows nothing until
  // it has settled; between frames the last values hold.
  private read(chain: Chain): AudioFrame | null {
    if (chain.last - chain.start < SETTLE_MS) return null;
    const s = chain.sampler;
    if (s.sample(chain.last - chain.latencyMs - 1) !== 0) return chain.sampled ? this.frame : null;
    chain.sampled = true;
    const memory = this.osc.wasmMemory().buffer;
    const mapped = new Float64Array(memory, s.outputPtr(), MAPPED.length);
    const values = this.frame.values;
    for (let i = 0; i < MAPPED.length; i++) values[MAPPED[i]] = mapped[i];
    this.frame.spectrum.set(new Float32Array(memory, s.outputPtr() + MAPPED.length * 8, 64));
    values.beat = s.beat();
    values.beatPhase = s.beatPhase();
    values.beatCount = s.beatCount();
    values.barPhase = s.barPhase();
    values.downbeat = s.downbeat();
    return this.frame;
  }

  private dropTap(): void {
    const tap = this.tap;
    if (!tap) return;
    this.tap = null;
    try {
      tap.node.disconnect(tap.analyser);
    } catch {
      // A closed context's nodes are already let go.
    }
  }

  private dropChain(): void {
    const chain = this.chain;
    if (!chain) return;
    this.chain = null;
    chain.sampler.free();
    chain.mapper.free();
    chain.dsp.free();
    chain.config.free();
  }
}

/**
 * Eases `shown` toward `target` by weight w (0..1) in place: the levels and spectrum glide so a
 * track change or a late analysis does not snap the visual. Beat phase and count are clock
 * values, not levels, so they are taken from the target as they are.
 */
export function easeFrame(shown: AudioFrame, target: AudioFrame, w: number): AudioFrame {
  for (const key of MAPPED) shown.values[key] += (target.values[key] - shown.values[key]) * w;
  for (const key of ["beat", "beatPhase", "beatCount", "barPhase", "downbeat"] as const) {
    shown.values[key] = target.values[key];
  }
  for (let i = 0; i < shown.spectrum.length; i++) {
    shown.spectrum[i] += (target.spectrum[i] - shown.spectrum[i]) * w;
  }
  return shown;
}
