import Hls from "hls.js";
import type { PlaybackStream } from "../lib/playback";

export type Engine = "hlsjs" | "native" | "unsupported";

/** The engine that plays `stream` in this browser. */
export function engineFor(video: HTMLVideoElement, stream: PlaybackStream): Engine {
  if (stream.kind !== "hls") return "native";
  const nativeHLS = video.canPlayType("application/vnd.apple.mpegurl");
  const hlsJsOK = Hls.isSupported();
  const isApple = navigator.vendor === "Apple Computer, Inc.";
  if (nativeHLS && (isApple || !hlsJsOK)) return "native";
  return hlsJsOK ? "hlsjs" : "unsupported";
}
