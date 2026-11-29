import type { PlaybackInfo, PlaybackStream } from "../lib/playback";

interface TimedPart {
  startSeconds: number;
  durationSeconds: number;
  catalogEndSeconds: number;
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
  let catalogEnd = 0;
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
    catalogEnd += Math.round(durationSeconds);
    parts.push({
      startSeconds,
      durationSeconds,
      catalogEndSeconds: catalogEnd,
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

export function partReportPosition(timeline: PartTimeline, index: number, offset: number): number {
  const position = mediaPosition(timeline, index, offset);
  const next = timeline.parts[index + 1];
  if (!next) return position;
  // Catalog markers accumulate whole-second runtimes. Keep rounded reports
  // on the outgoing side of both the catalog boundary and the exact seam.
  const catalogEnd = timeline.parts[index].catalogEndSeconds;
  return Math.min(position, Math.max(0, Math.min(Math.ceil(next.startSeconds), catalogEnd) - 1));
}

export interface PartPlayback {
  videoRef: { current: HTMLVideoElement | null };
  durationSeconds: number;
  /** Media position of the active element, or of an explicit Part-local offset. */
  position: (offset?: number) => number;
  seek: (seconds: number) => void;
}
