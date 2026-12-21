// The full-screen live player (ADR-0244 D5, CORE-3778). It tunes one Live
// Source through core and plays core's sliding HLS window: a Live badge at
// the edge, Go to live when paused behind it, and no seek bar, since the
// window is all there is. The tune is released when the player closes.
import Hls from "hls.js";
import { ArrowLeft, Maximize, Minimize, Pause, Play, Volume2, VolumeX } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useParams } from "react-router";
import { Button } from "@/components/ui/button";
import { useDocumentTitle } from "@/lib/documentTitle";
import { useT } from "@/lib/i18n";
import { nodePath } from "@/lib/nodePath";
import { useSession } from "@/lib/session";
import { usePlayerHost } from "../player/PlayerHost";
import { LiveSourceMark, slotTitle } from "./LiveParts";
import { behindLive, createLiveHls, liveEdge, liveEngineFor } from "./liveEngine";
import { isAiring } from "./liveGuide";
import { LiveTuneError, type LiveTuneFailure, releaseLiveTune, requestLiveTune } from "./liveTune";
import { useLiveLineup, useNow } from "./useLiveLineup";
import "./live-tv.css";

type TuneState =
  | { phase: "tuning" }
  | { phase: "playing"; url: string }
  | { phase: "failed"; failure: LiveTuneFailure };

const FAILURE_KEY = {
  locked: "liveTvFailLocked",
  busy: "liveTvFailBusy",
  gone: "liveTvFailGone",
  unavailable: "liveTvFailUnavailable",
} as const;

const IDLE_MS = 3000;

export function LivePlayerPage() {
  const t = useT();
  const navigate = useNavigate();
  const { libraryId = "", sourceId = "" } = useParams();
  const { manifest } = useSession();
  const host = usePlayerHost();
  const now = useNow();
  const { sources } = useLiveLineup(libraryId);
  const source = sources?.find((entry) => entry.id === sourceId);
  const [tune, setTune] = useState<TuneState>({ phase: "tuning" });
  const [attempt, setAttempt] = useState(0);
  const [chromeHidden, setChromeHidden] = useState(false);

  useDocumentTitle(source?.title ?? t("liveTvTitle"), t("brand"));

  // Live playback replaces whatever the docked player had going.
  const stopDocked = useRef(host?.stop);
  useEffect(() => {
    stopDocked.current?.();
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    setTune({ phase: "tuning" });
    requestLiveTune(sourceId, controller.signal).then(
      (next) => setTune({ phase: "playing", url: next.url }),
      (err) => {
        if (controller.signal.aborted) return;
        setTune({
          phase: "failed",
          failure: err instanceof LiveTuneError ? err.failure : "unavailable",
        });
      },
    );
    return () => {
      controller.abort();
      releaseLiveTune(sourceId);
    };
  }, [sourceId, attempt]);

  const back = useCallback(() => {
    const node = (manifest?.navigation ?? []).find((entry) => entry.libraryID === libraryId);
    if (window.history.length > 1) navigate(-1);
    else navigate(node ? nodePath(node.id, "", node.libraryID) : "/");
  }, [manifest, libraryId, navigate]);

  const current = source && isAiring(source.now, now) ? source.now : null;

  return (
    <div className="bf-live-player" data-idle={chromeHidden ? "" : undefined}>
      {tune.phase === "playing" && (
        <LiveVideo
          url={tune.url}
          onFatal={() => setTune({ phase: "failed", failure: "unavailable" })}
          onChromeHidden={setChromeHidden}
        />
      )}
      <header className="bf-live-player-top">
        <Button variant="ghost" size="icon" aria-label={t("liveTvBack")} onClick={back}>
          <ArrowLeft aria-hidden />
        </Button>
        {source && <LiveSourceMark source={source} />}
        <div className="bf-live-player-title">
          <h1>{source?.title ?? t("liveTvTitle")}</h1>
          {current && <p>{slotTitle(current, t("liveTvWithheld"))}</p>}
        </div>
      </header>
      {tune.phase === "tuning" && (
        <p className="bf-live-player-status" aria-live="polite">
          {t("liveTvTuning")}
        </p>
      )}
      {tune.phase === "failed" && (
        <div className="bf-live-player-status" role="alert">
          <p>{t(FAILURE_KEY[tune.failure])}</p>
          {tune.failure !== "locked" && tune.failure !== "gone" && (
            <Button variant="outline" size="sm" onClick={() => setAttempt((count) => count + 1)}>
              {t("liveTvRetry")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

function LiveVideo({
  url,
  onFatal,
  onChromeHidden,
}: {
  url: string;
  onFatal: () => void;
  /** The header and controls hide together while playing and idle. */
  onChromeHidden: (hidden: boolean) => void;
}) {
  const t = useT();
  const videoRef = useRef<HTMLVideoElement>(null);
  const hlsRef = useRef<Hls | null>(null);
  const [paused, setPaused] = useState(true);
  const [muted, setMuted] = useState(false);
  const [volume, setVolume] = useState(1);
  const [behind, setBehind] = useState(false);
  const [fullscreen, setFullscreen] = useState(false);
  const [idle, setIdle] = useState(false);
  const idleTimer = useRef<number | undefined>(undefined);
  const fatal = useRef(onFatal);
  fatal.current = onFatal;

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;
    const engine = liveEngineFor(video);
    let hls: Hls | null = null;
    if (engine === "hlsjs") {
      hls = createLiveHls();
      hlsRef.current = hls;
      let recovered = false;
      hls.on(Hls.Events.ERROR, (_event, data) => {
        if (!data.fatal) return;
        if (data.type === Hls.ErrorTypes.MEDIA_ERROR && !recovered) {
          recovered = true;
          hls?.recoverMediaError();
          return;
        }
        fatal.current();
      });
      hls.loadSource(url);
      hls.attachMedia(video);
    } else if (engine === "native") {
      video.src = url;
    } else {
      fatal.current();
      return;
    }
    video.play().catch(() => {
      // Autoplay with sound was refused: start muted, the viewer unmutes.
      video.muted = true;
      setMuted(true);
      video.play().catch(() => {});
    });
    return () => {
      hls?.destroy();
      hlsRef.current = null;
      video.removeAttribute("src");
      video.load();
    };
  }, [url]);

  useEffect(() => {
    const onChange = () => setFullscreen(document.fullscreenElement !== null);
    document.addEventListener("fullscreenchange", onChange);
    return () => document.removeEventListener("fullscreenchange", onChange);
  }, []);

  const chromeHidden = useRef(onChromeHidden);
  chromeHidden.current = onChromeHidden;
  useEffect(() => {
    chromeHidden.current(idle && !paused);
  }, [idle, paused]);
  useEffect(() => () => chromeHidden.current(false), []);

  useEffect(() => () => window.clearTimeout(idleTimer.current), []);

  // Paused, the edge keeps moving while currentTime stands still.
  useEffect(() => {
    if (!paused) return;
    const timer = window.setInterval(() => {
      const video = videoRef.current;
      if (video) setBehind(behindLive(video.currentTime, liveEdge(video, hlsRef.current)));
    }, 2000);
    return () => window.clearInterval(timer);
  }, [paused]);

  const wake = useCallback(() => {
    setIdle(false);
    window.clearTimeout(idleTimer.current);
    idleTimer.current = window.setTimeout(() => setIdle(true), IDLE_MS);
  }, []);

  const hidden = useRef(false);
  hidden.current = idle && !paused;
  // Set when a touch lands on hidden chrome, so its click only reveals it.
  const revealTap = useRef(false);

  // Any pointer movement or press over the stage, header included, shows the
  // chrome. Touch has no hover, so the press is how a phone brings it back.
  useEffect(() => {
    const stage = videoRef.current?.closest(".bf-live-player");
    const onDown = (event: Event) => {
      revealTap.current = hidden.current && (event as PointerEvent).pointerType !== "mouse";
      wake();
    };
    stage?.addEventListener("pointermove", wake);
    stage?.addEventListener("pointerdown", onDown);
    wake();
    return () => {
      stage?.removeEventListener("pointermove", wake);
      stage?.removeEventListener("pointerdown", onDown);
    };
  }, [wake]);

  const togglePlay = useCallback(() => {
    const video = videoRef.current;
    if (!video) return;
    if (video.paused) video.play().catch(() => {});
    else video.pause();
  }, []);

  const toggleMute = useCallback(() => {
    const video = videoRef.current;
    if (!video) return;
    video.muted = !video.muted;
  }, []);

  const goLive = useCallback(() => {
    const video = videoRef.current;
    if (!video) return;
    const edge = liveEdge(video, hlsRef.current);
    if (edge !== null) video.currentTime = edge;
    video.play().catch(() => {});
  }, []);

  const toggleFullscreen = useCallback(() => {
    const stage = videoRef.current?.closest(".bf-live-player");
    if (document.fullscreenElement) document.exitFullscreen?.().catch(() => {});
    else (stage as HTMLElement | null)?.requestFullscreen?.().catch(() => {});
  }, []);

  useEffect(() => {
    const onKey = (event: globalThis.KeyboardEvent) => {
      const target = event.target as HTMLElement | null;
      if (target?.closest("input, button, a")) return;
      if (event.key === " " || event.key === "k") togglePlay();
      else if (event.key === "m") toggleMute();
      else if (event.key === "f") toggleFullscreen();
      else return;
      event.preventDefault();
      wake();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [togglePlay, toggleMute, toggleFullscreen, wake]);

  return (
    <>
      <video
        ref={videoRef}
        className="bf-live-player-video"
        playsInline
        onClick={() => {
          if (revealTap.current) revealTap.current = false;
          else togglePlay();
        }}
        onPlay={() => {
          setPaused(false);
          wake();
        }}
        onPause={() => setPaused(true)}
        onVolumeChange={(event) => {
          setMuted(event.currentTarget.muted);
          setVolume(event.currentTarget.volume);
        }}
        onTimeUpdate={(event) => {
          const video = event.currentTarget;
          setBehind(behindLive(video.currentTime, liveEdge(video, hlsRef.current)));
        }}
      />
      <div className="bf-live-player-controls">
        <Button
          variant="ghost"
          size="icon"
          aria-label={t(paused ? "liveTvPlay" : "liveTvPause")}
          onClick={togglePlay}
        >
          {paused ? <Play aria-hidden /> : <Pause aria-hidden />}
        </Button>
        <Button
          variant="ghost"
          size="icon"
          aria-label={t(muted ? "liveTvUnmute" : "liveTvMute")}
          onClick={toggleMute}
        >
          {muted ? <VolumeX aria-hidden /> : <Volume2 aria-hidden />}
        </Button>
        <input
          type="range"
          className="bf-live-player-volume"
          aria-label={t("liveTvVolume")}
          min={0}
          max={1}
          step={0.05}
          value={muted ? 0 : volume}
          onChange={(event) => {
            const video = videoRef.current;
            if (!video) return;
            video.volume = Number(event.currentTarget.value);
            video.muted = video.volume === 0;
          }}
        />
        {behind ? (
          <Button variant="outline" size="sm" className="bf-live-player-golive" onClick={goLive}>
            {t("liveTvGoLive")}
          </Button>
        ) : (
          <span className="bf-live-player-badge">{t("liveTvLive")}</span>
        )}
        <Button
          variant="ghost"
          size="icon"
          className="ml-auto"
          aria-label={t(fullscreen ? "liveTvExitFullscreen" : "liveTvFullscreen")}
          onClick={toggleFullscreen}
        >
          {fullscreen ? <Minimize aria-hidden /> : <Maximize aria-hidden />}
        </Button>
      </div>
    </>
  );
}
