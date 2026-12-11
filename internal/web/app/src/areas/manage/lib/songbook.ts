// CORE-3136 — the karaoke Songbook editor's pure logic: filename patterns,
// artist/title swap, Disc order, missing-sidecar flag and the batch-edit items
// a set of edited rows turns into.

/** The song fields the Songbook edits, in table order. Names are the plugin's own. */
export const SONG_FIELDS = ["brand", "disc-id", "track", "artist", "title", "language"] as const;
export type SongField = (typeof SONG_FIELDS)[number];

export interface SongRow {
  id: string;
  /** The file name without its folder or extension; what a pattern reads. */
  basename: string;
  /** The plugin's Format field: "cdg", "lrc", "video", "ultrastar" or "backing". */
  format: string;
  values: Record<SongField, string>;
}

export const FILENAME_PRESETS = [
  "{brand}{disc}-{track} - {artist} - {title}",
  "{brand}{disc}-{track} - {title} - {artist}",
  "{brand} {disc} - {track} - {artist} - {title}",
  "{artist} - {title}",
  "{track} - {artist} - {title}",
] as const;

const TOKENS: Record<string, string> = {
  brand: "[A-Za-z]+",
  disc: "\\d+",
  track: "\\d+",
  artist: ".+?",
  title: ".+?",
};

/** What a pattern read from one file name. `discID` joins brand and disc as the label prints it. */
export type PatternMatch = Partial<Record<SongField, string>>;

/** Compiles a `{token}` pattern, or null when it names no token or an unknown one. */
export function compilePattern(pattern: string): RegExp | null {
  const parts = pattern.split(/(\{[a-z]+\})/);
  let source = "";
  const seen = new Set<string>();
  for (const part of parts) {
    const token = /^\{([a-z]+)\}$/.exec(part)?.[1];
    if (token === undefined) {
      source += part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      continue;
    }
    if (!(token in TOKENS) || seen.has(token)) return null;
    seen.add(token);
    source += `(?<${token}>${TOKENS[token]})`;
  }
  return seen.size === 0 ? null : new RegExp(`^${source}$`);
}

/** Reads one file name through a compiled pattern; null when it does not fit. */
export function matchPattern(regex: RegExp, basename: string): PatternMatch | null {
  const groups = regex.exec(basename.trim())?.groups;
  if (!groups) return null;
  const out: PatternMatch = {};
  if (groups.brand !== undefined) out.brand = groups.brand.toUpperCase();
  if (groups.disc !== undefined)
    out["disc-id"] = `${out.brand ?? groups.brand ?? ""}${groups.disc}`;
  if (groups.track !== undefined) out.track = groups.track.padStart(2, "0");
  if (groups.artist !== undefined) out.artist = groups.artist.trim();
  if (groups.title !== undefined) out.title = groups.title.trim();
  return out;
}

/** Swaps artist and title: the fix for a reversed file name. */
export function swapArtistTitle(values: Record<SongField, string>): Record<SongField, string> {
  return { ...values, artist: values.title, title: values.artist };
}

/**
 * Whether a row lacks its .cdg sidecar. A CD+G song is the "cdg" Format; video
 * and UltraStar songs carry their own graphics and are never flagged.
 */
export function missingCdg(format: string): boolean {
  return format !== "cdg" && format !== "video" && format !== "ultrastar";
}

export type SongSort = "disc" | SongField;

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

/** Orders rows by a column, or by Disc order (brand, disc ID, then track) like the plugin's sort. */
export function sortRows<T extends { values: Record<SongField, string> }>(
  rows: readonly T[],
  sort: SongSort,
): T[] {
  const keys: SongField[] = sort === "disc" ? ["brand", "disc-id", "track", "title"] : [sort];
  return [...rows].sort((a, b) => {
    for (const key of keys) {
      const order = collator.compare(a.values[key], b.values[key]);
      if (order !== 0) return order;
    }
    return 0;
  });
}

export interface BatchItem {
  mediaID: string;
  field: string;
  value: string;
}

/** The plugin Media field a Songbook column writes: title is built in, the rest are `media.`-less names. */
export function batchItems(
  rows: readonly SongRow[],
  drafts: Readonly<Record<string, Partial<Record<SongField, string>>>>,
): BatchItem[] {
  const items: BatchItem[] = [];
  for (const row of rows) {
    const draft = drafts[row.id];
    if (!draft) continue;
    for (const field of SONG_FIELDS) {
      const value = draft[field];
      if (value !== undefined && value !== row.values[field]) {
        items.push({ mediaID: row.id, field, value });
      }
    }
  }
  return items;
}
