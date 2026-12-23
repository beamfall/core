import { local, peers } from "@/lib/circleDirectory";
import type { SourceItemEngagement } from "@/lib/graphql/types";
import type { Copy } from "./sourceCatalog";

export type Personal = {
  watched?: boolean;
  rating?: number;
  watchlisted?: boolean;
  favorite?: boolean;
  hidden?: boolean;
  lists?: string[];
  engagement?: SourceItemEngagement;
};
// A newly indexed native copy has no history of its own. Keep the
// viewer's earlier guest choices available without writing on discovery.
export function matchedPersonal(
  guest: Personal = {},
  native: { engagement?: SourceItemEngagement; rating?: number },
): Personal {
  return {
    ...guest,
    engagement: native.engagement ?? guest.engagement,
    watched: native.engagement ? native.engagement.completed : guest.watched,
    rating: native.rating || guest.rating,
  };
}

export function viewerCopy<T extends Copy>(copy: T, value: Personal): T {
  if (copy.source === local) return copy;
  if (!value.engagement && value.watched === undefined)
    return copy.item.engagement ? { ...copy, item: { ...copy.item, engagement: undefined } } : copy;
  const engagement = {
    ...value.engagement,
    completed: value.watched ?? value.engagement?.completed,
  };
  return { ...copy, item: { ...copy.item, engagement } };
}

export function personalKey(plugin: string, copy: Copy) {
  const { id, mediaClass, libraryID } = copy.item;
  const server =
    copy.source === local
      ? "local"
      : (peers.find((p) => p.name === copy.source)?.serverID ?? copy.source);
  const key = /^media-sha256-[a-f0-9]{16,64}$/.test(id) ? [id] : [server, libraryID, id];
  return JSON.stringify([plugin, mediaClass, ...key]);
}
async function digest(key: string) {
  const value = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(key));
  return Array.from(new Uint8Array(value), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

// One cache per authenticated viewer epoch. Only look up keys for rows the
// viewer has received. Each patch is serialized behind that row's last write.
export function personalState(profile: string, revealed: boolean, epoch?: AbortSignal) {
  const records = new Map<string, Personal>();
  const pending = new Map<string, Promise<void>>();
  const unsaved = new Map<string, Personal>();
  const failed = new Set<string>();
  const listeners = new Set<() => void>();
  let version = 0;
  let lists: string[] | undefined;
  let listQueue = Promise.resolve();
  function publish() {
    version++;
    for (const notify of listeners) notify();
  }
  epoch?.addEventListener(
    "abort",
    () => {
      records.clear();
      lists = undefined;
      pending.clear();
      failed.clear();
      unsaved.clear();
      publish();
    },
    { once: true },
  );
  // List edits on different rows share a single profile index. Apply their
  // snapshots in server order even when requests would otherwise race.
  function request(body: object, includeLists = false) {
    if (!includeLists) return send(body, false);
    const result = listQueue.then(() => send(body, true));
    listQueue = result.then(
      () => {},
      () => {},
    );
    return result;
  }
  async function send(body: object, includeLists: boolean) {
    epoch?.throwIfAborted();
    const timeout = AbortSignal.timeout(8000);
    const prefix = peers[0]?.prefix;
    if (!prefix || !/^\/[a-zA-Z0-9_-]+$/.test(prefix)) throw Error("Profile storage unavailable");
    const response = await fetch(prefix + "/personal", {
      method: "POST",
      cache: "no-store",
      redirect: "error",
      keepalive: true,
      headers: { "Content-Type": "application/json", "X-Beamfall-Csrf": "1" },
      body: JSON.stringify({ profile, revealed, ...body, includeLists }),
      signal: epoch ? AbortSignal.any([epoch, timeout]) : timeout,
    });
    if (!response.ok) throw Error("Profile storage unavailable");
    const value = await response.json();
    epoch?.throwIfAborted();
    // Older bridges return only the requested records.
    if (includeLists && Array.isArray(value?.lists) && Object.hasOwn(value, "value")) {
      lists = value.lists;
      return value.value;
    }
    return value;
  }
  function track(keys: string[], work: Promise<void>) {
    const task = work
      .catch((error) => {
        if (!epoch?.aborted) for (const key of keys) failed.add(key);
        throw error;
      })
      .finally(() => {
        for (const key of keys) if (pending.get(key) === task) pending.delete(key);
        publish();
      });
    for (const key of keys) {
      pending.set(key, task);
      failed.delete(key);
    }
    publish();
    return task;
  }
  async function load(keys: string[]) {
    const unique = [...new Set(keys)];
    const waits = unique.flatMap((key) => pending.get(key) ?? []);
    const missing = unique.filter((key) => !records.has(key) && !pending.has(key));
    for (let at = 0; at < missing.length; at += 256) {
      const part = missing.slice(at, at + 256);
      waits.push(
        track(
          part,
          Promise.all(part.map(digest))
            .then((keys) => request({ keys }, at === 0 && lists === undefined))
            .then((values) => {
              if (!Array.isArray(values) || values.length !== part.length)
                throw Error("Invalid personal state");
              part.forEach((key, i) => records.set(key, values[i]));
            }),
        ),
      );
    }
    await Promise.all(waits);
  }
  function save(key: string, patch: Personal) {
    const before = pending.get(key) ?? Promise.resolve();
    return track(
      [key],
      before
        .catch(() => {})
        .then(async () => {
          const changes = { ...unsaved.get(key), ...patch };
          // A manual played/unplayed action supersedes any previous resume
          // point. A playback report already carries its own precise position.
          if (patch.watched !== undefined && !patch.engagement) {
            const durationSeconds =
              changes.engagement?.durationSeconds ?? records.get(key)?.engagement?.durationSeconds;
            if (durationSeconds)
              changes.engagement = {
                durationSeconds,
                positionSeconds: patch.watched ? durationSeconds : 0,
                completed: patch.watched,
              };
          }
          if (!Object.keys(changes).length) return;
          epoch?.throwIfAborted();
          unsaved.set(key, changes);
          const value = await request(
            { key: await digest(key), patch: changes },
            changes.lists !== undefined,
          );
          if (!value || typeof value !== "object" || Array.isArray(value))
            throw Error("Invalid personal state");
          unsaved.delete(key);
          records.set(key, value);
        }),
    );
  }
  return {
    load,
    save,
    retry: (key: string) => (unsaved.has(key) ? save(key, {}) : load([key])),
    get lists(): string[] {
      return lists ?? [...new Set(Array.from(records.values()).flatMap((r) => r.lists ?? []))];
    },
    records,
    pending,
    failed,
    version: () => version,
    subscribe: (fn: () => void) => {
      listeners.add(fn);
      return () => {
        listeners.delete(fn);
      };
    },
  };
}
