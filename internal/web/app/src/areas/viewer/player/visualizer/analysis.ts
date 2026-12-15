// The visualizer's audio analysis (CORE-2209): Oscillux's DSP, mapper and reaction sampler fed,
// frame by frame, with the sound the player is making. The sound is read from the Web Audio
// node that carries it (the gapless player's decoded track, or the element's own source node)
// through an AnalyserNode, so every item the player can route gets a reacting visual, at bounded
// memory and with no second fetch of the track. On native-HLS browsers where the element cannot
// be routed through Web Audio and gapless decoded output is absent, TrackAnalysis + decodeTrack
// provide a bounded decoded-track fallback.
import { MAX_DECODED_SECONDS, probeDuration } from "../useGaplessAudio";
import type { Oscillux } from "./oscillux";

/** The fallback decoded-track analysis rate: mono at 24 kHz keeps a track near 5.8 MB/min. */
export const ANALYSIS_RATE = 24000;
/** Samples the tap holds: the most a frame can read, about 0.17 s at 48 kHz. */
export const TAP_SIZE = 8192;
const CHUNK = 4096;
// Audio before a seek target fed to a new chain, so its levels and beat clock settle first.
const WARMUP_MS = 3000;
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
  sink?: GainNode;
  /** The context time of the last read. */
  at: number;
}

function createDspConfig(osc: Oscillux, rate: number): InstanceType<Oscillux["DspConfig"]> {
  const config = new osc.DspConfig();
  config.behaviorVersion = 4;
  config.sampleRateHz = rate;
  config.spectrumMaxHz = Math.min(config.spectrumMaxHz, rate / 2);
  const problem = config.validate();
  if (problem !== undefined) {
    config.free();
    throw new Error(`visualizer: DSP config ${problem}`);
  }
  return config;
}

function startDspChain(
  osc: Oscillux,
  config: InstanceType<Oscillux["DspConfig"]>,
  rate: number,
  startMs: number,
): {
  dsp: InstanceType<Oscillux["Dsp"]>;
  mapper: InstanceType<Oscillux["Mapper"]>;
  sampler: InstanceType<Oscillux["ReactionSampler"]>;
  latencyMs: number;
} {
  const dsp = new osc.Dsp(config, CHUNK, Math.ceil(CHUNK / config.hopSamples) + 2);
  if (dsp.beginSegment(startMs, false) !== 0) {
    dsp.free();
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
  return { dsp, mapper, sampler, latencyMs };
}

function pushDspChunk(
  osc: Oscillux,
  dsp: InstanceType<Oscillux["Dsp"]>,
  mapper: InstanceType<Oscillux["Mapper"]>,
  sampler: InstanceType<Oscillux["ReactionSampler"]>,
  chunk: Float32Array,
  lastMs: number,
): { consumed: number; last: number } {
  new Float32Array(osc.wasmMemory().buffer, dsp.inputPtr(), chunk.length).set(chunk);
  if (dsp.pushExt(chunk.length, 1) !== 0) throw new Error("visualizer: DSP push refused");
  const view = new DataView(osc.wasmMemory().buffer);
  const frameBytes = dsp.frameBytes();
  let last = lastMs;
  for (let i = 0; i < dsp.produced(); i++) {
    mapper.processExt(dsp, i, false);
    const mediaTime = view.getFloat64(dsp.outputPtr() + i * frameBytes + 16, true);
    if (sampler.pushWithBeat(mediaTime, mapper, dsp, i) !== 0) {
      sampler.reset();
      sampler.pushWithBeat(mediaTime, mapper, dsp, i);
    }
    last = mediaTime;
  }
  return { consumed: dsp.consumed(), last };
}

function fillAudioFrame(
  osc: Oscillux,
  sampler: InstanceType<Oscillux["ReactionSampler"]>,
  frame: AudioFrame,
): AudioFrame {
  const memory = osc.wasmMemory().buffer;
  const mapped = new Float64Array(memory, sampler.outputPtr(), MAPPED.length);
  const values = frame.values;
  for (let i = 0; i < MAPPED.length; i++) values[MAPPED[i]] = mapped[i];
  frame.spectrum.set(new Float32Array(memory, sampler.outputPtr() + MAPPED.length * 8, 64));
  values.beat = sampler.beat();
  values.beatPhase = sampler.beatPhase();
  values.beatCount = sampler.beatCount();
  values.barPhase = sampler.barPhase();
  values.downbeat = sampler.downbeat();
  return frame;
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
    let sink: GainNode | undefined;
    if (typeof node.context.createGain === "function" && node.context.destination) {
      sink = node.context.createGain();
      sink.gain.value = 0;
      analyser.connect(sink);
      sink.connect(node.context.destination);
    }
    this.tap = { node, analyser, sink, at: node.context.currentTime };
    return this.tap;
  }

  // A new chain at the heard time and the tap's rate.
  private restart(startMs: number, rate: number): Chain {
    this.dropChain();
    const config = createDspConfig(this.osc, rate);
    let started: ReturnType<typeof startDspChain>;
    try {
      started = startDspChain(this.osc, config, rate, startMs);
    } catch (err) {
      config.free();
      throw err;
    }
    this.chain = {
      rate,
      config,
      ...started,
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
      const { consumed, last } = pushDspChunk(
        this.osc,
        dsp,
        mapper,
        sampler,
        pcm.subarray(at, at + n),
        chain.last,
      );
      chain.last = last;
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
    return fillAudioFrame(this.osc, s, this.frame);
  }

  private dropTap(): void {
    const tap = this.tap;
    if (!tap) return;
    this.tap = null;
    const disconnect = (fn: () => void) => {
      try {
        fn();
      } catch {
        // A closed context's nodes are already let go.
      }
    };
    disconnect(() => tap.node.disconnect(tap.analyser));
    disconnect(() => tap.analyser.disconnect?.());
    disconnect(() => tap.sink?.disconnect?.());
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
 * Fetches a direct-play stream and decodes it to mono at the analysis rate, or null for an item
 * longer than the gapless player's decode cap (or of no declared length): decoding a long
 * recording whole would hold hundreds of megabytes and could take the tab, and playback, down.
 */
export async function decodeTrack(url: string, signal: AbortSignal): Promise<Float32Array | null> {
  const seconds = await probeDuration(url, signal);
  signal.throwIfAborted();
  if (!(seconds <= MAX_DECODED_SECONDS)) return null;
  const res = await fetch(url, { signal, credentials: "same-origin" });
  if (!res.ok) throw new Error(`visualizer: stream ${res.status}`);
  const bytes = await res.arrayBuffer();
  signal.throwIfAborted();
  const buffer = await new OfflineAudioContext(1, 1, ANALYSIS_RATE).decodeAudioData(bytes);
  if (buffer.duration > MAX_DECODED_SECONDS) return null;
  if (buffer.numberOfChannels === 1) return buffer.getChannelData(0);
  const mono = new Float32Array(buffer.length);
  for (let c = 0; c < buffer.numberOfChannels; c++) {
    const data = buffer.getChannelData(c);
    for (let i = 0; i < mono.length; i++) mono[i] += data[i];
  }
  const scale = 1 / buffer.numberOfChannels;
  for (let i = 0; i < mono.length; i++) mono[i] *= scale;
  return mono;
}

interface TrackChain {
  dsp: InstanceType<Oscillux["Dsp"]>;
  mapper: InstanceType<Oscillux["Mapper"]>;
  sampler: InstanceType<Oscillux["ReactionSampler"]>;
  /** The next PCM index to feed. */
  at: number;
  /** The media time of the newest analysed frame, ms. */
  last: number;
}

/** Oscillux's reaction values for one decoded track, sampled at any media time. */
export class TrackAnalysis {
  private readonly osc: Oscillux;
  private readonly pcm: Float32Array;
  private readonly config: InstanceType<Oscillux["DspConfig"]>;
  private readonly latencyMs: number;
  private chain: TrackChain | null = null;
  private readonly frame = silentFrame();

  constructor(osc: Oscillux, pcm: Float32Array) {
    this.osc = osc;
    this.pcm = pcm;
    this.config = createDspConfig(osc, ANALYSIS_RATE);
    const reaction = new osc.ReactionConfig(4, ANALYSIS_RATE);
    this.latencyMs = reaction.analysisLatencyMs;
    reaction.free();
  }

  /** The reaction values at media time t (ms), or null before the analysis reaches it. */
  sample(t: number): AudioFrame | null {
    const durationMs = (this.pcm.length / ANALYSIS_RATE) * 1000;
    if (t < 0 || t > durationMs) return null;
    let chain = this.chain;
    if (!chain || t < chain.last - JUMP_MS || t > chain.last + JUMP_MS) chain = this.restart(t);
    this.feed(chain, t);
    const s = chain.sampler;
    if (s.sample(t) !== 0) return null;
    return fillAudioFrame(this.osc, s, this.frame);
  }

  free(): void {
    this.dropChain();
    this.config.free();
  }

  // A new chain that starts WARMUP_MS before t.
  private restart(t: number): TrackChain {
    this.dropChain();
    const startMs = Math.max(0, t - WARMUP_MS);
    const { dsp, mapper, sampler } = startDspChain(this.osc, this.config, ANALYSIS_RATE, startMs);
    const at = Math.floor((startMs / 1000) * ANALYSIS_RATE);
    this.chain = { dsp, mapper, sampler, at, last: startMs };
    return this.chain;
  }

  // Feeds PCM until the analysis covers t or the track ends.
  private feed(chain: TrackChain, t: number): void {
    const { dsp, mapper, sampler } = chain;
    while (chain.last - this.latencyMs <= t && chain.at < this.pcm.length) {
      const n = Math.min(CHUNK, this.pcm.length - chain.at);
      const { consumed, last } = pushDspChunk(
        this.osc,
        dsp,
        mapper,
        sampler,
        this.pcm.subarray(chain.at, chain.at + n),
        chain.last,
      );
      chain.last = last;
      if (consumed <= 0) break;
      chain.at += consumed;
    }
  }

  private dropChain(): void {
    if (!this.chain) return;
    this.chain.sampler.free();
    this.chain.mapper.free();
    this.chain.dsp.free();
    this.chain = null;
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
