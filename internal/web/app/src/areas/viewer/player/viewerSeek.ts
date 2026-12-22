import type { PartPlayback } from "./partTimeline";

// Only a committed transport action can override the last presented frame on
// close. Browser seeking events also fire for startup, recovery and sync.
const targets = new WeakMap<HTMLVideoElement, number>();

export function seekFromControls(video: HTMLVideoElement, seconds: number, parts?: PartPlayback) {
  targets.delete(video);
  if (parts) {
    seconds = Math.min(parts.durationSeconds, Math.max(0, seconds));
    parts.seek(seconds);
    // Transitions to another Part already report their absolute position.
    if (parts.videoRef.current !== video) return;
    seconds -= parts.position(0);
  } else {
    video.currentTime = seconds;
  }
  if (Number.isFinite(seconds) && seconds >= 0) targets.set(video, seconds);
}

export function clearViewerSeek(video: HTMLVideoElement) {
  targets.delete(video);
}

export function takeViewerSeek(video: HTMLVideoElement) {
  const target = targets.get(video);
  targets.delete(video);
  if (!video.error && !video.ended) return target;
}
