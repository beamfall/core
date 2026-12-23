import { getIdentityEpochSignal } from "@/lib/api";
import { local } from "@/lib/circleDirectory";
import type { SourceItem } from "@/lib/graphql/types";
import { fetchLibraryItems, type LibraryItemsRequest } from "./libraryBrowse";
import type { Copy } from "./sourceCatalog";
import type { QueueFeed } from "./sourcePlayback";

// The client-owned play queue behind Play all / Shuffle (CORE-1190). The queue
// is the library query that produced it plus the items read so far; later
// pages load as playback approaches them. It holds only items the profile can
// play: one a locked certification ceiling blocks stays on the page but is
// left out here, because the server will not issue it as a next item. playback.ts asks for the item after the
// one being played and passes it to the server as nextMediaID, so the player's
// existing Up Next advance walks the queue. It is held in memory and belongs
// to the identity epoch that built it: a profile switch, relock or sign-out
// starts a new epoch, and the next identity never inherits the queue.

const QUEUE_PAGE = 200;
const MAX_STEPS_BACK = 8;

interface PlayQueue {
  request: Omit<LibraryItemsRequest, "limit" | "offset">;
  epoch: AbortSignal | undefined;
  ids: string[];
  idSet: Set<string>;
  /** The titles the listing gave, by ID: the player's heading for each item. */
  titles: Map<string, string>;
  /** Media classes reported by the listing, by ID when known. */
  classes: Map<string, string>;
  /** Index of the item last handed to the player. */
  cursor: number;
  /** Size of the set, and how far into it the server was read, at the last page. */
  total: number;
  fetched: number;
  done: boolean;
}

let current: PlayQueue | null = null;

function playable(item: SourceItem): boolean {
  return item.kind === "media" && !item.locked;
}

function activeQueue(): PlayQueue | null {
  if (current && current.epoch !== getIdentityEpochSignal()) current = null;
  return current;
}

/** The item a new queue opens on; the title is the player's heading for it. */
export interface PlayQueueStart {
  id: string;
  title: string;
}

/**
 * Starts a queue over one library query and resolves its first Media (null
 * when the filtered set is empty). A caller that goes away while the set is
 * being read aborts leaving: nothing starts and no queue is left behind.
 */
export async function startPlayQueue(
  request: PlayQueue["request"],
  leaving?: AbortSignal,
): Promise<PlayQueueStart | null> {
  current = null;
  const epoch = getIdentityEpochSignal();
  const queue: PlayQueue = {
    request,
    epoch,
    ids: [],
    idSet: new Set(),
    titles: new Map(),
    classes: new Map(),
    cursor: 0,
    total: 0,
    fetched: 0,
    done: false,
  };
  // Reads on until a page holds something playable, so a set that opens on
  // locked items still starts at its first playable one.
  await loadMore(queue);
  // Playing a last-watched set reorders it, one progress write at a time and
  // on no schedule the queue can see, so no later read could tell which items
  // it had yet to queue. That order is read whole here, before anything
  // plays, and the queue walks the set as it stood: one read per
  // QUEUE_PAGE items, paid once at Play all.
  const reorders = !request.shuffleSeed && request.state.sort === "last-watched";
  const live = () => epoch === getIdentityEpochSignal() && !leaving?.aborted;
  while (reorders && !queue.done && live()) await loadMore(queue);
  const first = queue.ids[0];
  if (first === undefined || !live()) return null;
  current = queue;
  return { id: first, title: queue.titles.get(first) ?? "" };
}

/**
 * Appends the next unseen IDs. Playing the queue can shrink the set it walks:
 * a watch filter drops each finished item, so the items not yet queued sit at
 * a lower offset than the count already read. A read that finds the set
 * smaller steps back by the difference, again for each retry that finds it
 * smaller still, then scans forward past IDs it already holds, so nothing is
 * skipped and nothing repeats.
 */
async function loadMore(queue: PlayQueue, signal?: AbortSignal): Promise<void> {
  let offset = queue.fetched;
  // Progress writes land independently of these reads, so the set can shrink
  // again between a read and its retry: step back every time it does. The
  // bound only stops a set that keeps changing from holding the player.
  let stepsBack = MAX_STEPS_BACK;
  for (;;) {
    const request = { ...queue.request, limit: QUEUE_PAGE, offset };
    const page = await (signal ? fetchLibraryItems(request, signal) : fetchLibraryItems(request));
    signal?.throwIfAborted();
    const shrunk = queue.total - page.total;
    queue.total = page.total;
    if (stepsBack > 0 && shrunk > 0 && offset > 0) {
      stepsBack--;
      offset = Math.max(0, offset - shrunk);
      continue;
    }
    queue.fetched = offset + page.items.length;
    const more = page.items.filter((item) => playable(item) && !queue.idSet.has(item.id));
    for (const item of more) {
      queue.idSet.add(item.id);
      queue.ids.push(item.id);
      queue.titles.set(item.id, item.title || "");
      if (item.mediaClass) queue.classes.set(item.id, item.mediaClass);
    }
    queue.done = !page.items.length || queue.fetched >= page.total;
    if (more.length || queue.done) return;
    offset = queue.fetched;
  }
}

/** Whether the active Play all queue contains `mediaID` (CORE-2845). */
export function playQueueHolds(mediaID: string): boolean {
  const queue = activeQueue();
  return !!mediaID && !!queue && queue.idSet.has(mediaID);
}

/** The listed mediaClass of `mediaID` in the active Play all queue, when known (CORE-2845). */
export function playQueueMediaClass(mediaID: string): string | undefined {
  const queue = activeQueue();
  return mediaID && queue ? queue.classes.get(mediaID) : undefined;
}

/**
 * Drains every remaining page of the active Play all queue so converting to
 * the server Play Queue includes items beyond the first 200-item page,
 * including track 201+ (CORE-2845). Returns null when the queue is inactive
 * or aborted before finishing.
 */
export async function readAllPlayQueueItems(
  signal?: AbortSignal,
): Promise<{ id: string; title: string; mediaClass?: string }[] | null> {
  const queue = activeQueue();
  if (!queue) return null;
  while (!queue.done) {
    if (signal?.aborted || activeQueue() !== queue) return null;
    await loadMore(queue);
  }
  if (signal?.aborted || activeQueue() !== queue) return null;
  return queue.ids.map((id) => {
    const mediaClass = queue.classes.get(id);
    return {
      id,
      title: queue.titles.get(id) ?? "",
      ...(mediaClass ? { mediaClass } : {}),
    };
  });
}

/**
 * An opaque handle on the queue active right now. A playback request takes it
 * before its first await and hands it back to {@link nextInPlayQueue}.
 */
export function playQueueHandle(): unknown {
  return activeQueue();
}

/** The listed title of an item the active queue holds, or "". */
export function playQueueTitle(mediaID: string): string {
  return activeQueue()?.titles.get(mediaID) ?? "";
}

/**
 * Ends the queue the handle names, if it is still the active one: playback
 * that another queue drives has left it. A newer queue is left alone.
 */
export function leavePlayQueue(issuedFor: unknown): void {
  if (issuedFor && activeQueue() === issuedFor) current = null;
}

/**
 * Where mediaID sits in the queue, or -1: the item last handed to the player,
 * the one after it (moving on) or the one before it (stepping back).
 */
function positionOf(queue: PlayQueue, mediaID: string): number {
  for (const index of [queue.cursor, queue.cursor + 1, queue.cursor - 1]) {
    if (index >= 0 && queue.ids[index] === mediaID) return index;
  }
  return -1;
}

/**
 * The queue item before mediaID, or null when no active queue holds mediaID
 * at its current or next place or it is the queue's first item. Playing it
 * keeps the queue: its next item is then the one stepped back from.
 */
export function previousInPlayQueue(mediaID: string): PlayQueueStart | null {
  const queue = activeQueue();
  if (!queue) return null;
  const index = positionOf(queue, mediaID);
  const previous = index > 0 ? queue.ids[index - 1] : undefined;
  if (previous === undefined) return null;
  return { id: previous, title: queue.titles.get(previous) ?? "" };
}

/**
 * The queue item that follows mediaID, or "" when the queue is finished or
 * mediaID is not its current, next or previous item. Playback started elsewhere ends
 * the queue, so a later visit to one of its items does not resume it.
 * issuedFor is the handle taken when the playback request began: a request
 * older than the active queue says nothing about it and leaves it alone.
 */
export async function nextInPlayQueue(
  mediaID: string,
  issuedFor: unknown = activeQueue(),
): Promise<string> {
  const queue = activeQueue();
  if (!queue || issuedFor !== queue) return "";
  const index = positionOf(queue, mediaID);
  if (index < 0) {
    // Playback started elsewhere: the viewer left the queue, so it ends here.
    current = null;
    return "";
  }
  if (index + 1 >= queue.ids.length && !queue.done) {
    try {
      await loadMore(queue);
    } catch {
      return "";
    }
    if (activeQueue() !== queue) return "";
  }
  queue.cursor = index;
  return queue.ids[index + 1] ?? "";
}

// Detach native Play All from the route on adoption. Each continuation
// copies its cursor so aborting a read can never consume a page.
export function snapshotAudioQueue(id: string) {
  const active = activeQueue();
  if (!active?.idSet.has(id)) return;
  const clone = (q: PlayQueue): PlayQueue => ({
    ...q,
    ids: q.ids.slice(),
    idSet: new Set(q.idSet),
    titles: new Map(q.titles),
    classes: new Map(q.classes),
  });
  const copies = (q: PlayQueue, at: number): Copy[] =>
    q.ids
      .slice(at)
      .filter((key) => !q.classes.has(key) || q.classes.get(key) === "audio")
      .map((key) => ({
        source: local,
        libraryTitle: "",
        item: {
          id: key,
          title: q.titles.get(key) ?? "",
          libraryID: q.request.libraryID,
          mediaClass: "audio",
        },
      }));
  function continuation(q: PlayQueue): QueueFeed | undefined {
    if (q.done) return;
    return async (signal) => {
      signal.throwIfAborted();
      if (q.epoch !== getIdentityEpochSignal()) return { items: [] };
      const batch = clone(q);
      await loadMore(batch, signal);
      if (q.epoch !== getIdentityEpochSignal()) return { items: [] };
      return { items: copies(batch, q.ids.length), more: continuation(batch) };
    };
  }
  const snapshot = clone(active);
  return { copies: copies(snapshot, 0), more: continuation(snapshot) };
}
