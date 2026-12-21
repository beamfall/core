import type { SourceItem } from "@/lib/graphql/types";
import { artworkBucketURL, artworkSlotURL } from "../lib/artwork";
import { isSpoilerCandidate } from "../lib/spoilerGuard";

export function channelArtwork(item: SourceItem, posterOnly = false) {
  // Folder listings omit engagement and container data, so avoid stills there.
  const guarded = isSpoilerCandidate(item, item.container?.id);
  const parent = item.container?.artwork;
  const art = guarded ? parent : item.artwork;
  const wide =
    !guarded &&
    !posterOnly &&
    (artworkSlotURL(item, "banner") ||
      artworkSlotURL(item, "backdrop") ||
      artworkSlotURL(item, "thumb"));
  const url = wide || (!guarded && artworkSlotURL(item, "poster")) || parent?.poster;
  const tint = art?.dominantColor;
  return {
    image: url ? artworkBucketURL(url, "w320") : undefined,
    tint: tint && /^#[0-9a-f]{6}$/i.test(tint) ? tint : undefined,
  };
}

const colours = [
  "--iris-500",
  "--green-500",
  "--remote-blue-500",
  "--orange-500",
  "--red-500",
  "--beam-gold-500",
];
export function programmeColour(id: string) {
  let hash = 0;
  for (const letter of id) hash = (Math.imul(hash, 31) + letter.charCodeAt(0)) >>> 0;
  return "var(" + colours[hash % colours.length] + ")";
}
