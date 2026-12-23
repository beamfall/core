import type Hls from "hls.js";
import { LoaderCircle } from "lucide-react";
import {
  lazy,
  type ReactNode,
  type RefObject,
  Suspense,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import { AudioStage } from "./AudioStage";
import type { PartPlayback } from "./partTimeline";
import { playerLookAttributes, usePlayerLook } from "./playerLook";

import type { Neighbours } from "./SourceQueue";
import { idleChromeClass, useChromeAutoHide } from "./useChromeAutoHide";
import { useMediaLoading } from "./useMediaLoading";
import { useMediaSession } from "./useMediaSession";
import type { PlayerState } from "./usePlayer";
import { toggleVideoPlayback } from "./usePlayerShortcuts";

const PlayerTransport = lazy(() =>
  import("./PlayerTransport").then((m) => ({ default: m.PlayerTransport })),
);

// A peer grant supplies bytes and in-band tracks, not a local playback-info
// record. Never pass a matching local ID to local-only actions like Cast.

const sharedState: PlayerState = {
  phase: "playing",
  message: "",
  terminal: false,
  info: null,
  stream: null,
  decision: "",
  markers: [],
  trickplay: null,
  trickplayBaseURL: "",
  hlsActive: false,
  tracksVersion: 0,
};

export function SharedVideoStage({
  videoRef,
  hlsRef,
  tracksVersion,
  title,
  close,
  error,
  notice,
  audio,
}: {
  audio?: Neighbours & {
    multipart?: PartPlayback;
    onFinished: () => void;
    docked: boolean;
    artwork: string;
    skipBack: number;
    skipForward: number;
    stop: () => void;
  };
  videoRef: RefObject<HTMLVideoElement | null>;
  hlsRef: RefObject<Hls | null>;
  tracksVersion: number;
  title: string;
  close: () => void;
  error: ReactNode;
  notice: ReactNode;
}) {
  const t = useT();
  const docked = !!audio?.docked;
  useMediaSession({
    videoRef,
    active: !!audio && !error,
    title,
    artworkURL: audio?.artwork,
    skipBack: audio?.skipBack,
    skipForward: audio?.skipForward,
    multipart: audio?.multipart,
    onNextTrack: audio?.onNext,
    onPreviousTrack: audio?.onPrevious,
  });
  const stageRef = useRef<HTMLDivElement>(null);
  const back = useRef<HTMLButtonElement>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const { look } = usePlayerLook();
  const alwaysVisible = look.chromeBehavior === "always-visible";
  const { chromeHidden } = useChromeAutoHide({
    stageRef,
    videoRef,
    menuOpen,
    alwaysVisible,
    mounted: !error && !docked,
  });
  const loading = useMediaLoading(videoRef, !error);
  useLayoutEffect(() => {
    if (docked) return;
    const root = document.getElementById("root");
    const previous = document.activeElement;
    const inert = root?.inert;
    const overflow = document.body.style.overflow;
    if (root) root.inert = true;
    document.body.style.overflow = "hidden";

    return () => {
      if (root) root.inert = !!inert;
      document.body.style.overflow = overflow;
      if (previous instanceof HTMLElement) previous.focus({ preventScroll: true });
    };
  }, [docked]);
  useLayoutEffect(() => {
    if (!docked) (stageRef.current ?? back.current)?.focus({ preventScroll: true });
  }, [videoRef, error, docked]);

  return createPortal(
    <main
      className={docked ? "hidden" : "fixed inset-0 z-50 flex flex-col bf-media bg-scrim"}
      aria-label={title}
    >
      <div className="bf-player-bar">
        <Button ref={back} variant="outline" size="sm" onClick={close}>
          {t("back")}
        </Button>
        {notice}
      </div>
      {error ? (
        <div className="m-auto">{error}</div>
      ) : (
        <div
          ref={stageRef}
          tabIndex={-1}
          {...playerLookAttributes(look)}
          className={
            "bf-player-stage" +
            (audio ? " is-audio" : "") +
            idleChromeClass({
              playing: true,
              chromeHidden,
              audioStage: !!audio,
              ambient: false,
              alwaysVisible,
            })
          }
        >
          <video
            ref={videoRef}
            playsInline
            controls={false}
            onEnded={audio?.multipart ? undefined : audio?.onFinished}
            onClick={(event) => {
              if (menuOpen || (event.nativeEvent as PointerEvent).pointerType === "touch") return;
              toggleVideoPlayback(event.currentTarget);
            }}
          >
            <track kind="captions" />
          </video>
          {audio && !docked && (
            <AudioStage
              title={title}
              artworkURL={audio.artwork}
              credits={[]}
              videoRef={videoRef}
              trackKey={audio.artwork}
              look={look}
            />
          )}
          {loading && (
            <div
              role="status"
              className="pointer-events-none absolute inset-0 flex items-center justify-center"
            >
              <LoaderCircle aria-hidden className="size-10 animate-spin text-on-scrim/80" />
              <span className="sr-only">{t("playerLoading")}</span>
            </div>
          )}
          {!docked && (
            <Suspense fallback={null}>
              <PlayerTransport
                videoRef={videoRef}
                stageRef={stageRef}
                hlsRef={hlsRef}
                mediaTitle={title}
                onStop={audio?.stop ?? close}
                audioStage={!!audio}
                skipBack={audio?.skipBack}
                skipForward={audio?.skipForward}
                shuffle={audio?.shuffle}
                repeat={audio?.repeat}
                onNextInQueue={audio?.onNext}
                onPreviousInQueue={audio?.onPrevious}
                nextTitle={audio?.nextTitle}
                previousTitle={audio?.previousTitle}
                onMenuOpenChange={setMenuOpen}
                state={{
                  ...sharedState,
                  multipart: audio?.multipart,
                  phase: loading ? "loading" : "playing",
                  hlsActive: !!hlsRef.current,
                  tracksVersion,
                }}
              />
            </Suspense>
          )}
        </div>
      )}
    </main>,
    document.body,
  );
}
