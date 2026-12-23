import type { Member } from "@/lib/circleDirectory";
import { fetchMutes, fetchSourceItems } from "@/lib/graphql/viewer";
import { matchKey, matchPage, type NativeMatch } from "./circleHistory";

type Copies = Parameters<typeof matchPage>[0];

/** Every item ID in one of the profile's own feeds, such as its favorites. */
export async function feedIDs(kind: string, libraryID: string, signal: AbortSignal, value = "") {
  const ids = new Set<string>();
  const limit = 200;
  for (let offset = 0; ; offset += limit) {
    signal.throwIfAborted();
    const page = await fetchSourceItems(
      { kind, libraryID, value, entityID: "", fieldFilters: null, offset, limit },
      signal,
    );
    for (const item of page) if (!item.locked && item.libraryID === libraryID) ids.add(item.id);
    if (page.length < limit) return ids;
  }
}

type Mutes = Awaited<ReturnType<typeof fetchMutes>>;
const mediaMutes = (mutes: Mutes) =>
  new Set(mutes.filter((m) => m.kind === "media").map((m) => m.targetID));

async function markMuted(matches: Map<string, NativeMatch>, mutes: Mutes, signal: AbortSignal) {
  const media = mediaMutes(mutes);
  const muted = Array.from(matches.values()).filter(({ card }) => media.has(card.id) || card.muted);
  for (const match of muted) match.muted = true;
  // Favorites and started items outrank a broad mute, not a direct one. The
  // card doesn't say which kind reached it, so the server decides: it leaves
  // out of these feeds whatever a mute still hides.
  if (!mutes.some((m) => m.kind !== "media" && m.includeDescendants)) return;
  const unsure = muted.filter(({ card }) => !media.has(card.id));
  for (const libraryID of new Set(unsure.map(({ card }) => card.libraryID ?? ""))) {
    const [favorites, started] = await Promise.all([
      feedIDs("favorites", libraryID, signal),
      feedIDs("resume-progress", libraryID, signal, "in-progress"),
    ]);
    for (const match of unsure)
      if (match.card.libraryID === libraryID)
        match.muted = !favorites.has(match.card.id) && !started.has(match.card.id);
  }
}

/** This server's own cards for linked copies, each marked when the profile hides it. */
export async function nativeMatches(
  copies: Copies,
  members: Member[],
  signal: AbortSignal,
  ratings: boolean,
) {
  const matches = await matchPage(copies, members, signal, ratings);
  if (matches.size) await markMuted(matches, await fetchMutes(signal), signal);
  return matches;
}

/** The linked copies the profile hides here. Most profiles hide nothing, so this asks that first. */
export async function mutedCopies<T extends Copies[number]>(
  copies: T[],
  members: Member[],
  signal: AbortSignal,
) {
  if (!copies.length) return new Set<T>();
  const mutes = await fetchMutes(signal);
  const media = mediaMutes(mutes);
  const suspects = mutes.some((m) => m.kind !== "media")
    ? copies
    : copies.filter((copy) => media.has(copy.item.id));
  const matches = await matchPage(suspects, members, signal, false);
  await markMuted(matches, mutes, signal);
  return new Set(copies.filter((copy) => matches.get(matchKey(copy))?.muted));
}
