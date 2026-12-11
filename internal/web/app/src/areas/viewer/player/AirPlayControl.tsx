import { Airplay } from "lucide-react";
import { type RefObject, useEffect, useState } from "react";
import { useT } from "@/lib/i18n";

interface WebKitPlaybackTargetAvailabilityEvent extends Event {
  availability?: string;
}

interface AirPlayVideoElement extends HTMLVideoElement {
  webkitShowPlaybackTargetPicker?: () => void;
  webkitCurrentPlaybackTargetIsWireless?: boolean;
}

interface AirPlayWindow extends Window {
  WebKitPlaybackTargetAvailabilityEvent?: unknown;
}

function airPlaySupported(): boolean {
  return (
    typeof window !== "undefined" &&
    Boolean((window as AirPlayWindow).WebKitPlaybackTargetAvailabilityEvent)
  );
}

/**
 * The web player's AirPlay control for Safari (CORE-3709). Renders nothing
 * unless `window.WebKitPlaybackTargetAvailabilityEvent` is present and the
 * `<video>` element has reported an available playback target.
 *
 * Safari already uses native HLS (`engineFor` in `usePlayer.ts` returns
 * `"native"` when `navigator.vendor` is `"Apple Computer, Inc."`), so AirPlay
 * works directly on the video element without changes to `usePlayer`.
 */
export function AirPlayControl({ videoRef }: { videoRef: RefObject<HTMLVideoElement | null> }) {
  const t = useT();
  const supported = airPlaySupported();
  const [available, setAvailable] = useState(false);
  const [wireless, setWireless] = useState(false);

  useEffect(() => {
    if (!supported) {
      setAvailable(false);
      setWireless(false);
      return;
    }
    const video = videoRef.current as AirPlayVideoElement | null;
    if (!video) return;

    const onAvailabilityChange = (event: Event) => {
      const { availability } = event as WebKitPlaybackTargetAvailabilityEvent;
      setAvailable(availability === "available");
    };
    const onWirelessChange = () => {
      setWireless(Boolean(video.webkitCurrentPlaybackTargetIsWireless));
    };

    setWireless(Boolean(video.webkitCurrentPlaybackTargetIsWireless));
    video.addEventListener("webkitplaybacktargetavailabilitychanged", onAvailabilityChange);
    video.addEventListener("webkitcurrentplaybacktargetiswireless", onWirelessChange);
    video.addEventListener("webkitcurrentplaybacktargetiswirelesschanged", onWirelessChange);

    return () => {
      video.removeEventListener("webkitplaybacktargetavailabilitychanged", onAvailabilityChange);
      video.removeEventListener("webkitcurrentplaybacktargetiswireless", onWirelessChange);
      video.removeEventListener("webkitcurrentplaybacktargetiswirelesschanged", onWirelessChange);
    };
  }, [supported, videoRef]);

  if (!supported || !available) return null;

  return (
    <button
      type="button"
      className={wireless ? "bf-control is-icon is-active" : "bf-control is-icon"}
      aria-label={wireless ? t("airPlayRouted") : t("airPlayStart")}
      aria-pressed={wireless}
      onClick={() => {
        (videoRef.current as AirPlayVideoElement | null)?.webkitShowPlaybackTargetPicker?.();
      }}
    >
      <Airplay aria-hidden="true" />
    </button>
  );
}
