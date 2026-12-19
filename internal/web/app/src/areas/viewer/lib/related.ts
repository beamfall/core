import { fetchRelatedMedia, fetchSourceItems } from "@/lib/graphql";
import type { MediaCredit, SourceItem } from "@/lib/graphql/types";

// The closing rows of a Media detail page (CORE-2444) and credit-based related
// audio discovery inside the web Play Queue (CORE-4702). The server ranks the
// Related row (relatedMedia) and bounds both reads, so Muted Media stay out.

/** The longest More with or Related row. */
export const RELATED_LIMIT = 20;

/** The person "More with" names: the first person credit in the server's order. */
export function moreWithLead(
  credits: readonly MediaCredit[] | null | undefined,
): MediaCredit | null {
  return credits?.find((credit) => credit.archetype === "person" && credit.entityID) ?? null;
}

/**
 * True when a discovered item is eligible to append to the audio Play Queue
 * (CORE-4702): unlocked audio Media that does not play alone and is not the
 * currently playing item.
 */
export function isEligibleRelatedAudio(item: SourceItem, currentID: string): boolean {
  return (
    Boolean(item.id) &&
    item.id !== currentID &&
    item.kind === "media" &&
    item.mediaClass === "audio" &&
    !item.locked &&
    !item.playsAlone
  );
}

/**
 * Filters and deduplicates credit-based discovery groups into eligible audio
 * items, preserving priority order (CORE-4702).
 */
export function filterEligibleRelatedAudio(
  groups: readonly (readonly SourceItem[])[],
  currentID: string,
  limit = RELATED_LIMIT,
): SourceItem[] {
  const seen = new Set<string>();
  const eligible: SourceItem[] = [];
  for (const group of groups) {
    for (const item of group) {
      if (!isEligibleRelatedAudio(item, currentID) || seen.has(item.id)) continue;
      seen.add(item.id);
      eligible.push(item);
      if (eligible.length >= limit) return eligible;
    }
  }
  return eligible;
}

/**
 * Discovers credit-based related audio for `currentID` without mutating the
 * queue (CORE-4702): reads `relatedMedia` and, when the current item has a
 * lead person credit, `entity-media`, then filters to eligible audio.
 */
export async function fetchRelatedAudioForItem(
  currentID: string,
  credits: readonly MediaCredit[] | null | undefined,
  signal?: AbortSignal,
  limit = RELATED_LIMIT,
): Promise<SourceItem[]> {
  if (!currentID) return [];
  const lead = moreWithLead(credits);
  const requests: Promise<SourceItem[]>[] = [fetchRelatedMedia(currentID, limit, signal)];
  if (lead?.entityID) {
    requests.push(
      fetchSourceItems(
        {
          kind: "entity-media",
          entityKind: "",
          libraryID: "",
          entityID: lead.entityID,
          excludeEditionGroupOf: currentID,
          fieldFilters: null,
          entityFilter: null,
          limit,
          offset: 0,
        },
        signal,
      ),
    );
  }
  const results = await Promise.allSettled(requests);
  signal?.throwIfAborted();
  const fulfilled: SourceItem[][] = [];
  let firstError: unknown;
  for (const result of results) {
    if (result.status === "fulfilled") {
      fulfilled.push(result.value);
    } else if (firstError === undefined) {
      firstError = result.reason;
    }
  }
  if (fulfilled.length === 0 && firstError !== undefined) {
    throw firstError;
  }
  return filterEligibleRelatedAudio(fulfilled, currentID, limit);
}
