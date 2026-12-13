import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useT } from "@/lib/i18n";
import type { PlaybackInfo } from "../lib/playback";
import { formatPlaybackInfoOverlay, INFO_OVERLAY_MS } from "./playbackInfoOverlay";

/**
 * Tracks the brief start-of-playback overlay for a loaded item (CORE-4551):
 * shows once on the first `playing` event after `info` loads (and again after
 * a Reload replaces `info`), auto-hides after INFO_OVERLAY_MS, and hides at
 * once if the device setting is turned off.
 */
export function usePlaybackInfoOverlay({
  videoRef,
  info,
  enabled,
}: {
  videoRef: React.RefObject<HTMLVideoElement | null>;
  info: PlaybackInfo | null;
  enabled: boolean;
}): { visible: boolean; summary: string } {
  const t = useT();
  const summary = useMemo(
    () =>
      formatPlaybackInfoOverlay(info, {
        directPlay: t("decisionDirectPlay"),
        directStream: t("decisionDirectStream"),
        preparedStream: t("decisionPreparedStream"),
        transcode: t("decisionTranscode"),
        mono: t("channelsMono"),
        stereo: t("channelsStereo"),
        channels: (count) => t("channelsCount", { count }),
      }),
    [info, t],
  );

  const [visible, setVisible] = useState(false);
  const shownForInfoRef = useRef<PlaybackInfo | null>(null);
  const timerRef = useRef<number | null>(null);
  const enabledRef = useRef(enabled);
  enabledRef.current = enabled;
  const summaryRef = useRef(summary);
  summaryRef.current = summary;

  const clearTimer = useCallback(() => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
  }, []);

  useEffect(() => {
    if (!enabled) {
      clearTimer();
      setVisible(false);
    }
  }, [enabled, clearTimer]);

  useEffect(() => {
    clearTimer();
    setVisible(false);
    if (!info) {
      shownForInfoRef.current = null;
    }
  }, [info, clearTimer]);

  useEffect(() => {
    const video = videoRef.current;
    if (!video || !info) return;
    const onPlaying = () => {
      if (shownForInfoRef.current === info) return;
      shownForInfoRef.current = info;
      if (!enabledRef.current || !summaryRef.current) return;
      clearTimer();
      setVisible(true);
      timerRef.current = window.setTimeout(() => {
        timerRef.current = null;
        setVisible(false);
      }, INFO_OVERLAY_MS);
    };
    video.addEventListener("playing", onPlaying);
    return () => {
      video.removeEventListener("playing", onPlaying);
    };
  }, [videoRef, info, clearTimer]);

  useEffect(() => clearTimer, [clearTimer]);

  return { visible: visible && enabled && summary.length > 0, summary };
}

/** Non-interactive start-of-playback status badge inside the player stage. */
export function PlaybackInfoOverlay({
  summary,
  stageRef,
}: {
  summary: string;
  stageRef: React.RefObject<HTMLElement | null>;
}) {
  const t = useT();
  if (!summary) return null;
  const badge = (
    <div
      className="bf-playback-info-overlay"
      role="status"
      aria-live="polite"
      aria-label={t("playbackInfoOverlayLabel")}
    >
      {summary}
    </div>
  );
  return stageRef.current ? createPortal(badge, stageRef.current) : badge;
}
