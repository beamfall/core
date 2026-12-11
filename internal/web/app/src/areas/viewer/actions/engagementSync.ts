import { useEffect, useRef, useSyncExternalStore } from "react";
import * as api from "@/lib/api";
import { subscribeEvents } from "@/lib/api";
import { requestManifestRefresh, requestSessionRefresh } from "@/lib/manifestRefresh";
import { reportEventStreamState } from "@/lib/serverConnection";

// One counter that moves whenever the bound Profile's watched, watchlist or
// rating state changes — in this tab (an item action just succeeded) or on
// another signed-in client (the server's Profile-gated `client.invalidate`
// event). Anything that renders engagement-derived data reads the counter and
// revalidates when it moves, so nothing needs a manual refresh.

const INVALIDATE_KIND = "client.invalidate";
// Sent when the client's cursor is too old to replay what it missed, so any
// engagement change may have been lost.
const FULL_REFRESH_KIND = "client.fullRefresh";
const ENGAGEMENT_CHANGED = "engagement-changed";
const NOTIFICATIONS_CHANGED = "notifications-changed";
const NOTIFICATIONS_CHANGED_EVENT = "beamfall:notifications-changed";

let epoch = 0;
const listeners = new Set<() => void>();

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

/** Announce that the bound Profile's engagement state changed. */
export function notifyEngagementChanged(): void {
  epoch += 1;
  for (const listener of listeners) listener();
}

function notifyNotificationsChanged(): void {
  window.dispatchEvent(new Event(NOTIFICATIONS_CHANGED_EVENT));
}

/** The engagement counter now, for a cache that must drop reads made before a change. */
export function readEngagementEpoch(): number {
  return epoch;
}

/** A counter that changes each time engagement state changes; use it as an effect dependency. */
export function useEngagementEpoch(): number {
  return useSyncExternalStore(
    subscribe,
    () => epoch,
    () => epoch,
  );
}

function readInvalidationReason(data: unknown): string | undefined {
  if (typeof data !== "string") return undefined;
  try {
    const envelope = JSON.parse(data) as { payload?: { reason?: string } };
    return envelope.payload?.reason;
  } catch {
    return undefined;
  }
}

/** Whether an SSE frame is the server's engagement-changed invalidation. */
export function isEngagementInvalidation(data: unknown): boolean {
  return readInvalidationReason(data) === ENGAGEMENT_CHANGED;
}

/** Whether an SSE frame is the server's notifications-changed invalidation. */
export function isNotificationsInvalidation(data: unknown): boolean {
  return readInvalidationReason(data) === NOTIFICATIONS_CHANGED;
}

/**
 * Mount once per viewer session: turns the server's invalidation events into epoch changes.
 * `onEvent` sees every frame of the same stream, so other viewer features (the cross-device
 * remote) share this one subscription instead of opening their own.
 */
export function useEngagementEvents(
  onEvent?: (event: MessageEvent) => void,
  profileID?: string,
): void {
  const handler = useRef(onEvent);
  handler.current = onEvent;
  useEffect(() => {
    const readEpochSignal = Object.hasOwn(api, "getIdentityEpochSignal")
      ? api.getIdentityEpochSignal
      : undefined;
    const readExpectedProfile = Object.hasOwn(api, "getExpectedProfile")
      ? api.getExpectedProfile
      : undefined;
    const epochSignal = readEpochSignal?.();
    const expectedProfile = profileID ?? readExpectedProfile?.();
    let active = true;
    const sameIdentity = () =>
      active &&
      !epochSignal?.aborted &&
      (!epochSignal || !readEpochSignal || readEpochSignal() === epochSignal) &&
      (!expectedProfile || !readExpectedProfile || readExpectedProfile() === expectedProfile);
    const unsubscribe = subscribeEvents(
      (event) => {
        if (!sameIdentity()) return;
        if (event.type === FULL_REFRESH_KIND) {
          notifyEngagementChanged();
          notifyNotificationsChanged();
        } else if (event.type === INVALIDATE_KIND) {
          if (isEngagementInvalidation(event.data)) {
            notifyEngagementChanged();
          } else if (isNotificationsInvalidation(event.data)) {
            notifyNotificationsChanged();
          }
        }
        handler.current?.(event);
      },
      undefined,
      (state) => {
        if (!sameIdentity()) return;
        const recovered = reportEventStreamState(state);
        if (recovered) {
          requestManifestRefresh();
          notifyEngagementChanged();
          notifyNotificationsChanged();
          navigator.serviceWorker
            ?.getRegistration?.()
            .then((reg) => reg?.update())
            .catch(() => {});
        }
      },
      () => {
        if (!sameIdentity()) return;
        reportEventStreamState("reconnecting");
        requestSessionRefresh({ epoch: epochSignal, profileID: expectedProfile });
      },
    );
    return () => {
      active = false;
      unsubscribe();
      reportEventStreamState("live");
    };
  }, [profileID]);
}
