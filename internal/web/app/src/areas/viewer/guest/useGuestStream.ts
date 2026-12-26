import Hls from "hls.js";
import { type RefObject, useCallback, useEffect, useRef, useState } from "react";
import { probeCapabilityProfile } from "../lib/capabilityProfile";
import { hlsStreamOf, type PlaybackInfo, type PlaybackTrackChoice } from "../lib/playback";
import { engineFor } from "../player/engine";
import { hlsConfig } from "../player/hlsConfig";
import { type PartTimeline, partAt, partTimeline, peerParts } from "../player/partTimeline";
import {
  attachCaptionElements,
  captionElement,
  captionLocale,
  isBurnInCaption,
  matchSelectedCaption,
  removeCaptionElements,
  showCaptionElement,
  startNativeCaption,
} from "../player/streamTracks";
import { fetchGuestPlaybackInfo, guestErrorKind } from "./guestApi";

export type GuestStreamProblem = "failed" | "not-available" | "unsupported";

// Renegotiations in a row before the guest is asked to try again.
// MediaError codes: the file does not decode, or its format is not supported.
const UNPLAYABLE = new Set([3, 4]);
const MAX_RETRIES = 3;
// Playing this long past a renegotiation counts as recovered.
const RECOVERED_SECONDS = 20;

interface Request {
  at: number;
  play: boolean;
}

/** The guest's position in one item, kept by the page across player remounts. */
export interface GuestPosition {
  mediaID: string;
  seconds: number;
}

/**
 * Plays one item of a guest link in `videoRef`: negotiates the route with the
 * guest credential, attaches native playback or hls.js, and negotiates again
 * when the stream fails while the link still stands.
 */
export function useGuestStream({
  videoRef,
  token,
  mediaID,
  autoplay,
  positionRef,
  castingRef,
  checkPlace,
  onReady,
  onEnded,
  onInUse,
}: {
  videoRef: RefObject<HTMLVideoElement | null>;
  token: string;
  mediaID: string;
  autoplay: boolean;
  positionRef: RefObject<GuestPosition | null>;
  castingRef: RefObject<boolean>;
  /** Asks whether this guest still holds a place; it reports the loss itself. */
  checkPlace: () => Promise<boolean>;
  onReady: () => void;
  onEnded: () => void;
  onInUse: () => void;
}) {
  const saved = positionRef.current;
  const [request, setRequest] = useState<Request>({
    at: saved?.mediaID === mediaID ? saved.seconds : 0,
    play: autoplay,
  });
  const [info, setInfo] = useState<PlaybackInfo | null>(null);
  const [problem, setProblem] = useState<GuestStreamProblem | null>(null);
  const [caption, setCaption] = useState<string | null>(null);
  const [timeline, setTimeline] = useState<PartTimeline | null>(null);
  const [part, setPart] = useState(0);
  const choice = useRef<PlaybackTrackChoice>({});
  // undefined until the guest picks: the server's own pick shows until then.
  const captionPick = useRef<string | null | undefined>(undefined);
  const retries = useRef(0);
  // Set once the browser cannot play this item's own file.
  const needsHls = useRef(false);
  const position = useRef<() => number>(() => request.at);
  const seekRef = useRef<(seconds: number) => void>(() => {});
  const callbacks = useRef({ checkPlace, onReady, onEnded, onInUse });
  callbacks.current = { checkPlace, onReady, onEnded, onInUse };

  const reload = useCallback((play: boolean) => setRequest({ at: position.current(), play }), []);

  const wantsPlay = useCallback(() => {
    const video = videoRef.current;
    return !castingRef.current && !!video && !video.paused;
  }, [videoRef, castingRef]);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    let hls: Hls | null = null;

    const recover = async (play: boolean) => {
      hls?.stopLoad();
      if (!(await callbacks.current.checkPlace()) || signal.aborted) return;
      if (retries.current >= MAX_RETRIES) {
        setProblem("failed");
        return;
      }
      retries.current += 1;
      reload(play);
    };

    const negotiate = async (): Promise<PlaybackInfo> => {
      // The guest has no Profile, so no saved preferences are read.
      const capabilityProfile = await probeCapabilityProfile({ clientPrefs: [] });
      return fetchGuestPlaybackInfo(
        token,
        { mediaID, capabilityProfile, ...choice.current },
        signal,
      );
    };

    const open = async () => {
      setProblem(null);
      let loaded = await negotiate();
      if (captionPick.current === undefined) {
        const picked = matchSelectedCaption(loaded.captionTracks, loaded.selectedSubtitleTrack);
        captionPick.current = picked?.id ?? null;
        // A picture subtitle is part of the video, which has to be asked for.
        if (picked && isBurnInCaption(picked)) {
          choice.current.selectedSubtitleIndex = picked.streamIndex;
          loaded = await negotiate();
        }
      }
      const video = videoRef.current;
      if (signal.aborted || !video) return;
      callbacks.current.onReady();
      setInfo(loaded);
      setCaption(captionPick.current);

      const converted = needsHls.current ? hlsStreamOf(loaded.streams) : undefined;
      const stream = converted ?? loaded.streams?.[0];
      if (!stream?.url) {
        setProblem("not-available");
        return;
      }
      const engine = engineFor(video, stream);
      if (engine === "unsupported") {
        setProblem("unsupported");
        return;
      }
      attachCaptionElements(video, loaded.captionTracks, captionLocale());
      showCaption(video, captionPick.current);

      const play = () => {
        // A browser that blocks this leaves the controls for the guest to press.
        if (request.play && !castingRef.current) void video.play().catch(() => {});
      };
      const parts = partTimeline(loaded, stream);
      setTimeline(parts);
      // The last time the element reported, as an error or a new source resets it.
      let seconds = request.at;
      let clock = () => video.currentTime;
      position.current = () => seconds;
      video.addEventListener(
        "timeupdate",
        () => {
          seconds = clock();
          positionRef.current = { mediaID, seconds };
          if (parts) setPart(partAt(parts, seconds).index);
          if (Math.abs(seconds - request.at) > RECOVERED_SECONDS) retries.current = 0;
        },
        { signal },
      );

      if (engine === "hlsjs") {
        hls = new Hls(hlsConfig(request.at));
        let mediaRecovered = false;
        hls.on(Hls.Events.ERROR, (_event, data) => {
          if (!data.fatal || signal.aborted) return;
          if (data.type === Hls.ErrorTypes.MEDIA_ERROR && !mediaRecovered) {
            mediaRecovered = true;
            hls?.recoverMediaError();
            return;
          }
          void recover(wantsPlay());
        });
        hls.loadSource(stream.url);
        hls.attachMedia(video);
        play();
        return;
      }

      // An error can pause the element, so remember what the guest last chose.
      let playing = request.play;
      video.addEventListener("play", () => (playing = true), { signal });
      video.addEventListener("pause", () => !video.error && (playing = false), { signal });
      video.addEventListener(
        "error",
        () => {
          const code = video.error?.code;
          if (stream.kind !== "hls" && !parts && code !== undefined && UNPLAYABLE.has(code))
            needsHls.current = true;
          void recover(playing);
        },
        { signal },
      );
      if (parts) {
        const peer = peerParts(
          video,
          parts,
          signal,
          () => {},
          () => {},
        );
        clock = () => peer.position();
        seekRef.current = (seconds) => peer.seek(seconds);
        video.addEventListener("ended", () => peer.advance(), { signal });
        peer.seek(request.at);
      } else {
        video.addEventListener(
          "loadedmetadata",
          () => {
            if (request.at > 0) video.currentTime = request.at;
          },
          { signal, once: true },
        );
        video.src = stream.url;
      }
      play();
    };

    open().catch((error: unknown) => {
      if (signal.aborted) return;
      const kind = guestErrorKind(error);
      if (kind === "refused") callbacks.current.onEnded();
      else if (kind === "in-use") callbacks.current.onInUse();
      else setProblem(kind === "not-available" ? "not-available" : "failed");
    });

    const video = videoRef.current;
    return () => {
      controller.abort();
      hls?.destroy();
      if (!video) return;
      removeCaptionElements(video);
      video.pause();
      video.removeAttribute("src");
      video.load();
    };
  }, [request, token, mediaID, videoRef, positionRef, castingRef, reload, wantsPlay]);

  // The browser's own caption menu can turn a track on or off too.
  useEffect(() => {
    const video = videoRef.current;
    const list = video?.textTracks;
    if (!video || !list?.addEventListener || !info) return;
    const texts = (info.captionTracks ?? []).filter((track) => track.url);
    const onChange = () => {
      const shown = texts.find(
        (track) => captionElement(video, track.id)?.track.mode === "showing",
      );
      const current = captionPick.current;
      if (shown) {
        const element = captionElement(video, shown.id);
        if (element && !element.src) startNativeCaption(element);
      } else if (!texts.some((track) => track.id === current)) {
        return;
      }
      captionPick.current = shown?.id ?? null;
      setCaption(captionPick.current);
    };
    list.addEventListener("change", onChange);
    return () => list.removeEventListener("change", onChange);
  }, [info, videoRef]);

  const pickCaption = (id: string | null) => {
    const video = videoRef.current;
    const track = info?.captionTracks?.find((entry) => entry.id === id);
    const burnIndex = track && isBurnInCaption(track) ? track.streamIndex : undefined;
    const renegotiate = burnIndex !== choice.current.selectedSubtitleIndex;
    captionPick.current = id;
    setCaption(id);
    if (renegotiate) {
      choice.current = { ...choice.current, selectedSubtitleIndex: burnIndex };
      reload(wantsPlay());
    } else if (video) {
      showCaption(video, id);
    }
  };

  const pickAudio = (streamIndex: number) => {
    choice.current = { ...choice.current, selectedAudioIndex: streamIndex };
    reload(wantsPlay());
  };

  return {
    info,
    problem,
    caption,
    pickCaption,
    pickAudio,
    parts: timeline?.parts ?? [],
    part,
    pickPart: (index: number) => {
      const target = timeline?.parts[index];
      if (target) seekRef.current(target.startSeconds);
    },
    retry: () => {
      retries.current = 0;
      reload(true);
    },
  };
}

function showCaption(video: HTMLVideoElement, id: string | null | undefined) {
  showCaptionElement(video, id ?? null);
  const element = id ? captionElement(video, id) : null;
  // Styled subtitles wait for a renderer this player does not carry.
  if (element) startNativeCaption(element);
}
