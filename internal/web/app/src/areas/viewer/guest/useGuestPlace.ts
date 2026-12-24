import { type RefObject, useCallback, useEffect, useRef } from "react";
import { guestErrorKind, sendGuestHeartbeat } from "./guestApi";

// Short, as the player can hold minutes of video after the owner stops the link.
export const GUEST_HEARTBEAT_MS = 5_000;

/**
 * Holds the guest's viewer place while a player is open, paused or casting
 * included, and gives it up when the player closes. `mediaID` is null while no
 * player holds a place. Moving to another item keeps the place.
 */
export function useGuestPlace({
  token,
  mediaID,
  castingRef,
  onEnded,
  onInUse,
}: {
  token: string;
  mediaID: string | null;
  castingRef: RefObject<boolean>;
  onEnded: () => void;
  onInUse: () => void;
}): { check: () => Promise<boolean> } {
  const current = useRef({ mediaID, onEnded, onInUse });
  current.current = { mediaID, onEnded, onInUse };
  const lost = useRef(false);

  /** One beat; false when the place or the link is gone. An unreachable server is not that. */
  const beat = useCallback(async (): Promise<boolean> => {
    const id = current.current.mediaID;
    if (!id) return true;
    try {
      await sendGuestHeartbeat(token, id, true);
    } catch (error) {
      const kind = guestErrorKind(error);
      if (kind !== "refused" && kind !== "in-use") return true;
      // A late answer for a player that has closed changes nothing.
      if (!current.current.mediaID) return false;
      lost.current = true;
      if (kind === "refused") current.current.onEnded();
      else current.current.onInUse();
      return false;
    }
    return true;
  }, [token]);

  const active = mediaID !== null;
  const lastID = useRef(mediaID);
  if (mediaID) lastID.current = mediaID;

  useEffect(() => {
    if (!active) return;
    lost.current = false;
    let left = false;
    const leave = () => {
      if (left || lost.current || !lastID.current) return;
      left = true;
      void sendGuestHeartbeat(token, lastID.current, false).catch(() => {});
    };
    // A receiver keeps playing after this page goes; its place then lapses by itself.
    const onHide = () => {
      if (!castingRef.current) leave();
    };
    const onShow = (event: PageTransitionEvent) => {
      if (!event.persisted) return;
      left = false;
      void beat();
    };
    const timer = window.setInterval(() => void beat(), GUEST_HEARTBEAT_MS);
    window.addEventListener("pagehide", onHide);
    window.addEventListener("pageshow", onShow);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("pagehide", onHide);
      window.removeEventListener("pageshow", onShow);
      leave();
    };
  }, [active, token, beat, castingRef]);

  return { check: beat };
}
