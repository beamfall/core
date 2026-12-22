import { createContext, type ReactNode, useContext, useEffect, useRef, useState } from "react";
import { getIdentityEpochSignal } from "@/lib/api";
import { local, type Member, useDirectory } from "@/lib/circleDirectory";
import { useViewerIdentity } from "@/lib/session";
import { type Copy, copyAllowed, covered } from "../lib/sourceCatalog";
import type { QueueFeed } from "../lib/sourcePlayback";
import { newStartID, type StartTracks } from "../lib/watchQueue";
import { useAlwaysSkipTracks } from "./alwaysSkip";

import {
  effectiveShuffleMode,
  nextRepeat,
  nextShuffleMode,
  type PlayModes,
  pinNextInShuffleOrder,
  playOrder,
  readPlayModes,
  writePlayModes,
} from "./nowPlaying";

type Track = Copy & {
  slot: string;
  plugin: string;
  picks?: StartTracks;
  seek?: { seconds: number; token: string };
};
type Run = {
  modes: PlayModes;
  // Native snapshots are already in playback order. Keep that order
  // across advances until the listener changes the shuffle mode.
  nativeOrder?: boolean;
  adopted?: boolean;
  more?: QueueFeed;
  tail?: Track[];
  waiting?: boolean;
  failed?: boolean;
  tracks: Track[];
  index: number;
  identity: string;
  epoch?: AbortSignal;
};
function allowedPlugin(copy: Copy, members: Member[]) {
  const plugin = members.find(
    (m) => m.source === copy.source && m.id === copy.item.libraryID,
  )?.pluginID;
  if (
    !plugin ||
    !covered(plugin) ||
    !copyAllowed(copy, members) ||
    !copy.item.id ||
    copy.item.mediaClass !== "audio"
  )
    return;
  return plugin;
}
export function resolveTrack(copy: Copy, members: Member[]): Track | undefined {
  const plugin = allowedPlugin(copy, members);
  return plugin ? { ...copy, plugin, slot: newStartID() } : undefined;
}
function initialModes(track: Track) {
  return { ...readPlayModes(), anchor: track.slot };
}
function ordered(run: Run) {
  const slots = run.tracks.map((track, index) => ({
    id: track.slot,
    index,
    artistKey: track.item.byline?.[0],
  }));
  return run.nativeOrder ? slots : playOrder(slots, run.modes, slots[run.index].id);
}
export type Neighbours = {
  shuffle?: { on: boolean; onToggle: () => void };
  repeat?: { mode: PlayModes["repeat"]; onCycle: () => void };
  onNext?: () => void;
  onPrevious?: () => void;
  nextTitle?: string;
  previousTitle?: string;
};
type NativeRun = {
  copies: Copy[];
  id: string;
  snapshot?: () => { copies: Copy[]; more?: QueueFeed } | undefined;
};
type Queue = Neighbours & {
  current?: Track;
  selection?: number;
  adopted?: boolean;
  native: { current?: NativeRun };
  start: (copies: Copy[], more?: QueueFeed, startAt?: number, picks?: StartTracks) => void;
  retry?: () => void;
  insert: (copy: Copy, next: boolean) => boolean;
  clear: () => void;
};
const Context = createContext<Queue | null>(null);
export function useSourceQueue() {
  return useContext(Context);
}
export function useLocalRun(id: string) {
  const queue = useSourceQueue();
  return queue?.current?.source === local && queue.current.item.id === id ? queue : null;
}
function neighbourIndex(
  run: Run,
  order: ReturnType<typeof ordered>,
  step: number,
  members: Member[],
  skipped: ReadonlySet<string>,
) {
  const cursor = order.findIndex((slot) => slot.index === run.index);
  const wrap = !run.more && run.modes.repeat === "all";
  for (let n = 1; n < order.length; n++) {
    const position = cursor + n * step;
    if (!wrap && (position < 0 || position >= order.length)) return;
    const index = order[(position + order.length) % order.length].index;
    const track = run.tracks[index];
    // A provisional ID only has meaning at the issuing server.
    if (
      (track.source === local || /^media-sha256-[a-f0-9]{16,64}$/.test(track.item.id)) &&
      skipped.has(track.item.id)
    )
      continue;
    if (allowedPlugin(track, members) === track.plugin) return index;
  }
}

export function SourceQueue({ children }: { children: ReactNode }) {
  const identity = useViewerIdentity();
  const { members } = useDirectory();
  const native = useRef<{ current?: NativeRun }>({});
  const [run, set] = useState<Run>();
  const epoch = getIdentityEpochSignal();
  const valid = (track: Track) => allowedPlugin(track, members) === track.plugin;
  const active =
    run &&
    run.identity === identity &&
    run.epoch === epoch &&
    !epoch?.aborted &&
    valid(run.tracks[run.index])
      ? run
      : undefined;
  useEffect(() => {
    if (run && !active) set(undefined);
    const expire = () => set(undefined);
    epoch?.addEventListener("abort", expire);
    return () => epoch?.removeEventListener("abort", expire);
  }, [run, active, epoch]);
  const { skippedIDs } = useAlwaysSkipTracks(active ? identity : null);
  const order = active ? ordered(active) : [];
  const cursor = order.findIndex((slot) => slot.index === active?.index);
  const feed =
    active && !active.failed && (active.waiting || order.length - cursor <= 6)
      ? active.more
      : undefined;
  useEffect(() => {
    if (!feed) return;
    const controller = new AbortController();
    const signal = epoch ? AbortSignal.any([epoch, controller.signal]) : controller.signal;
    void feed(signal)
      .then((page) => {
        if (signal.aborted) return;
        const tracks = page.items.flatMap((c) => resolveTrack(c, members) ?? []);
        set((old) => {
          if (!old || old.more !== feed) return old;
          const items = old.tracks.concat(tracks, page.more ? [] : (old.tail ?? []));
          const updated = { ...old, tracks: items, more: page.more };
          const index = old.waiting
            ? (neighbourIndex(updated, ordered(updated), 1, members, skippedIDs) ?? old.index)
            : old.index;
          return {
            ...old,
            tracks: items,
            index,
            more: page.more,
            tail: page.more ? old.tail : undefined,
            waiting: old.waiting && index === old.index && !!page.more,
            adopted: index === old.index && old.adopted,
          };
        });
      })
      .catch(() => {
        if (!signal.aborted) set((old) => (old?.more === feed ? { ...old, failed: true } : old));
      });
    return () => controller.abort();
  }, [feed, epoch, members, skippedIDs]);
  if (!identity || epoch?.aborted)
    return <Context.Provider value={null}>{children}</Context.Provider>;
  function neighbour(step: number) {
    if (!active) return;
    const index = neighbourIndex(active, order, step, members, skippedIDs);
    if (index === undefined) return;
    return {
      title: active.tracks[index].item.title,
      go: () =>
        set((old) => (old === active ? { ...active, waiting: false, adopted: false, index } : old)),
    };
  }
  const next = neighbour(1),
    previous = neighbour(-1);
  function changeModes(modes: PlayModes) {
    if (!active) return;
    writePlayModes(modes);
    set((old) =>
      old === active
        ? {
            ...old,
            modes,
            nativeOrder:
              old.nativeOrder && effectiveShuffleMode(old.modes) === effectiveShuffleMode(modes),
          }
        : old,
    );
  }
  const value: Queue = {
    shuffle:
      active && (order.length > 1 || active.more)
        ? {
            on: active.modes.shuffle,
            onToggle: () => {
              const shuffleMode = nextShuffleMode(effectiveShuffleMode(active.modes));
              changeModes({
                ...active.modes,
                shuffleMode,
                shuffle: shuffleMode !== "off",
                anchor: active.tracks[active.index].slot,
                seed: Math.floor(Math.random() * 0x7fffffff),
              });
            },
          }
        : undefined,
    repeat: active
      ? {
          mode: active.modes.repeat,
          onCycle: () => changeModes({ ...active.modes, repeat: nextRepeat(active.modes.repeat) }),
        }
      : undefined,
    selection: active?.index,
    native: native.current,
    adopted: active?.adopted,
    current: active?.tracks[active.index],
    clear: () => set(undefined),
    onNext:
      next?.go ??
      (active?.more
        ? () => set((old) => (old === active ? { ...active, waiting: true, failed: false } : old))
        : undefined),
    retry: active?.failed
      ? () => set((old) => (old === active ? { ...active, failed: false } : old))
      : undefined,
    nextTitle: next?.title,
    onPrevious: previous?.go,
    previousTitle: previous?.title,
    start(copies, more, startAt, picks) {
      const tracks = copies.flatMap((c) => resolveTrack(c, members) ?? []);
      if (picks && tracks[0]?.source === local && tracks[0].item.id === picks.mediaID)
        tracks[0].picks = picks;
      if (
        startAt !== undefined &&
        tracks.length === 1 &&
        tracks[0].source !== local &&
        Number.isFinite(startAt) &&
        startAt >= 0
      ) {
        tracks[0].seek = { seconds: startAt, token: newStartID() };
      }
      if (tracks.length > 1 && tracks.some((t) => t.item.playsAlone)) return;
      if (tracks.length && !epoch?.aborted)
        set({ tracks, modes: initialModes(tracks[0]), index: 0, epoch, identity, more });
    },
    insert(copy, next) {
      const track = resolveTrack(copy, members);
      if (
        !track ||
        track.item.playsAlone ||
        active?.tracks[active.index].item.playsAlone ||
        epoch?.aborted
      )
        return false;
      // Adopt the running transport in place. Inserting an item must never
      // reload the current stream or reset its position.
      const running = native.current.current;
      const snapshot = !active ? running?.snapshot?.() : undefined;
      const queue =
        (snapshot?.copies ?? running?.copies)?.flatMap((c) => resolveTrack(c, members) ?? []) ?? [];
      const index = queue.findIndex((t) => t.item.id === running?.id);
      if (!active && running && (index < 0 || queue[index].item.playsAlone)) return false;
      if (next && active && !active.nativeOrder && active.modes.shuffle)
        pinNextInShuffleOrder(active.tracks[active.index].slot, track.slot);
      set((old) => {
        const base = old?.identity === identity && old.epoch === epoch ? old : undefined;
        if (!base && !running)
          return { tracks: [track], modes: initialModes(track), index: 0, identity, epoch };
        if (base?.more && !next) return { ...base, tail: [...(base.tail ?? []), track] };
        const tracks = base?.tracks.slice() ?? queue.slice();
        const at = base?.index ?? index;
        const deferTail = !base && snapshot?.more && !next;
        if (!deferTail) tracks.splice(next ? at + 1 : tracks.length, 0, track);
        return {
          ...base,
          more: base ? base.more : snapshot?.more,
          tail: deferTail ? [track] : base?.tail,
          modes: base?.modes ?? initialModes(tracks[at]),
          identity,
          epoch,
          index: at,
          adopted: base ? base.adopted : true,
          nativeOrder: base ? base.nativeOrder : true,
          tracks,
        };
      });
      return true;
    },
  };
  return <Context.Provider value={value}>{children}</Context.Provider>;
}
