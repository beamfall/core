import type { PlaybackInfo, PlaybackStream } from "../lib/playback";

interface TimedPart {
  startSeconds: number;
  durationSeconds: number;
  url: string;
}

export interface PartTimeline {
  parts: TimedPart[];
  durationSeconds: number;
}

// Only an entirely timed direct-play Version has a playable Part timeline.
export function partTimeline(info: PlaybackInfo, stream: PlaybackStream): PartTimeline | null {
  if (info.mediaClass !== "audio" || stream.kind !== "direct-play" || !stream.url) return null;
  if (!info.parts || info.parts.length < 2) return null;

  // The direct grant lives in the path. Preserve any query parameters on the URL.
  const splitAt = stream.url.search(/[?#]/);
  const path = splitAt < 0 ? stream.url : stream.url.slice(0, splitAt);
  const suffix = splitAt < 0 ? "" : stream.url.slice(splitAt);
  const parts: TimedPart[] = [];
  let end = 0;
  for (const { ordinal, selector, startSeconds, durationSeconds } of info.parts) {
    if (
      ordinal !== parts.length ||
      !selector ||
      startSeconds == null ||
      durationSeconds == null ||
      !Number.isFinite(startSeconds) ||
      !Number.isFinite(durationSeconds) ||
      durationSeconds <= 0 ||
      (ordinal === 0 ? startSeconds !== 0 : Math.abs(startSeconds - end) > 0.000001)
    ) {
      return null;
    }
    end = startSeconds + durationSeconds;
    if (!Number.isFinite(end)) return null;
    parts.push({
      startSeconds,
      durationSeconds,
      url: `${path}/parts/${encodeURIComponent(selector)}${suffix}`,
    });
  }
  return { parts, durationSeconds: end };
}

function clampOffset(seconds: number, duration: number): number {
  return Math.min(duration, Math.max(0, Number.isNaN(seconds) ? 0 : seconds));
}

export function partAt(timeline: PartTimeline, seconds: number) {
  const position = clampOffset(seconds, timeline.durationSeconds);
  const index = timeline.parts.findLastIndex((part) => part.startSeconds <= position);
  return {
    index,
    offset: clampOffset(
      position - timeline.parts[index].startSeconds,
      timeline.parts[index].durationSeconds,
    ),
  };
}

export function mediaPosition(timeline: PartTimeline, index: number, offset: number): number {
  const part = timeline.parts[index];
  return part.startSeconds + clampOffset(offset, part.durationSeconds);
}

export interface PartPlayback {
  videoRef: { current: HTMLVideoElement | null };
  durationSeconds: number;
  isFinalPart: () => boolean;
  /** Media position of the active element, or of an explicit Part-local offset. */
  position: (offset?: number) => number;
  seek: (seconds: number) => void;
  /** Finish the item at its Media-wide end without playing the skipped Parts. */
  finish: () => void;
}

// Shared direct and relayed grants use the same ordered selectors and
// media clock. Keep the transport element mounted across file changes.
export function peerParts(
  video: HTMLVideoElement,
  timeline: PartTimeline,
  signal: AbortSignal,
  fail: () => void,
  onEnd: () => void,
) {
  let index = -1;
  let opening: number | undefined;
  const open = (seconds: number, play: boolean) => {
    const target = partAt(timeline, seconds);
    if (index === target.index && opening === undefined) {
      video.currentTime = target.offset;
      return;
    }
    opening = target.offset;
    index = target.index;
    video.src = timeline.parts[index].url;
    if (play)
      void video.play().catch((e) => {
        if (!signal.aborted && e.name !== "AbortError") fail();
      });
  };
  video.addEventListener(
    "loadedmetadata",
    () => {
      if (opening === undefined) return;
      if (opening > 0) video.currentTime = opening;
      opening = undefined;
    },
    { signal },
  );
  const parts: PartPlayback & { advance: () => void } = {
    videoRef: { current: video },
    durationSeconds: timeline.durationSeconds,
    isFinalPart: () => index === timeline.parts.length - 1,
    position: (offset) =>
      mediaPosition(timeline, Math.max(0, index), offset ?? opening ?? video.currentTime),
    seek: (seconds) => open(seconds, !video.paused),
    advance: () =>
      parts.isFinalPart() ? onEnd() : open(timeline.parts[index + 1].startSeconds, true),
    finish: () => open(timeline.durationSeconds, !video.paused),
  };
  return parts;
}
