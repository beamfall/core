import { startTransition, useCallback, useEffect, useOptimistic, useRef, useState } from "react";
import { fetchItemState, setRating, setWatched, setWatchlisted } from "@/lib/graphql";
import type { ItemStateInfo, ItemTarget } from "@/lib/graphql/types";
import { notifyEngagementChanged, useEngagementEpoch } from "./engagementSync";

/** The target for a feed item: a "media" item is one Media, anything else is an Entity. */
export function itemTargetFor(item: { id: string; kind: string }): ItemTarget {
  return item.kind === "media" ? { mediaID: item.id } : { entityID: item.id };
}

function targetKey(target: ItemTarget): string {
  return "mediaID" in target ? `media:${target.mediaID}` : `entity:${target.entityID}`;
}

export interface ItemActions {
  /** The Profile's state for the item; null until the first load settles. */
  state: ItemStateInfo | null;
  /** True while an action is in flight. */
  pending: boolean;
  /** True when the last load or action failed; cleared by the next success. */
  failed: boolean;
  /** Loads the state again, for when the first load failed and left the actions disabled. */
  retry: () => void;
  setWatched: (watched: boolean) => Promise<void>;
  setWatchlisted: (watchlisted: boolean) => Promise<void>;
  /** 1–10 sets the rating; 0 clears it. */
  setRating: (rating: number) => Promise<void>;
}

/**
 * The calling Profile's watched, watchlist and rating state for one item, with
 * the actions that change it. The state follows changes made on other signed-in
 * clients. Pass `enabled: false` to hold the load until a menu actually opens.
 */
export function useItemActions(target: ItemTarget, { enabled = true } = {}): ItemActions {
  const key = targetKey(target);
  const epoch = useEngagementEpoch();
  const [state, setState] = useState<ItemStateInfo | null>(null);
  const [optimisticState, applyOptimistic] = useOptimistic(
    state,
    (current: ItemStateInfo | null, patch: Partial<ItemStateInfo>) =>
      current ? { ...current, ...patch } : current,
  );
  const [pending, setPending] = useState(false);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const targetRef = useRef(target);
  targetRef.current = target;
  const keyRef = useRef(key);

  // The epoch and the attempt are dependencies by intent: a change made elsewhere
  // or a retry reloads the state.
  useEffect(() => {
    if (keyRef.current !== key) {
      keyRef.current = key;
      setState(null);
    }
    if (!enabled) return;
    const controller = new AbortController();
    fetchItemState(targetRef.current, controller.signal)
      .then((next) => {
        setState(next);
        setFailed(false);
      })
      .catch(() => {
        if (!controller.signal.aborted) setFailed(true);
      });
    return () => controller.abort();
  }, [key, enabled, epoch, attempt]);

  const run = useCallback(
    (patch: Partial<ItemStateInfo>, action: (target: ItemTarget) => Promise<ItemStateInfo>) => {
      const startedFor = keyRef.current;
      setPending(true);
      return new Promise<void>((resolve) => {
        startTransition(async () => {
          applyOptimistic(patch);
          try {
            const next = await action(targetRef.current);
            if (keyRef.current === startedFor) setState(next);
            setFailed(false);
            notifyEngagementChanged();
          } catch {
            setFailed(true);
          } finally {
            setPending(false);
            resolve();
          }
        });
      });
    },
    [],
  );

  return {
    state: optimisticState,
    pending,
    failed,
    retry: useCallback(() => setAttempt((n) => n + 1), []),
    setWatched: useCallback(
      (watched: boolean) => run({ watched }, (t) => setWatched(t, watched)),
      [run],
    ),
    setWatchlisted: useCallback(
      (watchlisted: boolean) => run({ watchlisted }, (t) => setWatchlisted(t, watchlisted)),
      [run],
    ),
    setRating: useCallback((rating: number) => run({ rating }, (t) => setRating(t, rating)), [run]),
  };
}
