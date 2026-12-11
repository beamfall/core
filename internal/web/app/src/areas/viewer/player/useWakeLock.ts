import { type RefObject, useEffect } from "react";

/**
 * Holds a screen wake lock while the <video> is playing so the display does not
 * dim mid-film (CORE-0405). The lock is released on pause, end and unmount, and
 * taken again when the page becomes visible, since the browser drops it while
 * the tab is hidden. Browsers without the Screen Wake Lock API are left alone.
 */
export function useWakeLock(videoRef: RefObject<HTMLVideoElement | null>, active: boolean): void {
  useEffect(() => {
    const video = videoRef.current;
    if (!active || !video || typeof navigator === "undefined" || !navigator.wakeLock) return;
    const wakeLock = navigator.wakeLock;
    let sentinel: WakeLockSentinel | null = null;
    let requesting = false;
    let disposed = false;

    const release = () => {
      const held = sentinel;
      sentinel = null;
      void held?.release().catch(() => {});
    };
    const acquire = () => {
      if (disposed || sentinel || requesting || video.paused || video.ended) return;
      if (document.visibilityState === "hidden") return;
      requesting = true;
      wakeLock
        .request("screen")
        .then((lock) => {
          requesting = false;
          if (disposed || video.paused || video.ended) {
            void lock.release().catch(() => {});
            return;
          }
          sentinel = lock;
          lock.addEventListener("release", () => {
            if (sentinel === lock) sentinel = null;
          });
        })
        .catch(() => {
          requesting = false;
        });
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") acquire();
    };

    const listeners: Array<[string, () => void]> = [
      ["play", acquire],
      ["playing", acquire],
      ["pause", release],
      ["ended", release],
    ];
    for (const [type, listener] of listeners) video.addEventListener(type, listener);
    document.addEventListener("visibilitychange", onVisibility);
    acquire();
    return () => {
      disposed = true;
      for (const [type, listener] of listeners) video.removeEventListener(type, listener);
      document.removeEventListener("visibilitychange", onVisibility);
      release();
    };
  }, [videoRef, active]);
}
