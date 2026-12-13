import Hls from "hls.js";
import { useEffect, useRef, useState } from "react";
import type { PrePlayItem } from "@/lib/graphql/types";
import { useT } from "@/lib/i18n";
import { endPlayback } from "../lib/playback";
import { fetchPrePlayStream } from "../lib/prePlay";
import { hlsConfig } from "./hlsConfig";

// The pre-play stage (CORE-1701): plays the server's pre-play queue (the
// Owner's intro clips, then any items an extension suggested) before the
// title starts, cinema-mode style. Skip moves to the next item, Skip all
// starts the title. Pre-play items report no progress, and an item that
// cannot play is passed over rather than blocking the title.
//
// An item that needs a transcode plays through hls.js (or native HLS). The
// server keys that transcode to this session and the clip, so leaving the item
// by any route (it ends, Skip, Skip all, or the stage unmounting) ends the
// clip's playback at once through the one effect cleanup below; otherwise it
// would hold one of the Profile's concurrent streams until the idle reaper ran
// and the title itself could hit stream-limit-reached (CORE-1800).
//
// When the browser refuses autoplay, the native controls appear so the
// viewer can start the item, instead of the stage waiting on nothing. The
// Skip bar sits below the video, never over it, so it cannot cover them.
export function PrePlayStage({ items, onDone }: { items: PrePlayItem[]; onDone: () => void }) {
  const t = useT();
  const videoRef = useRef<HTMLVideoElement | null>(null);
  const [index, setIndex] = useState(0);
  const [needsGesture, setNeedsGesture] = useState(false);
  const item = items[index];

  useEffect(() => {
    if (!item) onDone();
  }, [item, onDone]);

  useEffect(() => {
    const video = videoRef.current;
    if (!item || !video) return;
    let cancelled = false;
    let hls: Hls | null = null;
    let transcoding = false;
    setNeedsGesture(false);
    const advance = () => {
      if (!cancelled) setIndex((current) => current + 1);
    };
    fetchPrePlayStream(item.mediaID)
      .then((stream) => {
        if (cancelled) return;
        if (!stream?.url) {
          advance();
          return;
        }
        const play = () => {
          video.play()?.catch(() => {
            if (!cancelled) setNeedsGesture(true);
          });
        };
        if (stream.kind === "hls") {
          // The server starts a transcode on the first playlist request.
          if (Hls.isSupported()) {
            transcoding = true;
            hls = new Hls(hlsConfig(0));
            hls.on(Hls.Events.ERROR, (_event, data) => {
              if (data.fatal) advance();
            });
            hls.on(Hls.Events.MANIFEST_PARSED, play);
            hls.loadSource(stream.url);
            hls.attachMedia(video);
            return;
          }
          if (!video.canPlayType("application/vnd.apple.mpegurl")) {
            advance();
            return;
          }
          transcoding = true;
        } else if (stream.kind !== "direct-play") {
          advance();
          return;
        }
        video.src = stream.url;
        play();
      })
      .catch(advance);
    return () => {
      cancelled = true;
      hls?.destroy();
      if (transcoding) endPlayback(item.mediaID);
      video.removeAttribute("src");
      video.load?.();
    };
  }, [item]);

  if (!item) return null;
  return (
    <section className="bf-pre-play flex flex-1 flex-col" aria-label={t("prePlayRegion")}>
      <video
        ref={videoRef}
        className="min-h-0 w-full flex-1 bg-scrim"
        playsInline
        autoPlay
        controls={needsGesture}
        onEnded={() => setIndex((current) => current + 1)}
        onError={() => setIndex((current) => current + 1)}
      />
      <div className="flex flex-wrap items-center gap-3 bg-scrim px-4 py-3 text-on-scrim">
        <span className="min-w-0 flex-1 break-words">
          {item.label ? <span className="mr-2 text-on-scrim/70">{item.label}</span> : null}
          {item.title}
        </span>
        <span className="text-sm text-on-scrim/70" aria-live="polite">
          {t("prePlayProgress", { index: index + 1, count: items.length })}
        </span>
        <button
          type="button"
          className="bf-control"
          onClick={() => setIndex((current) => current + 1)}
        >
          {t("prePlaySkip")}
        </button>
        <button type="button" className="bf-control is-primary" onClick={onDone}>
          {t("prePlaySkipAll")}
        </button>
      </div>
    </section>
  );
}
