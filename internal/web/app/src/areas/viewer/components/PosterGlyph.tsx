import { Film, ImageIcon, Music, Video } from "lucide-react";
import { libraryIcon } from "../../../lib/libraryIcons";

export const POSTER_FALLBACK_TONES = 6;

/** Deterministic tone bucket (0..5) from an item id or title for missing-art fallbacks. */
export function posterFallbackTone(seed: string): number {
  let hash = 2166136261;
  for (let i = 0; i < seed.length; i += 1) {
    hash ^= seed.charCodeAt(i);
    hash = Math.imul(hash, 16777619);
  }
  return (hash >>> 0) % POSTER_FALLBACK_TONES;
}

/**
 * The placeholder a poster frame draws when an item has no artwork: when a
 * title is given, a title-lockup fallback over a deterministic token-based
 * gradient tinted from the item id (with a subtle media glyph). Without a
 * title, falls back to the decorative media glyph alone. Decorative, so it
 * stays hidden from assistive technology; the card link or page heading carries
 * the accessible name.
 */
export function PosterGlyph({
  mediaClass,
  clip = false,
  icon,
  title,
  itemID,
}: {
  mediaClass?: string;
  clip?: boolean;
  /** A Library icon name (CORE-1200 vocabulary) declared by the item's plugin. */
  icon?: string;
  /** Title shown in the missing-artwork lockup on cards and detail pages. */
  title?: string;
  /** Stable item identifier used to pick the deterministic fallback tint. */
  itemID?: string;
}) {
  const Declared = libraryIcon(icon);
  const kind =
    mediaClass === "audio"
      ? "audio"
      : mediaClass === "image"
        ? "image"
        : clip && mediaClass === "video"
          ? "clip"
          : "film";
  const Glyph =
    Declared && icon
      ? Declared
      : kind === "audio"
        ? Music
        : kind === "image"
          ? ImageIcon
          : kind === "clip"
            ? Video
            : Film;
  const glyphName = Declared && icon ? icon : kind;
  const glyphElement = (
    <Glyph
      aria-hidden
      data-glyph={glyphName}
      strokeWidth={1.5}
      className={title ? "bf-poster-glyph" : "bf-poster-glyph size-[28%]"}
    />
  );

  if (!title) {
    return glyphElement;
  }

  return (
    <div
      className="bf-poster-fallback"
      data-tone={posterFallbackTone(itemID || title)}
      aria-hidden="true"
    >
      {glyphElement}
      <span className="bf-poster-fallback-title" data-title={title} dir="auto" />
    </div>
  );
}
