// Operator Part edits (CORE-3137, CORE-3138; ADR-0068 amendment H): combine
// Media into one multi-Part Media, split Parts back out, and reorder Parts.
// A Part is named by its file's content fingerprint (mediaFiles). Each write
// is one pinned, undoable batch (undoBatch).

import { graphql } from "@/lib/api";
import type { BatchResultInfo } from "./types";

const COMBINE_MEDIA_MUTATION =
  "mutation CombineMedia($targetMediaID: String!, $sourceMediaIDs: [String!]!) { combineMedia(targetMediaID: $targetMediaID, sourceMediaIDs: $sourceMediaIDs) { batchID kind affected } }";

/** CombineMedia — append each source's Parts to the target, in the order given. */
export async function combineMedia(
  targetMediaID: string,
  sourceMediaIDs: readonly string[],
): Promise<BatchResultInfo> {
  const data = await graphql<{ combineMedia: BatchResultInfo }>(COMBINE_MEDIA_MUTATION, {
    targetMediaID,
    sourceMediaIDs,
  });
  return data.combineMedia;
}

const SPLIT_MEDIA_MUTATION =
  "mutation SplitMedia($mediaID: String!, $partIDs: [String!]!) { splitMedia(mediaID: $mediaID, partIDs: $partIDs) { batchID kind affected } }";

/** SplitMedia — move the named Parts out into a Media of their own. */
export async function splitMedia(
  mediaID: string,
  partIDs: readonly string[],
): Promise<BatchResultInfo> {
  const data = await graphql<{ splitMedia: BatchResultInfo }>(SPLIT_MEDIA_MUTATION, {
    mediaID,
    partIDs,
  });
  return data.splitMedia;
}

const REORDER_PARTS_MUTATION =
  "mutation ReorderParts($mediaID: String!, $partIDs: [String!]!) { reorderParts(mediaID: $mediaID, partIDs: $partIDs) { batchID kind affected } }";

/** ReorderParts — set the playback order; partIDs names every live Part once. */
export async function reorderParts(
  mediaID: string,
  partIDs: readonly string[],
): Promise<BatchResultInfo> {
  const data = await graphql<{ reorderParts: BatchResultInfo }>(REORDER_PARTS_MUTATION, {
    mediaID,
    partIDs,
  });
  return data.reorderParts;
}
