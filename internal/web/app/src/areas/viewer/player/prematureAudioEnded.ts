/** Playback start anchor tracked per item for premature-ended detection. */
export interface AudioPlayStart {
  mediaID: string;
  startOffset: number;
  startedAt: number;
}

export interface PrematureAudioEndedInput {
  currentTime: number;
  elemDuration: number;
  infoDuration: number;
  songScale: number;
  skipLastSeconds?: number;
  playStart: AudioPlayStart | null;
  now?: number;
}

export interface PrematureAudioEndedVerdict {
  premature: boolean;
  reason?: "position" | "wall-clock";
  effectiveDuration: number;
  cutoff: number;
}

/** Minimum real-time playback elapsed before a start-to-end jump counts as real. */
export const PREMATURE_ENDED_MIN_ELAPSED_MS = 1500;

/**
 * Classifies an HTMLMediaElement `"ended"` event on a non-multipart audio track.
 * Uses `Math.max(elemDuration, infoDuration)` so a browser reporting a truncated
 * `video.duration` (e.g. `0.5s` on a muted FLAC direct-play) never masks the
 * server's true duration, while still honoring a near-matching `elemDuration` at
 * genuine EOF. Also guards against instant spurious `"ended"` events (< 1500ms
 * after playback started near the beginning) even if `currentTime` jumped.
 */
export function checkPrematureAudioEnded({
  currentTime,
  elemDuration,
  infoDuration,
  songScale,
  skipLastSeconds = 0,
  playStart,
  now = Date.now(),
}: PrematureAudioEndedInput): PrematureAudioEndedVerdict {
  const safeScale = Number.isFinite(songScale) && songScale > 0 ? songScale : 1;
  const safeElemDuration = Number.isFinite(elemDuration) && elemDuration > 0 ? elemDuration : 0;
  const safeInfoDuration = Number.isFinite(infoDuration) && infoDuration > 0 ? infoDuration : 0;
  const elemSongDuration = safeElemDuration * safeScale;
  const effectiveDuration = Math.max(elemSongDuration, safeInfoDuration);
  const trustElemDuration =
    elemSongDuration > 5 &&
    (safeInfoDuration <= 0 ||
      elemSongDuration >= safeInfoDuration - Math.min(10, safeInfoDuration * 0.1));
  const cutoffBase = trustElemDuration ? elemSongDuration : effectiveDuration;
  const cutoff =
    skipLastSeconds > 0 && cutoffBase > skipLastSeconds ? cutoffBase - skipLastSeconds : cutoffBase;
  const songPosition =
    (Number.isFinite(currentTime) && currentTime > 0 ? currentTime : 0) * safeScale;
  if (effectiveDuration > 5 && songPosition < cutoff - 2.5) {
    return { premature: true, reason: "position", effectiveDuration, cutoff };
  }
  if (
    effectiveDuration > 10 &&
    playStart !== null &&
    playStart.startOffset < cutoff - 10 &&
    now - playStart.startedAt < PREMATURE_ENDED_MIN_ELAPSED_MS
  ) {
    return { premature: true, reason: "wall-clock", effectiveDuration, cutoff };
  }
  return { premature: false, effectiveDuration, cutoff };
}
