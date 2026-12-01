import type { HlsConfig } from "hls.js";
import type { PlaybackRendition } from "../lib/playback";

// hls.js ABR tuning for Beamfall's transcode origin (CORE-0023). Every rung
// switch replaces the server's encoder, so a segment fetched right after a
// switch is slow (the new encoder warms up) and one fetched from a running
// encoder that is ahead is fast. hls.js's defaults read one fast segment as
// headroom and switch up, the restart stalls, it switches down, and the
// origin restarts again. Starting on the rung the viewer can sustain and
// requiring sustained headroom before going up breaks that loop.

/**
 * The fraction of measured throughput a higher rung may use before hls.js
 * switches up to it. hls.js's own default is 0.7; 0.5 asks for twice the
 * rung's bitrate, so a single fast segment from an encoder that is ahead is
 * not taken as headroom.
 */
export const ABR_UP_SWITCH_FACTOR = 0.5;

/** hls.js's default abrBandWidthFactor, the share of throughput the current rung may use. */
const ABR_SUSTAIN_FACTOR = 0.95;

/** The rung playback should start on, as an hls.js level index and its bitrate. */
export interface StartRendition {
  level: number;
  bandwidth: number;
}

/**
 * The rung the viewer is expected to sustain, from the stream's advertised
 * renditions (playbackInfo) and the bitrate this device declared to the server
 * (the remembered quality step, sent as capabilityProfile.maxStreamingBitrate):
 * the highest rung within the declared bitrate, else the lowest rung. The
 * level is the rung's index in hls.js's level order, lowest bitrate first; the
 * server's ladder rises in bitrate with height, so that is also hls.js's
 * height order. Null when no rendition names a bitrate: hls.js keeps its own
 * start.
 */
export function startRendition(
  renditions: PlaybackRendition[] | undefined,
  declaredBitrate?: number,
): StartRendition | null {
  const rates = (renditions ?? [])
    .map((rendition) => rendition.bandwidth ?? 0)
    .filter((bandwidth) => Number.isFinite(bandwidth) && bandwidth > 0)
    .sort((a, b) => a - b);
  if (rates.length === 0) return null;
  let level = 0;
  if (declaredBitrate && declaredBitrate > 0) {
    for (let i = 0; i < rates.length; i++) if (rates[i] <= declaredBitrate) level = i;
  }
  return { level, bandwidth: rates[level] };
}

/**
 * The hls.js config for one transcode stream: start on the expected rung with
 * a bandwidth estimate seeded so that rung holds until real samples arrive,
 * and switch up only with sustained headroom. `startPosition` is the resume
 * point (0 or less starts from hls.js's default).
 */
export function hlsConfigFor(
  renditions: PlaybackRendition[] | undefined,
  declaredBitrate: number | undefined,
  startPosition: number,
): Partial<HlsConfig> {
  const config: Partial<HlsConfig> = { abrBandWidthUpFactor: ABR_UP_SWITCH_FACTOR };
  if (startPosition > 0) config.startPosition = startPosition;
  const start = startRendition(renditions, declaredBitrate);
  if (start) {
    config.startLevel = start.level;
    config.abrEwmaDefaultEstimate = Math.ceil(start.bandwidth / ABR_SUSTAIN_FACTOR);
  }
  return config;
}
