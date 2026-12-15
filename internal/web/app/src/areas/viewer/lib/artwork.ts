import type { SourceItem } from "@/lib/graphql/types";

// Artwork resolution, ported verbatim in behavior from the vanilla app
// (internal/web/static/app.js artworkSlotURL / artworkBucketURL).
//
// SourceItem.artworkSlots is a map keyed exactly poster/backdrop/thumb (ADR-0033
// artwork slots); the poster slot also rides the legacy item.artwork.poster
// field. Unknown slots are silently ignored. Returns "" when the requested slot
// has no artwork — the caller then leaves the frame's accent fallback gradient
// (never requests a missing image).

export function artworkSlotURL(item: SourceItem, slot: string): string {
  if (item.artworkSlots && typeof item.artworkSlots[slot] === "string") {
    return item.artworkSlots[slot];
  }
  if (slot === "poster" && item.artwork && item.artwork.poster) {
    return item.artwork.poster;
  }
  return "";
}

// Appends the derivative bucket query the server keys cached artwork on
// (ADR-0014 artwork derivative buckets): w320 for cards, w1280 for the hero.
// Inline data:/blob: URIs (e.g. Storybook SVG fixtures or local previews) are
// returned verbatim because appending a query string corrupts SVG XML payloads.
export function artworkBucketURL(url: string, bucket: string): string {
  if (!url) {
    return "";
  }
  if (url.startsWith("data:") || url.startsWith("blob:")) {
    return url;
  }
  return `${url}${url.includes("?") ? "&" : "?"}bucket=${bucket}`;
}

// Builds a `srcset` from derivative buckets so high-DPI screens fetch a sharper
// derivative (the server serves w320, w640, w1280 and original). Each bucket is
// named `w<width>`, which is also its intrinsic width descriptor.
export function artworkSrcSet(url: string, buckets: readonly `w${number}`[]): string {
  if (!url || url.startsWith("data:") || url.startsWith("blob:")) {
    return "";
  }
  return buckets.map((bucket) => `${artworkBucketURL(url, bucket)} ${bucket.slice(1)}w`).join(", ");
}

/**
 * A child container drawn with its parent's poster when it has no artwork of
 * its own (CORE-3083): a season without a poster reads as its series. The
 * order is the item's own poster, its own thumb, then the parent's poster; the
 * placeholder shows only when none exists. Anything but an entity is returned
 * as given.
 */
export function withFallbackPoster(item: SourceItem, parentPoster: string | undefined): SourceItem {
  if (!parentPoster || item.kind !== "entity") return item;
  if (artworkSlotURL(item, "poster") || artworkSlotURL(item, "thumb")) return item;
  return { ...item, artworkSlots: { ...item.artworkSlots, poster: parentPoster } };
}
