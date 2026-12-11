// The live player's engine (CORE-3778): hls.js pinned near the live edge, or
// the browser's own HLS where that is the better player (Safari).
import Hls from "hls.js";

/** Seconds behind the live edge before the player offers Go to live. */
export const LIVE_EDGE_SLACK_S = 15;

export type LiveEngine = "hlsjs" | "native" | "unsupported";

export function liveEngineFor(video: HTMLVideoElement): LiveEngine {
  const nativeHLS = video.canPlayType("application/vnd.apple.mpegurl") !== "";
  const hlsJsOK = Hls.isSupported();
  const isApple = navigator.vendor === "Apple Computer, Inc.";
  if (nativeHLS && (isApple || !hlsJsOK)) return "native";
  return hlsJsOK ? "hlsjs" : "unsupported";
}

/** hls.js tuned for a sliding live window: stay a few segments off the edge. */
export function createLiveHls(): Hls {
  return new Hls({
    liveSyncDurationCount: 3,
    liveMaxLatencyDurationCount: 10,
    backBufferLength: 30,
    lowLatencyMode: false,
  });
}

/** The live edge in media seconds, or null before the window is known. */
export function liveEdge(video: HTMLVideoElement, hls: Hls | null): number | null {
  const sync = hls?.liveSyncPosition;
  if (typeof sync === "number" && Number.isFinite(sync)) return sync;
  const { seekable } = video;
  if (seekable.length === 0) return null;
  const end = seekable.end(seekable.length - 1);
  return Number.isFinite(end) ? end : null;
}

/** Whether playback sits far enough behind the edge to offer Go to live. */
export function behindLive(currentTime: number, edge: number | null): boolean {
  return edge !== null && edge - currentTime > LIVE_EDGE_SLACK_S;
}
