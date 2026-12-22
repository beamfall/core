import { useEffect, useState } from "react";
import { getExpectedProfile, getIdentityEpochSignal, graphql } from "@/lib/api";
import { type Entry, local, type Member, peer, useDirectory } from "@/lib/circleDirectory";
import type { SourceItem, SourceItemEngagement } from "@/lib/graphql/types";
import { fetchItemState, fetchSourceItems, reportPlayback } from "@/lib/graphql/viewer";
import { notifyEngagementChanged } from "../actions/engagementSync";
import type { peerParts } from "../player/partTimeline";
import { takeViewerSeek } from "../player/viewerSeek";
import { isUnknownMedia } from "./mediaDetail";

type Choice = { source: string; item: Entry };
type Stream = {
  primaryOnly?: boolean;
  resumableAudio?: boolean;
  stopKey?: string;
  positionSeconds?: number;
  durationSeconds?: number;
};
const pending = new Map<string, Set<Promise<void>>>();
export async function drainHistory(id: string) {
  while (pending.has(id)) await Promise.all(pending.get(id) ?? []);
}

export async function matchingCard(
  choice: Choice,
  members: Member[],
  signal: AbortSignal,
  known?: SourceItem | null,
) {
  const { source, item } = choice;
  const plugin = members.find((m) => m.source === source && m.id === item.libraryID)?.pluginID;
  if (
    !plugin ||
    !item.id ||
    (source !== local && !/^media-sha256-[a-f0-9]{16,64}$/.test(item.id)) ||
    (item.mediaClass !== "video" && item.mediaClass !== "audio")
  )
    return;
  const allowed = members.filter(
    (m) =>
      m.source === local && m.pluginID === plugin && (source !== local || m.id === item.libraryID),
  );
  if (!allowed.length) return;
  await drainHistory(item.id);
  signal.throwIfAborted();
  // Never send a private search term or another server's title to a peer.
  const media =
    known !== undefined
      ? known
      : (
          await graphql<{ media: SourceItem | null }>(
            "query Media($id:String!){media(id:$id){id title libraryID locked mediaClass durationSeconds}}",
            { id: item.id },
            signal,
          ).catch((error) => {
            if (isUnknownMedia(error)) return { media: null };
            throw error;
          })
        ).media;
  if (
    !media ||
    media.locked ||
    media.id !== item.id ||
    media.mediaClass !== item.mediaClass ||
    !allowed.some((m) => m.id === media.libraryID)
  )
    return;
  // Media confirms access by ID, but the source card carries viewer progress.
  // Duplicate titles can span many pages, even within a single library.
  const limit = 100;
  for (let offset = 0; ; offset += limit) {
    signal.throwIfAborted();
    const cards = await fetchSourceItems(
      {
        kind: "all-items",
        libraryID: media.libraryID!,
        query: media.title,
        entityID: "",
        fieldFilters: null,
        offset,
        limit,
      },
      signal,
    );
    const match = cards.find(
      (c) =>
        c.id === item.id &&
        !c.locked &&
        c.libraryID === media.libraryID &&
        c.mediaClass === media.mediaClass,
    );
    if (match || cards.length < limit) return match;
  }
}

// Key by the peer grant as well as the file. A title or edition key is not
// evidence of a shared playback clock.
export function matchKey({ source, item }: Choice) {
  return JSON.stringify([source, item.libraryID, item.mediaClass, item.id]);
}

export type NativeMatch = { card: SourceItem; rating?: number; muted?: boolean };
export async function matchPage(
  choices: Choice[],
  members: Member[],
  signal: AbortSignal,
  ratings: boolean,
) {
  const matches = new Map<string, NativeMatch>();
  const peers = choices.filter(
    (c) => c.source !== local && /^media-sha256-[a-f0-9]{16,64}$/.test(c.item.id),
  );
  // A missing media ID may fail the entire aliased query. Retry just that
  // batch individually so one unavailable row cannot hide a valid match.
  for (let i = 0; i < peers.length; i += 20) {
    signal.throwIfAborted();
    const page = peers.slice(i, i + 20);
    const fields = page.map(
      (_, j) => `m${j}: media(id:$id${j}) {id title libraryID locked mediaClass durationSeconds}`,
    );
    const args = page.map((_, j) => `$id${j}:String!`);
    const data = await graphql<Record<string, SourceItem | null>>(
      `query CircleMatches(${args.join(",")}){${fields.join(" ")}}`,
      Object.fromEntries(page.map((c, j) => [`id${j}`, c.item.id])),
      signal,
    ).catch((error) => {
      if (!isUnknownMedia(error)) throw error;
      return undefined;
    });
    for (let start = 0; start < page.length; start += 4) {
      await Promise.all(
        page.slice(start, start + 4).map(async (c, k) => {
          const media = data?.["m" + (start + k)];
          if (data && !media) return;
          const card = await matchingCard(c, members, signal, media);
          if (!card) return;
          const rating = ratings
            ? (await fetchItemState({ mediaID: card.id }, signal)).rating
            : undefined;
          matches.set(matchKey(c), { card, rating });
        }),
      );
    }
  }
  return matches;
}

export function useMatchingCard(choice: Choice | undefined) {
  const { members, loading } = useDirectory();
  const profile = getExpectedProfile();
  const scope = JSON.stringify([
    profile,
    choice?.source,
    choice?.item.id,
    choice?.item.libraryID,
    choice?.item.mediaClass,
    members,
  ]);
  const [attempt, setAttempt] = useState(0);
  const [result, set] = useState<{ scope: string; card?: SourceItem; failed?: boolean }>();
  useEffect(() => {
    if (!choice || !profile) {
      set(undefined);
      return;
    }
    const controller = new AbortController();
    const epoch = getIdentityEpochSignal();
    const signal = epoch ? AbortSignal.any([controller.signal, epoch]) : controller.signal;
    const settle = (card?: SourceItem, failed = false) => {
      if (!signal.aborted && profile === getExpectedProfile()) set({ scope, card, failed });
    };
    void matchingCard(choice, members, signal).then(
      (card) => settle(card),
      () => settle(undefined, true),
    );
    return () => controller.abort();
  }, [scope, attempt]);
  // Don't offer guest writes until we know whether native actions own this item.
  return {
    card: result?.scope === scope ? result.card : undefined,
    retry:
      result?.scope === scope && result.failed
        ? () => {
            set(undefined);
            setAttempt((n) => n + 1);
          }
        : undefined,
    resolving: !!choice && !!profile && (loading || result?.scope !== scope),
  };
}

// Observe actual playback only. A rejected autoplay or a failed seek must never
// turn a saved resume point into a zero-position report.
export function followPlayback(
  video: HTMLVideoElement,
  choice: Choice,
  stream: Stream,
  card: SourceItem | undefined,
  changed: (engagement: SourceItemEngagement) => void,
  failed: () => void,
  handoff?: SourceItemEngagement,
  viewerHistory?: (progress: SourceItemEngagement) => Promise<void>,
  startAt?: number,
  parts?: ReturnType<typeof peerParts>,
) {
  const profile = getExpectedProfile(),
    epoch = getIdentityEpochSignal();
  const id = choice.item.id;
  const localHistory = card?.id === id && !!profile;
  if (!viewerHistory && !localHistory && !handoff && (!stream.durationSeconds || !stream.stopKey))
    return () => {};
  // Native history wins, including explicit completion or a reset to zero.
  // The fallback is the viewing profile's saved position, never the owner's.
  const history = localHistory ? (card?.engagement ?? handoff) : handoff;
  const resumable =
    choice.item.mediaClass !== "audio" || (stream.resumableAudio ?? !!history?.positionSeconds);
  const resume =
    !resumable || history?.completed
      ? 0
      : (history?.positionSeconds ?? (localHistory || viewerHistory ? 0 : stream.positionSeconds));
  const saved = startAt ?? resume;
  let explicitStart = startAt === 0;
  let presented: number | undefined;
  let active = false,
    finished = false,
    last = 0,
    lastTime = 0;
  const controller = new AbortController();
  const options = { signal: controller.signal };
  const seek = () => {
    if (saved && saved > 0 && saved < video.duration) video.currentTime = saved;
  };
  const report = (paused: boolean, end = false, target?: number, absolute?: number) => {
    // A primary-only fallback cannot establish book-wide progress.
    if (stream.primaryOnly || (end && parts && !parts.isFinalPart())) return;
    const position = absolute ?? (parts ? parts.position(target) : (target ?? video.currentTime));
    if (
      !active ||
      video.error ||
      finished ||
      (video.seeking && target === undefined && absolute === undefined) ||
      epoch?.aborted ||
      profile !== getExpectedProfile()
    )
      return;
    const duration = Math.round(
      parts?.durationSeconds ?? (stream.durationSeconds || video.duration),
    );
    if (
      !Number.isSafeInteger(duration) ||
      duration <= 0 ||
      !Number.isFinite(position) ||
      position < 0 ||
      (position === 0 && target === undefined && !explicitStart)
    )
      return;
    if (position > 0) explicitStart = false;
    const positionSeconds = end ? duration : Math.min(duration, Math.floor(position));
    const now = Date.now();
    if (!paused && !end && now - last < 10000) return;
    last = now;
    lastTime = Math.max(now, lastTime + 1);
    finished = end;
    const event = { positionSeconds, finished: end, eventTimeMS: lastTime, paused };
    if (resumable || end) changed({ positionSeconds, durationSeconds: duration, completed: end });
    if (!viewerHistory && !localHistory && (!stream.durationSeconds || !stream.stopKey)) {
      failed();
      return;
    }
    const request = localHistory
      ? reportPlayback({ ...event, mediaID: id, durationSeconds: duration })
      : viewerHistory
        ? resumable || end
          ? viewerHistory({ positionSeconds, durationSeconds: duration, completed: end })
          : Promise.resolve()
        : fetch(peer(choice.source).prefix + "/progress/" + encodeURIComponent(id), {
            method: "POST",
            keepalive: true,
            signal: AbortSignal.timeout(8000),
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify({ ...event, key: stream.stopKey }),
          }).then((r) => {
            if (!r.ok) throw Error();
          });
    const writes = pending.get(id) ?? new Set<Promise<void>>();
    pending.set(id, writes);
    const done = request
      .then(() => {
        if (localHistory && !epoch?.aborted && paused) notifyEngagementChanged();
      })
      .catch(() => {
        if (!epoch?.aborted) failed();
      })
      .finally(() => {
        writes.delete(done);
        if (!writes.size) pending.delete(id);
      });
    writes.add(done);
  };
  if (parts) parts.seek(saved && saved < parts.durationSeconds ? saved : 0);
  else video.addEventListener("loadedmetadata", seek, { ...options, once: true });
  video.addEventListener(
    "playing",
    () => {
      if (finished) {
        finished = false;
        presented = undefined;
        last = 0;
      }
      active = true;
    },
    options,
  );
  video.addEventListener(
    "timeupdate",
    () => {
      if (active && !video.seeking && !video.paused)
        presented = parts?.position() ?? video.currentTime;
      if (!video.paused) report(false);
    },
    options,
  );
  video.addEventListener(
    "seeked",
    () => {
      // Zero normally means an uninitialized stream. Start over is deliberate.
      if (!video.seeking) explicitStart = takeViewerSeek(video) === 0 && video.currentTime === 0;
    },
    options,
  );
  video.addEventListener(
    "pause",
    () => {
      // A pause can precede seek completion. Preserve the explicit target
      // for close, but only report time already presented on ordinary pause.
      report(true, video.ended, undefined, video.seeking ? presented : undefined);
    },
    options,
  );
  video.addEventListener(
    "ended",
    () => {
      report(true, true);
      if (active && !epoch?.aborted && profile === getExpectedProfile()) parts?.advance();
    },
    options,
  );
  return () => {
    controller.abort();
    const target = takeViewerSeek(video);
    report(
      true,
      video.ended,
      target,
      video.seeking && target === undefined ? presented : undefined,
    );
  };
}
