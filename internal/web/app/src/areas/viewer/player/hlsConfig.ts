import Hls, { type HlsConfig, type LoadPolicy } from "hls.js";

// hls.js ABR tuning for a transcoding origin (CORE-0023, ADR-0010). Every
// rung switch replaces the server's encoder, so a default hls.js, which
// up-switches after one fast segment, can thrash a restarting origin:
// up-switch, restart, stall, down-switch, restart. An up-switch here needs
// clear sustained headroom, and a server start hint, when there is one,
// picks the first rung and seeds the bandwidth estimate in place of hls.js's
// fixed 500 kbit/s guess.

// Below hls.js's default abrBandWidthUpFactor of 0.7 (hlsConfig.test.ts pins
// it): the estimate must be twice a rung's bitrate before hls.js switches up.
export const ABR_UP_FACTOR = 0.5;

// The rung the server expects this client to sustain.
export interface StartHint {
  // Index of that rung in the master playlist.
  level: number;
  // The bandwidth (bits/s) the server expects, when it knows one.
  bandwidth?: number;
}

// Seconds of already-played media kept behind the playhead. hls.js defaults to
// Infinity, which grows the buffer for the whole session.
export const BACK_BUFFER_SECONDS = 60;

// The server may spend up to 8s starting an encoder (TranscodeStartLatencyBudget)
// and 6s on a far seek, so a request waits for its first byte past that budget
// plus a margin instead of timing out at hls.js's default.
export const FIRST_BYTE_TIMEOUT_MS = 12_000;

function loadPolicy(base: LoadPolicy): LoadPolicy {
  const policy = base.default;
  if (!policy) return base;
  return {
    default: {
      ...policy,
      maxTimeToFirstByteMs: Math.max(policy.maxTimeToFirstByteMs, FIRST_BYTE_TIMEOUT_MS),
      maxLoadTimeMs: Math.max(policy.maxLoadTimeMs, FIRST_BYTE_TIMEOUT_MS * 2),
    },
  };
}

export function hlsConfig(resume: number, hint?: StartHint): Partial<HlsConfig> {
  const config: Partial<HlsConfig> = {
    abrBandWidthUpFactor: ABR_UP_FACTOR,
    backBufferLength: BACK_BUFFER_SECONDS,
    capLevelToPlayerSize: true,
    fragLoadPolicy: loadPolicy(Hls.DefaultConfig.fragLoadPolicy),
    manifestLoadPolicy: loadPolicy(Hls.DefaultConfig.manifestLoadPolicy),
    playlistLoadPolicy: loadPolicy(Hls.DefaultConfig.playlistLoadPolicy),
  };
  if (resume > 0) config.startPosition = resume;
  if (hint) {
    config.startLevel = hint.level;
    if (hint.bandwidth !== undefined && hint.bandwidth > 0) {
      config.abrEwmaDefaultEstimate = hint.bandwidth;
    }
  }
  return config;
}
