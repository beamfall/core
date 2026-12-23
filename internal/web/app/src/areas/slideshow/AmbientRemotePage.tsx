import { EyeOff, Heart, Pause, Play, SkipForward, Smartphone } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router";
import { Button } from "@/components/ui/button";
import { subscribeEvents } from "@/lib/api";
import type { GenericMediaInfo } from "@/lib/graphql/types";
import { fetchMedia } from "@/lib/graphql/viewer";
import { useT } from "@/lib/i18n";
import { artworkBucketURL } from "../viewer/lib/artwork";
import { setMediaFavorite } from "../viewer/lib/imageViewer";
import { mediaPath } from "../viewer/lib/mediaAddress";
import {
  msUntilNextSlide,
  parseSlideFrame,
  type RemoteSlides,
  type SlideAction,
  sendSlideAction,
} from "./lib/ambientRemote";
import "./ambient-remote.css";

/** The Ambient remote page (/ambient-remote, CORE-2990, photos design T7). */
export function AmbientRemotePage() {
  const t = useT();
  const navigate = useNavigate();
  const [slides, setSlides] = useState<RemoteSlides | null>(null);
  const [media, setMedia] = useState<GenericMediaInfo | null>(null);
  const [favourited, setFavourited] = useState(false);
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);

  useEffect(
    () =>
      subscribeEvents((event) => {
        const frame = parseSlideFrame(event);
        if (frame) setSlides(frame);
      }),
    [],
  );

  // The group names the showing item on each transition; between them the
  // timeline moves on its own, so re-read it at every slide boundary.
  const groupID = slides?.groupID ?? "";
  useEffect(() => {
    if (!slides) return;
    const wait = msUntilNextSlide(slides, Date.now());
    if (wait === null) return;
    const timer = window.setTimeout(() => {
      sendSlideAction(slides.groupID, "current").then(
        (cur) => setSlides((s) => (s ? { ...s, ...cur } : s)),
        () => setFailed(true),
      );
    }, wait + 50);
    return () => window.clearTimeout(timer);
  }, [slides]);

  const item = slides?.item ?? "";
  useEffect(() => {
    setFavourited(false);
    if (!item) {
      setMedia(null);
      return;
    }
    const controller = new AbortController();
    fetchMedia(item, controller.signal).then(setMedia, () => setMedia(null));
    return () => controller.abort();
  }, [item]);

  const run = useCallback(async (work: () => Promise<unknown>) => {
    setBusy(true);
    setFailed(false);
    try {
      await work();
    } catch {
      setFailed(true);
    } finally {
      setBusy(false);
    }
  }, []);
  const command = (action: SlideAction) => run(() => sendSlideAction(groupID, action));

  if (!slides) {
    return (
      <main className="ambient-remote" aria-labelledby="ambient-remote-title">
        <h1 id="ambient-remote-title">{t("ambientRemoteTitle")}</h1>
        <p className="ambient-remote-empty">{t("ambientRemoteWaiting")}</p>
        <Button variant="outline" size="sm" className="self-start" asChild>
          <Link to="/">{t("tabHome")}</Link>
        </Button>
      </main>
    );
  }
  const art = artworkBucketURL(media?.artworkSlots?.poster ?? "", "w640");
  return (
    <main className="ambient-remote" aria-labelledby="ambient-remote-title">
      <h1 id="ambient-remote-title">{t("ambientRemoteTitle")}</h1>
      <figure className="ambient-remote-slide">
        {art ? <img src={art} alt={media?.title ?? ""} /> : <div aria-hidden />}
        {media?.title && <figcaption>{media.title}</figcaption>}
      </figure>
      <div className="ambient-remote-transport">
        <Button
          size="lg"
          onClick={() => command(slides.paused ? "resume" : "pause")}
          disabled={busy}
        >
          {slides.paused ? <Play aria-hidden /> : <Pause aria-hidden />}
          {slides.paused ? t("ambientRemoteResume") : t("ambientRemotePause")}
        </Button>
        <Button size="lg" variant="outline" onClick={() => command("next")} disabled={busy}>
          <SkipForward aria-hidden />
          {t("ambientRemoteSkip")}
        </Button>
      </div>
      <div className="ambient-remote-item">
        <Button
          variant="ghost"
          aria-pressed={favourited}
          disabled={busy || !item}
          onClick={() => run(async () => setFavourited(await setMediaFavorite(item, !favourited)))}
        >
          <Heart aria-hidden fill={favourited ? "currentColor" : "none"} />
          {favourited ? t("ambientRemoteFavourited") : t("ambientRemoteFavourite")}
        </Button>
        <Button variant="ghost" disabled={busy || !item} onClick={() => command("hide")}>
          <EyeOff aria-hidden />
          {t("ambientRemoteHide")}
        </Button>
        <Button variant="ghost" disabled={!item} onClick={() => navigate(mediaPath("view", item))}>
          <Smartphone aria-hidden />
          {t("ambientRemoteOpen")}
        </Button>
      </div>
      {failed && (
        <p role="alert" className="ambient-remote-error">
          {t("ambientRemoteFailed")}
        </p>
      )}
    </main>
  );
}
