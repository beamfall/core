import { useCallback, useEffect, useRef, useState } from "react";
import { fetchDirectStream } from "./imageViewer";
import type { MotionPart } from "./motionPart";
import { endPlayback } from "./playback";

type Stream = { still: string; clip: string; url: string };

/**
 * The motion clip of the still on screen (CORE-2987). prepare() fetches the
 * clip's direct stream (a press starts it, so the hold delay hides the wait),
 * play() shows it muted in place of the still and stop() returns to the still.
 * Leaving the still drops its stream, which ends that playback session.
 */
export function useMotionPlayback(stillID: string | undefined, part: MotionPart | null) {
  const [stream, setStream] = useState<Stream | null>(null);
  const [playing, setPlaying] = useState(false);
  const request = useRef(0);
  const pending = useRef<string | null>(null);
  const currentStill = useRef(stillID);
  currentStill.current = stillID;

  useEffect(() => {
    void stillID;
    request.current += 1;
    pending.current = null;
    setPlaying(false);
    setStream(null);
  }, [stillID]);

  const clipID = stream?.clip;
  useEffect(() => {
    if (!clipID) return;
    return () => endPlayback(clipID);
  }, [clipID]);

  const clip = part?.mediaID;
  const prepare = useCallback(() => {
    if (!stillID || !clip) return;
    if (pending.current === clip || (stream?.still === stillID && stream.clip === clip)) return;
    const still = stillID;
    const r = ++request.current;
    pending.current = clip;
    fetchDirectStream(clip, "video").then(
      (url) => {
        if (r !== request.current) {
          // Superseded by leaving the still: nothing else owns this session.
          if (currentStill.current !== still) endPlayback(clip);
          return;
        }
        pending.current = null;
        if (url) setStream({ still, clip, url });
      },
      () => {
        if (r === request.current) pending.current = null;
      },
    );
  }, [clip, stillID, stream]);

  const play = useCallback(() => {
    if (!clip) return;
    prepare();
    setPlaying(true);
  }, [clip, prepare]);
  const stop = useCallback(() => setPlaying(false), []);

  const url = stream && stream.still === stillID && stream.clip === clip ? stream.url : "";
  return { url, playing: playing && !!clip, play, stop, prepare };
}
