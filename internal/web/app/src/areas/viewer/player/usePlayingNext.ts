import { type RefObject, useEffect, useState } from "react";
import type { PartPlayback } from "./partTimeline";
import {
  activeGaplessMediaID,
  heardDuration,
  heardTime,
  isGaplessPlaying,
} from "./useGaplessAudio";

/** The audio Playing next card shows over an item's final seconds (CORE-3216). */
export const PLAYING_NEXT_SECONDS = 12;

// The audio Playing next card: shown over the final PLAYING_NEXT_SECONDS of an
// item that has a next one. It only reports; when and whether playback moves
// on stays with the player's own `ended` handling. A seek out of the window
// hides it, and dismiss hides it for the rest of the item (`itemKey`).
export function usePlayingNext({
  videoRef,
  itemKey,
  enabled,
  multipart,
}: {
  videoRef: RefObject<HTMLVideoElement | null>;
  /** Stable per item: a new item re-arms a dismissed card. */
  itemKey: string;
  /** Whether a next item exists and the card may show. */
  enabled: boolean;
  multipart?: PartPlayback;
}): { visible: boolean; remaining: number; dismiss: () => void } {
  const [remaining, setRemaining] = useState<number | null>(null);
  const [dismissedKey, setDismissedKey] = useState<string | null>(null);

  useEffect(() => {
    const video = videoRef.current;
    if (!video || !enabled) {
      setRemaining(null);
      return;
    }
    const update = () => {
      const gaplessID = activeGaplessMediaID(video);
      const gaplessActive = Boolean(gaplessID && isGaplessPlaying(video, gaplessID));
      const rawDuration = gaplessActive
        ? Math.max(
            Number.isFinite(video.duration) ? video.duration : 0,
            heardDuration(video, gaplessID),
          )
        : video.duration;
      const duration = multipart?.durationSeconds ?? rawDuration;
      const position =
        multipart?.position() ?? (gaplessActive ? heardTime(video, gaplessID) : video.currentTime);
      const left = duration - position;
      const inWindow =
        Number.isFinite(duration) &&
        duration > PLAYING_NEXT_SECONDS &&
        (!video.ended || gaplessActive) &&
        left > 0 &&
        left <= PLAYING_NEXT_SECONDS;
      setRemaining(inWindow ? left : null);
    };
    update();
    const events = ["timeupdate", "seeked", "durationchange", "ended", "emptied"] as const;
    for (const name of events) video.addEventListener(name, update);
    const timer = window.setInterval(update, 500);
    return () => {
      window.clearInterval(timer);
      for (const name of events) video.removeEventListener(name, update);
    };
  }, [videoRef, enabled, itemKey, multipart]);

  return {
    visible: remaining !== null && dismissedKey !== itemKey,
    remaining: remaining ?? 0,
    dismiss: () => setDismissedKey(itemKey),
  };
}
