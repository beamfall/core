import { useCallback, useLayoutEffect, useRef, useState } from "react";
import type { PlaybackNext } from "../lib/playback";
import { type CreditsRange, shouldShowUpNext } from "../lib/transport";
import { sleepHoldsAutoplay, sleepStopMark } from "./sleepStop";

const COUNTDOWN_SECONDS = 10;
const NO_CREDITS_RANGES: readonly CreditsRange[] = [];

type Timeline = {
  durationSeconds: number;
  position: () => number;
  isFinalPart: () => boolean;
};

export function useUpNext({
  videoRef,
  attached = true,
  mediaID,
  next,
  credits = NO_CREDITS_RANGES,
  songScale = 1,
  timeline,
  autoplay,
  showCard = true,
  canAdvance,
  onAdvance,
  onAutoAdvance,
}: {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  attached?: boolean;
  mediaID: string;
  next: PlaybackNext | null | undefined;
  credits?: readonly CreditsRange[];
  songScale?: number;
  timeline?: Timeline;
  autoplay: boolean;
  showCard?: boolean;
  /** Recheck live ownership in case the party changes before React renders it. */
  canAdvance?: () => boolean;
  onAdvance: (next: PlaybackNext) => void;
  onAutoAdvance?: (next: PlaybackNext) => void;
}) {
  const [visible, setVisible] = useState(false);
  const [countdown, setCountdown] = useState<number | null>(null);
  const settled = useRef(false);
  const sleepMark = useRef(sleepStopMark());
  const accept = useRef<((automatic: boolean) => void) | null>(null);
  const hide = useRef<(() => void) | null>(null);
  const latest = useRef({ next, canAdvance, onAdvance, onAutoAdvance });
  latest.current = { next, canAdvance, onAdvance, onAutoAdvance };
  const nextID = next?.streams?.length ? next.mediaID : "";

  useLayoutEffect(() => {
    settled.current = false;
    sleepMark.current = sleepStopMark();
  }, [mediaID]);

  useLayoutEffect(() => {
    const video = videoRef.current;
    if (!attached || !video || !nextID || settled.current) {
      setVisible(false);
      setCountdown(null);
      return;
    }
    let timer: number | undefined;
    let remaining = COUNTDOWN_SECONDS;
    let seeking = false;
    let atEnd = false;
    const stopTimer = () => {
      if (timer !== undefined) window.clearInterval(timer);
      timer = undefined;
      setCountdown(null);
    };
    const close = () => {
      stopTimer();
      setVisible(false);
    };
    const ended = () => atEnd || (video.ended && (!timeline || timeline.isFinalPart()));
    const inWindow = () =>
      !settled.current &&
      // The end-of-item timer clears itself before the final ended event.
      // Its stop still owns this playback even if the offer reattaches.
      !sleepHoldsAutoplay(sleepMark.current) &&
      (latest.current.canAdvance?.() ?? true) &&
      !video.seeking &&
      !seeking &&
      shouldShowUpNext({
        next: latest.current.next,
        duration: timeline?.durationSeconds ?? video.duration * songScale,
        currentTime: timeline?.position() ?? video.currentTime * songScale,
        credits,
        ended: ended(),
      });

    const advance = (automatic: boolean) => {
      const { next: issued, onAdvance, onAutoAdvance } = latest.current;
      if (!issued?.streams?.length || issued.mediaID !== nextID || !inWindow()) return;
      // Commit the decision before callbacks or EOF can re-enter this handler.
      settled.current = true;
      close();
      if (automatic) onAutoAdvance?.(issued);
      onAdvance(issued);
    };
    accept.current = advance;
    hide.current = close;

    const update = () => {
      if (!inWindow()) {
        close();
        return;
      }
      // Hidden cards cannot offer Dismiss. Let the episode finish before autoplay.
      if (!showCard) {
        close();
        if (autoplay && ended()) advance(true);
        return;
      }
      setVisible(true);
      if (!autoplay || (video.paused && !ended())) {
        stopTimer();
        return;
      }
      if (timer !== undefined) return;

      remaining = COUNTDOWN_SECONDS;
      setCountdown(remaining);
      timer = window.setInterval(() => {
        if (!inWindow() || (video.paused && !ended())) {
          update();
          return;
        }
        remaining -= 1;
        if (remaining === 0) advance(true);
        else setCountdown(remaining);
      }, 1000);
    };
    const onSeeking = () => {
      atEnd = false;
      seeking = true;
      close();
    };
    const onSeeked = () => {
      seeking = false;
      update();
    };
    const onEnded = () => {
      if (timeline && !timeline.isFinalPart()) return;
      atEnd = true;
      update();
    };
    const onPlay = () => {
      if (!video.ended && !video.paused) sleepMark.current = sleepStopMark();
      atEnd = false;
      update();
    };
    const listeners = [
      ["loadedmetadata", update],
      ["timeupdate", update],
      ["play", onPlay],
      ["pause", update],
      ["seeking", onSeeking],
      ["seeked", onSeeked],
      ["ended", onEnded],
    ] as const;
    for (const [event, handler] of listeners) video.addEventListener(event, handler);
    update();
    return () => {
      for (const [event, handler] of listeners) video.removeEventListener(event, handler);
      if (timer !== undefined) window.clearInterval(timer);
      accept.current = null;
      hide.current = null;
    };
  }, [attached, autoplay, credits, mediaID, nextID, showCard, songScale, timeline, videoRef]);

  const advance = useCallback(() => accept.current?.(false), []);
  const dismiss = useCallback(() => {
    settled.current = true;
    hide.current?.();
  }, []);
  return { visible, countdown, title: next?.title ?? "", advance, dismiss };
}
