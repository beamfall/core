import type Hls from "hls.js";
import { ChevronLeft, ChevronRight, Info } from "lucide-react";
import { Fragment, useEffect, useRef, useState } from "react";
import { MetadataAttributionText } from "@/components/beamfall/MetadataAttributionText";
import { Dialog } from "@/components/ui/astryx-primitives";
import type { MetadataAttribution } from "@/lib/graphql";
import { useT } from "@/lib/i18n";
import { ItemActions } from "../actions/ItemActions";
import type { PlaybackInfo, PlaybackStream } from "../lib/playback";
import { buildRouteDetailModel, type PlayingDetails } from "../lib/transport";

// The info drill-in overlay, ported from renderInfoOverlay / togglePlayerDialog
// (app.js): a role="dialog" panel of honest raw route detail (route, engine,
// container, codecs, quality/bitrate, dropped frames, transcode reason). The
// codecs and dropped frames are what the browser reports playing (CORE-1686),
// refreshed each second while open; the model never invents a value. The
// dialog holds plain content, so Tab moves naturally; Escape closes and returns
// focus to the trigger (the a11y gate, matching the vanilla dialog pattern).
export function InfoOverlay({
  mediaTitle = "",
  mediaID = "",
  info,
  stream,
  manualRenditionID,
  hlsActive,
  videoRef,
  hlsRef,
  open,
  onOpenChange,
  metadataAttribution,
}: {
  /** The current Media's title; when present it heads the overlay. */
  mediaTitle?: string;
  /** The current Media's id; when present the overlay offers its item actions. */
  mediaID?: string;
  info: PlaybackInfo | null;
  stream: PlaybackStream | null;
  manualRenditionID: string;
  hlsActive: boolean;
  /** The playing element, read for dropped frames. */
  videoRef?: React.RefObject<HTMLVideoElement | null>;
  /** The hls.js instance, read for the playing level's codecs and bitrate. */
  hlsRef?: React.RefObject<Hls | null>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The plugin-declared credit for this Media's metadata, when it has one. */
  metadataAttribution?: MetadataAttribution;
}) {
  const t = useT();
  const anchorRef = useRef<HTMLDivElement | null>(null);
  const [playing, setPlaying] = useState<PlayingDetails>({});
  const countFrames = info?.mediaClass !== "audio";
  useEffect(() => {
    if (!open) return;
    const read = () =>
      setPlaying(
        readPlayingDetails(
          videoRef?.current ?? null,
          hlsActive ? (hlsRef?.current ?? null) : null,
          countFrames,
        ),
      );
    read();
    const timer = window.setInterval(read, 1000);
    return () => window.clearInterval(timer);
  }, [open, videoRef, hlsRef, hlsActive, countFrames]);
  const rows = buildRouteDetailModel({
    stream,
    info,
    manualRenditionID,
    hlsActive,
    playing,
    labels: {
      directPlay: t("directPlay"),
      directStream: t("directStream"),
      serverTranscode: t("serverTranscode"),
      auto: t("auto"),
      upTo: t("upTo"),
      engineNative: t("engineNative"),
      engineNativeHls: t("engineNativeHls"),
      engineHlsJs: t("engineHlsJs"),
      reasonRequiresTranscode: t("reasonRequiresTranscode"),
      reasonBitrateCeiling: t("reasonBitrateCeiling"),
      reasonPolicyBitrateCeiling: t("reasonPolicyBitrateCeiling"),
      reasonTranscodeDisallowed: t("reasonTranscodeDisallowed"),
    },
  });

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange} modal={false}>
      <div ref={anchorRef} className="bf-menu-anchor">
        <Dialog.Trigger className="bf-settings-row" aria-label={t("playbackDetails")}>
          <span aria-hidden="true" className="bf-settings-tile">
            <Info />
          </span>
          <span className="bf-settings-label">{t("playbackDetails")}</span>
          <span className="bf-settings-value" />
          <ChevronRight aria-hidden="true" className="bf-settings-chevron" />
        </Dialog.Trigger>
        <Dialog.Portal container={anchorRef}>
          <Dialog.Popup className="bf-player-dialog">
            <div className="bf-player-dialog-head">
              <Dialog.Close className="bf-player-dialog-back" aria-label={t("back")}>
                <ChevronLeft aria-hidden="true" />
              </Dialog.Close>
              <Dialog.Title render={<h3 />}>{mediaTitle || t("playbackDetails")}</Dialog.Title>
            </div>
            {mediaID && open && (
              <ItemActions target={{ mediaID }} isAudio={info?.mediaClass === "audio"} />
            )}
            {mediaTitle && <p className="bf-up-next-title">{t("playbackDetails")}</p>}
            <dl className="bf-info-rows">
              {rows.map((row) => (
                <Fragment key={row.labelKey}>
                  <dt>{t(row.labelKey as Parameters<typeof t>[0])}</dt>
                  <dd>{row.value}</dd>
                </Fragment>
              ))}
            </dl>
            {metadataAttribution && (
              <p className="bf-info-attribution">
                <MetadataAttributionText attribution={metadataAttribution} />
              </p>
            )}
          </Dialog.Popup>
        </Dialog.Portal>
      </div>
    </Dialog.Root>
  );
}

// The playing hls.js level's codecs and bitrate, and the video's dropped frames.
function readPlayingDetails(
  video: HTMLVideoElement | null,
  hls: Hls | null,
  countFrames: boolean,
): PlayingDetails {
  const level = hls && hls.currentLevel >= 0 ? hls.levels[hls.currentLevel] : undefined;
  const quality = countFrames ? video?.getVideoPlaybackQuality?.() : undefined;
  return {
    videoCodec: level?.videoCodec || undefined,
    audioCodec: level?.audioCodec || undefined,
    bitrate: level?.bitrate || undefined,
    droppedFrames: quality?.droppedVideoFrames,
  };
}
