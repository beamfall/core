import { createContext, type ReactNode, useContext, useEffect, useRef, useState } from "react";
import { getIdentityEpochSignal } from "@/lib/api";
import { local, type Member, useDirectory } from "@/lib/circleDirectory";
import { useViewerIdentity } from "@/lib/session";
import { type Copy, copyAllowed, covered } from "../lib/sourceCatalog";
import type { QueueFeed } from "../lib/sourcePlayback";

import { newStartID, type StartTracks } from "../lib/watchQueue";

type Track = Copy & {
  plugin: string;
  picks?: StartTracks;
  seek?: { seconds: number; token: string };
};
type Run = {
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
export function resolveTrack(copy: Copy, members: Member[]): Track | undefined {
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
  return { ...copy, plugin };
}
export type Neighbours = {
  onNext?: () => void;
  onPrevious?: () => void;
  nextTitle?: string;
  previousTitle?: string;
};
type Queue = Neighbours & {
  current?: Track;
  selection?: number;
  adopted?: boolean;
  native: { current?: { copies: Copy[]; id: string } };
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
export function SourceQueue({ children }: { children: ReactNode }) {
  const identity = useViewerIdentity();
  const { members } = useDirectory();
  const native = useRef<{ current?: { copies: Copy[]; id: string } }>({});
  const [run, set] = useState<Run>();
  const epoch = getIdentityEpochSignal();
  const valid = (track: Track) => resolveTrack(track, members)?.plugin === track.plugin;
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
  const feed =
    active && !active.failed && active.tracks.length - active.index <= 6 ? active.more : undefined;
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
          const index = old.waiting && items.length > old.index + 1 ? old.index + 1 : old.index;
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
  }, [feed, epoch, members]);
  if (!identity || epoch?.aborted)
    return <Context.Provider value={null}>{children}</Context.Provider>;
  function neighbour(step: number) {
    if (!active) return;
    for (let i = active.index + step; i >= 0 && i < active.tracks.length; i += step) {
      const track = active.tracks[i];
      if (valid(track))
        return {
          title: track.item.title,
          go: () =>
            set((old) =>
              old === active ? { ...active, waiting: false, adopted: false, index: i } : old,
            ),
        };
    }
  }
  const next = neighbour(1),
    previous = neighbour(-1);
  const value: Queue = {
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
      if (tracks.length && !epoch?.aborted) set({ tracks, index: 0, epoch, identity, more });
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
      const queue = running?.copies.flatMap((c) => resolveTrack(c, members) ?? []) ?? [];
      const index = queue.findIndex((t) => t.item.id === running?.id);
      if (!active && running && (index < 0 || queue[index].item.playsAlone)) return false;
      set((old) => {
        const base = old?.identity === identity && old.epoch === epoch ? old : undefined;
        if (!base && !running) return { tracks: [track], index: 0, identity, epoch };
        if (base?.more && !next) return { ...base, tail: [...(base.tail ?? []), track] };
        const tracks = base?.tracks.slice() ?? queue.slice();
        const at = base?.index ?? index;
        tracks.splice(next ? at + 1 : tracks.length, 0, track);
        return { ...base, identity, epoch, index: at, adopted: base ? base.adopted : true, tracks };
      });
      return true;
    },
  };
  return <Context.Provider value={value}>{children}</Context.Provider>;
}
