import { type RefObject, useCallback, useEffect, useRef, useState } from "react";
import { getIdentityEpochSignal } from "@/lib/api";
import { playbackDurationSeconds } from "../lib/transport";
import {
  type ContainerSkips,
  effectiveSkips,
  longPauseAt,
  nextPauseStart,
  parseSilenceMap,
  type SilentSpan,
  type SleepTimer,
  skipFirstTarget,
  skipLastReached,
  sleepFade,
  sleepFadeSeconds,
  sleepRemaining,
} from "./listening";
import type { PartPlayback } from "./partTimeline";
import { noteSleepStop } from "./sleepStop";
import {
  cancelFadeAdvance,
  dropFadeAdvance,
  holdVolume,
  type VolumeHold,
  volumeHeld,
} from "./trackFade";

type VideoRef = RefObject<HTMLVideoElement | null>;

/**
 * Applies the listener's speed with pitch preserved (CORE-2960) while
 * `enabled`. The default rate is set too, so a reload of the source keeps it.
 * When it stops applying, the element goes back to 1x, so a Watch Party lead
 * does not hand the listener's own speed to the room; a rate something else
 * set meanwhile (a following party) is left alone.
 */
export function usePlaybackSpeed(videoRef: VideoRef, speed: number, enabled: boolean): void {
  useEffect(() => {
    const video = videoRef.current;
    if (!enabled || !video) return;
    video.preservesPitch = true;
    video.defaultPlaybackRate = speed;
    video.playbackRate = speed;
    return () => {
      const current = videoRef.current ?? video;
      current.defaultPlaybackRate = 1;
      if (current.playbackRate === speed) current.playbackRate = 1;
    };
  }, [videoRef, speed, enabled]);
}

// How far past a span's end a finished jump may land before it counts as the
// listener's own scrub (an element rounds a seek to a keyframe or sample).
const SCRUB_TOLERANCE_SECONDS = 0.5;

// null: the map could not be read, so the item counts as not mapped.
const silenceMaps = new Map<string, Promise<SilentSpan[] | null>>();

function loadSilenceMap(url: string): Promise<SilentSpan[] | null> {
  const cached = silenceMaps.get(url);
  if (cached) return cached;
  const request = fetch(url, { credentials: "same-origin", signal: getIdentityEpochSignal() })
    .then((response) => {
      if (!response.ok) throw new Error(`silence map ${response.status}`);
      return response.json();
    })
    .then(parseSilenceMap)
    .catch(() => {
      silenceMaps.delete(url);
      return null;
    });
  silenceMaps.set(url, request);
  return request;
}

/** Test seam: forget every fetched silence map. */
export function resetSilenceMaps(): void {
  silenceMaps.clear();
}

/**
 * Removes long pauses (CORE-2960): with `enabled` and a silence map, playback
 * jumps over every silent span of 0.8 s or more. Offsets are file time, the
 * element's own clock, so resume positions are unchanged. Returns whether the
 * item's map was read and the seconds saved this session.
 */
export function useLongPauseSkip(
  videoRef: VideoRef,
  url: string | undefined,
  enabled: boolean,
): { mapped: boolean; saved: number } {
  const [map, setMap] = useState<{ url: string; spans: SilentSpan[] | null } | null>(null);
  const [saved, setSaved] = useState(0);
  useEffect(() => {
    if (!enabled || !url) return;
    let current = true;
    void loadSilenceMap(url).then((spans) => {
      if (current) setMap({ url, spans });
    });
    return () => {
      current = false;
    };
  }, [url, enabled]);
  const spans = map && map.url === url ? map.spans : null;

  useEffect(() => {
    const video = videoRef.current;
    if (!enabled || !video || !spans?.length) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    // The span last jumped over, so a seek the element clamps short (a
    // transcode not yet that far) plays the rest instead of seeking again, and
    // where that jump started, so only the time actually skipped is counted.
    let jumped: SilentSpan | null = null;
    let jumpFrom: number | null = null;
    const check = () => {
      clearTimeout(timer);
      const time = video.currentTime;
      const span = longPauseAt(spans, time);
      const trailing =
        span !== undefined &&
        Number.isFinite(video.duration) &&
        video.duration > 0 &&
        span.end >= video.duration - 0.25;
      if (span && span !== jumped && !video.seeking && !video.paused && !trailing) {
        jumped = span;
        jumpFrom = time;
        video.currentTime = span.end;
        return;
      }
      // timeupdate fires a few times a second; a timer lands on the next
      // pause's start so little of it plays first.
      const next = nextPauseStart(spans, time);
      if (next === undefined || video.paused) return;
      const wait = ((next - time) / (video.playbackRate || 1)) * 1000;
      timer = setTimeout(check, Math.max(0, wait));
    };
    const seeked = () => {
      if (jumpFrom === null) {
        jumped = null; // The listener's own seek: every pause applies again.
      } else {
        const gained = video.currentTime - jumpFrom;
        // A listener scrub past the span while the automatic jump was pending
        // is theirs, not time saved.
        const scrubbed =
          jumped !== null && video.currentTime > jumped.end + SCRUB_TOLERANCE_SECONDS;
        if (scrubbed) jumped = null;
        else if (gained > 0) setSaved((total) => total + gained);
        jumpFrom = null;
      }
      check();
    };
    const events = ["timeupdate", "play", "pause", "ratechange"] as const;
    for (const event of events) video.addEventListener(event, check);
    video.addEventListener("seeked", seeked);
    check();
    return () => {
      clearTimeout(timer);
      for (const event of events) video.removeEventListener(event, check);
      video.removeEventListener("seeked", seeked);
    };
  }, [videoRef, enabled, spans]);
  return { mapped: spans !== null, saved };
}

/**
 * Applies a container's skip-first and skip-last seconds to the item `mediaID`
 * (CORE-3670) while `enabled`. Once the item is playing, a start at 0 or inside
 * the skipped range jumps to the offset; a resume past it is left alone. Once
 * the playhead reaches the skip-last cutoff the item ends once and the queue
 * advances as usual. Multipart audio uses the whole item's timeline.
 * Offsets that would leave nothing to play are ignored.
 */
export function useContainerSkips(
  videoRef: VideoRef,
  mediaID: string,
  skips: ContainerSkips,
  enabled: boolean,
  multipart?: PartPlayback,
): void {
  const { first, last } = skips;
  const startedMultipart = useRef<PartPlayback | undefined>(undefined);
  useEffect(() => {
    if (startedMultipart.current !== multipart) startedMultipart.current = undefined;
    const video = videoRef.current;
    if (!enabled || !video || !mediaID || (first === 0 && last === 0)) return;
    let started = multipart !== undefined && startedMultipart.current === multipart;
    let ended = false;
    const duration = () => multipart?.durationSeconds ?? video.duration;
    const position = () => multipart?.position() ?? video.currentTime;
    const markStarted = () => {
      started = true;
      startedMultipart.current = multipart;
    };
    const check = () => {
      // A preference changed mid-item: no `playing` event is coming, so a
      // running playhead past the start counts as begun (without a jump).
      if (!started && !video.paused && position() > 0) markStarted();
      if (!started) return;
      const runtime = duration();
      const effective = effectiveSkips({ first, last }, runtime);
      if (!skipLastReached(position(), runtime, effective.last)) {
        ended = false;
      } else if (!ended && !video.paused) {
        // Both routes deliver the same end event to the progress and queue
        // listeners. A multipart outro may begin before the final element.
        ended = true;
        if (multipart) multipart.finish();
        else video.currentTime = runtime;
      }
    };
    const begin = () => {
      if (started) return;
      markStarted();
      const effective = effectiveSkips({ first, last }, duration());
      const target = skipFirstTarget(position(), effective.first);
      if (target !== null) {
        if (multipart) multipart.seek(target);
        else video.currentTime = target;
      }
      check();
    };
    const reload = () => {
      if (multipart) return; // A Part load is still the same item.
      started = false;
      ended = false;
    };
    video.addEventListener("loadstart", reload);
    video.addEventListener("playing", begin);
    video.addEventListener("timeupdate", check);
    return () => {
      video.removeEventListener("loadstart", reload);
      video.removeEventListener("playing", begin);
      video.removeEventListener("timeupdate", check);
    };
  }, [videoRef, mediaID, first, last, enabled, multipart]);
}

/** How often the volume steps while the sleep timer fades it, so the fade sounds smooth. */
export const SLEEP_FADE_STEP_MS = 50;
/** How often the sleep timer checks the time left. */
const SLEEP_POLL_MS = 250;

/**
 * The sleep timer (CORE-2960): after a number of minutes, at the end of this
 * item or at the end of this chapter, the volume fades out over the last
 * stretch (up to 45 seconds, equal power), then playback pauses and the
 * listener's volume comes back, so the next play is not silent. A volume the
 * listener sets, a pause or a play, or a Play now skip ends the fade cleanly:
 * the level is theirs again, and what is left of the timer fades afresh from
 * it, so the stop never cuts. Cancelling or changing the timer gives the level
 * straight back. An item or chapter timer
 * ends with its item. It runs only while `enabled`; `durationSeconds` is the
 * server's duration, which a live transcode's element does not know yet.
 */
export function useSleepTimer(
  videoRef: VideoRef,
  mediaID: string,
  enabled: boolean,
  durationSeconds: number | undefined,
  multipart?: PartPlayback,
): {
  timer: SleepTimer | null;
  remaining: number | null;
  setTimer: (timer: SleepTimer | null) => void;
} {
  const [state, setState] = useState<{ timer: SleepTimer; mediaID: string } | null>(null);
  const [remaining, setRemaining] = useState<number | null>(null);
  const timer =
    state && (state.timer.kind === "minutes" || state.mediaID === mediaID) ? state.timer : null;
  const setTimer = useCallback(
    (next: SleepTimer | null) => setState(next ? { timer: next, mediaID } : null),
    [mediaID],
  );
  // Leaving the item ends its item or chapter timer, so coming back later does
  // not bring it back.
  useEffect(() => {
    setState((current) =>
      current && current.timer.kind !== "minutes" && current.mediaID !== mediaID ? null : current,
    );
  }, [mediaID]);
  const durationRef = useRef(durationSeconds);
  durationRef.current = durationSeconds;

  useEffect(() => {
    const first = videoRef.current;
    if (!timer || !first || !enabled) {
      setRemaining(null);
      return;
    }
    // The element the timer fades and pauses. Try again after an error mounts a
    // new one, and the timer moves to it (CORE-3365).
    let video = first;
    // The fade's hold on the volume, and the seconds left when it began: a
    // fade the listener interrupts starts again from their level over what is left.
    let hold: VolumeHold | null = null;
    let from = 0;
    // The fade's length, fixed by the time left when the timer is first measured.
    let fadeSeconds: number | null =
      timer.kind === "minutes" ? sleepFadeSeconds(timer.minutes * 60) : null;
    let finish: ReturnType<typeof setTimeout> | undefined;
    let stepping: ReturnType<typeof setInterval> | undefined;
    const letGo = () => {
      clearInterval(stepping);
      stepping = undefined;
      hold?.release(true);
      hold = null;
    };
    const measure = () =>
      sleepRemaining(timer, Date.now(), {
        currentTime: multipart?.position() ?? video.currentTime,
        playbackRate: video.playbackRate,
        duration:
          multipart?.durationSeconds ??
          (playbackDurationSeconds(durationRef.current, video.duration) || Number.NaN),
      });
    const fade = (left: number) => {
      // The listener's own volume, or a skip's fade, ends this fade, keeping their level.
      if (hold && (hold.theirs() || !hold.held())) {
        hold.release(false);
        hold = null;
      }
      if (fadeSeconds === null || video.paused) {
        letGo();
        return;
      }
      if (left >= fadeSeconds) {
        // The next poll could land past the fade's start, so a short fade steps from
        // here and still begins on time (CORE-3364).
        if (left - SLEEP_POLL_MS / 1000 > fadeSeconds) return letGo();
        // Back before the fade (a seek): the listener's level until it begins again.
        hold?.release(true);
        hold = null;
        stepping ??= setInterval(() => fade(measure()), SLEEP_FADE_STEP_MS);
        return;
      }
      if (!hold) {
        if (volumeHeld(video)) return; // A skip is fading; this fade starts once it is done.
        hold = holdVolume(video);
        // One step in, so even a fade only a step or two long is heard.
        from = Math.min(fadeSeconds, left + SLEEP_FADE_STEP_MS / 1000);
        stepping ??= setInterval(() => fade(measure()), SLEEP_FADE_STEP_MS);
      }
      hold.write(sleepFade(left, from));
    };
    // A pause gives the level back at once; a play starts what is left of the fade afresh.
    const playState = () => tick();
    const bind = (next: HTMLVideoElement) => {
      unbind();
      letGo();
      video = next;
      listen();
    };
    const events = ["pause", "play", "timeupdate", "partended"];
    const listen = () => {
      for (const event of events) video.addEventListener(event, playState);
    };
    const unbind = () => {
      for (const event of events) video.removeEventListener(event, playState);
    };
    function tick() {
      clearTimeout(finish);
      const mounted = videoRef.current;
      if (mounted && mounted !== video) bind(mounted);
      const left = measure();
      setRemaining(Number.isFinite(left) ? left : null);
      if (left <= 0) {
        // A skip still under way would start the next item, or leave it faded, after the stop.
        // Any element, and a load already under way: neither starts after the stop.
        cancelFadeAdvance();
        dropFadeAdvance(video);
        noteSleepStop();
        video.pause();
        letGo();
        setState(null);
        return;
      }
      if (fadeSeconds === null && Number.isFinite(left)) fadeSeconds = sleepFadeSeconds(left);
      // The last moments land on a timer of their own, so a fast speed cannot
      // carry the item past its end between ticks.
      if (left < 0.5 && !video.paused) finish = setTimeout(tick, left * 1000);
      fade(left);
    }
    tick();
    const interval = setInterval(tick, SLEEP_POLL_MS);
    listen();
    return () => {
      clearInterval(interval);
      clearTimeout(finish);
      unbind();
      letGo();
    };
  }, [videoRef, timer, enabled, multipart]);

  return { timer, remaining: timer ? remaining : null, setTimer };
}
