import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it, vi } from "vitest";
import * as osc from "../../../../../vendor/oscillux/wasm/oscillux.js";
import { LiveAnalysis, TAP_SIZE, TrackAnalysis } from "./analysis";

osc.initSync({
  module: readFileSync(resolve(__dirname, "../../../../../vendor/oscillux/wasm/oscillux_bg.wasm")),
});

const RATE = 48000;

// A kick drum at 120 bpm: a decaying 60 Hz burst every half second.
function kick(i: number): number {
  const t = i / RATE;
  const since = t % 0.5;
  return Math.sin(2 * Math.PI * 60 * since) * Math.exp(-since * 20) * 0.8;
}

// A Web Audio node whose context clock the test moves: its analyser holds the last fftSize
// samples of `signal` before the clock, as a real one does.
function fakeSource(signal: (i: number) => number = kick, sampleRate = RATE) {
  const context = {
    sampleRate,
    currentTime: 0,
    createAnalyser: () => {
      const analyser = {
        fftSize: 2048,
        getFloatTimeDomainData(out: Float32Array) {
          const end = Math.round(context.currentTime * sampleRate);
          const n = Math.min(out.length, analyser.fftSize);
          for (let i = 0; i < n; i++) out[i] = signal(end - analyser.fftSize + i);
        },
      };
      return analyser;
    },
  };
  return {
    context,
    connect: vi.fn(),
    disconnect: vi.fn(),
  } as unknown as AudioNode & {
    context: { currentTime: number };
    connect: ReturnType<typeof vi.fn>;
  };
}

// Plays `seconds` at 60 frames a second from media time `fromMs`, sampling every frame.
function play(live: LiveAnalysis, source: AudioNode, fromMs: number, seconds: number) {
  const ctx = source.context as unknown as { currentTime: number };
  const frames = [];
  for (let f = 0; f < seconds * 60; f++) {
    ctx.currentTime += 1 / 60;
    const frame = live.sample(source, fromMs + (f + 1) * (1000 / 60), true);
    frames.push(frame && { bass: frame.values.bass, level: frame.values.level });
  }
  return frames;
}

describe("LiveAnalysis (CORE-2209)", () => {
  it("reacts to the sound the source carries, read as it plays", () => {
    const live = new LiveAnalysis(osc);
    const source = fakeSource();
    const frames = play(live, source, 0, 4);
    expect(source.connect).toHaveBeenCalledTimes(1);
    expect(frames[0]).toBeNull();
    const late = frames.slice(120).filter((f) => f !== null);
    expect(late.length).toBe(frames.length - 120);
    const bass = late.map((f) => f?.bass ?? 0);
    // The kick moves the bass: it rises on each hit and falls between them.
    expect(Math.max(...bass)).toBeGreaterThan(Math.min(...bass) + 0.1);
    live.free();
    expect(source.disconnect).toHaveBeenCalledTimes(1);
  });

  it("gives nothing without a source, and lets go of the tap", () => {
    const live = new LiveAnalysis(osc);
    const source = fakeSource();
    play(live, source, 0, 1);
    expect(live.sample(null, 1000, true)).toBeNull();
    expect(source.disconnect).toHaveBeenCalledTimes(1);
    live.free();
  });

  it("feeds nothing while paused, and holds the last values", () => {
    const live = new LiveAnalysis(osc);
    const source = fakeSource();
    play(live, source, 0, 2);
    const ctx = source.context as unknown as { currentTime: number };
    ctx.currentTime += 1;
    const held = live.sample(source, 2000, false);
    expect(held).not.toBeNull();
    const bass = held?.values.bass;
    ctx.currentTime += 1;
    expect(live.sample(source, 2000, false)?.values.bass).toBe(bass);
    live.free();
  });

  it("starts again at a seek, and reads no more than the tap holds", () => {
    const live = new LiveAnalysis(osc);
    const source = fakeSource();
    play(live, source, 0, 2);
    // A seek to a minute in: the chain restarts there, and reacts again soon after.
    const frames = play(live, source, 60_000, 2);
    expect(frames[0]).toBeNull();
    expect(frames.at(-1)).not.toBeNull();
    // A long gap (a hidden page) reads one tap's worth and carries on.
    const ctx = source.context as unknown as { currentTime: number };
    ctx.currentTime += 30;
    expect(TAP_SIZE).toBeLessThan(30 * RATE);
    expect(() => live.sample(source, 62_000 + 30_000, true)).not.toThrow();
    live.free();
  });

  it("follows the sound to another node without a restart", () => {
    const live = new LiveAnalysis(osc);
    const element = fakeSource();
    play(live, element, 0, 2);
    const decoded = fakeSource();
    decoded.context.currentTime = 5;
    const frames = play(live, decoded, 2000, 1);
    expect(element.disconnect).toHaveBeenCalledTimes(1);
    expect(frames.every((f) => f !== null)).toBe(true);
    live.free();
  });

  it("connects the analyser through a zero-gain sink to destination when available, and disconnects on free or null", () => {
    const analyserConnect = vi.fn();
    const analyserDisconnect = vi.fn();
    const sinkConnect = vi.fn();
    const sinkDisconnect = vi.fn();
    const sink = {
      gain: { value: 1 },
      connect: sinkConnect,
      disconnect: sinkDisconnect,
    };
    const destination = {};
    const context = {
      sampleRate: RATE,
      currentTime: 0,
      destination,
      createGain: vi.fn(() => sink),
      createAnalyser: () => ({
        fftSize: 2048,
        connect: analyserConnect,
        disconnect: analyserDisconnect,
        getFloatTimeDomainData: vi.fn(),
      }),
    };
    const source = {
      context,
      connect: vi.fn(),
      disconnect: vi.fn(),
    } as unknown as AudioNode;

    const live = new LiveAnalysis(osc);
    live.sample(source, 0, false);
    expect(context.createGain).toHaveBeenCalledTimes(1);
    expect(sink.gain.value).toBe(0);
    expect(analyserConnect).toHaveBeenCalledWith(sink);
    expect(sinkConnect).toHaveBeenCalledWith(destination);

    // Dropping the tap via sample(null) disconnects source, analyser, and sink.
    expect(live.sample(null, 0, false)).toBeNull();
    expect(source.disconnect).toHaveBeenCalledTimes(1);
    expect(analyserDisconnect).toHaveBeenCalledTimes(1);
    expect(sinkDisconnect).toHaveBeenCalledTimes(1);

    // Re-tapping and freeing also disconnects everything cleanly.
    live.sample(source, 0, false);
    live.free();
    expect(source.disconnect).toHaveBeenCalledTimes(2);
    expect(analyserDisconnect).toHaveBeenCalledTimes(2);
    expect(sinkDisconnect).toHaveBeenCalledTimes(2);
  });
});

describe("TrackAnalysis (Safari native-HLS fallback)", () => {
  it("analyses decoded PCM at the analysis rate and reacts to the signal", () => {
    const samples = new Float32Array(24000 * 3);
    for (let i = 0; i < samples.length; i++) {
      const t = i / 24000;
      const since = t % 0.5;
      samples[i] = Math.sin(2 * Math.PI * 60 * since) * Math.exp(-since * 20) * 0.8;
    }
    const track = new TrackAnalysis(osc, samples);
    const frame = track.sample(1500);
    expect(frame).not.toBeNull();
    expect(frame?.values.bass).toBeGreaterThan(0);
    expect(track.sample(-1)).toBeNull();
    track.free();
  });
});
