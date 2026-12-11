// Audiobook and podcast bookmarks (CORE-3703): saved positions with an
// optional note, kept per Profile and per Media item in one client preference
// so every client of the Profile lists and plays the same bookmarks. The key
// and value shapes are published in contracts/listening-playback.

import type { ClientPref } from "@/lib/graphql/types";

export const BOOKMARK_NOTE_MAX = 80;
export const BOOKMARK_MAX_ENTRIES = 50;
// The server's limits on one preference (store.SetClientPref).
const KEY_MAX = 200;
const VALUE_MAX_BYTES = 4096;

export interface Bookmark {
  /** Seconds on the item's own timeline. */
  positionSeconds: number;
  note: string;
  /** Unix ms when it was saved; with the position it names the bookmark. */
  createdAtMS: number;
}

/** The preference key one Media item's bookmarks live under; "" when the id is too long. */
export function bookmarksKey(mediaID: string): string {
  if (!mediaID) return "";
  const key = `playback.bookmarks.media.${encodeURIComponent(mediaID)}`;
  return key.length <= KEY_MAX ? key : "";
}

/** Parses a stored value, dropping malformed entries; the result is ordered by position. */
export function parseBookmarks(raw: string | undefined): Bookmark[] {
  if (!raw) return [];
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return [];
  }
  if (!Array.isArray(parsed)) return [];
  const out: Bookmark[] = [];
  for (const entry of parsed.slice(0, BOOKMARK_MAX_ENTRIES)) {
    if (!Array.isArray(entry)) continue;
    const [position, note, createdAt] = entry;
    if (typeof position !== "number" || !Number.isFinite(position) || position < 0) continue;
    if (typeof createdAt !== "number" || !Number.isFinite(createdAt) || createdAt < 0) continue;
    out.push({
      positionSeconds: position,
      note: typeof note === "string" ? note.slice(0, BOOKMARK_NOTE_MAX) : "",
      createdAtMS: createdAt,
    });
  }
  return sorted(out);
}

/** The bookmarks one Media item has in the Profile's preferences. */
export function bookmarksFor(prefs: readonly ClientPref[], mediaID: string): Bookmark[] {
  const key = bookmarksKey(mediaID);
  return key ? parseBookmarks(prefs.find((pref) => pref.key === key)?.value) : [];
}

/** The stored form: "" when there are none, which clears the key. */
export function encodeBookmarks(bookmarks: readonly Bookmark[]): string {
  if (bookmarks.length === 0) return "";
  return JSON.stringify(
    sorted([...bookmarks]).map((b) => [round(b.positionSeconds), b.note, b.createdAtMS]),
  );
}

/**
 * The list with one more bookmark, or null when it is full: either the entry
 * cap or the server's value size. The note is trimmed and cut to its limit.
 */
export function addBookmark(
  bookmarks: readonly Bookmark[],
  positionSeconds: number,
  note: string,
  nowMS: number,
): Bookmark[] | null {
  if (!Number.isFinite(positionSeconds) || positionSeconds < 0) return null;
  if (bookmarks.length >= BOOKMARK_MAX_ENTRIES) return null;
  const next = sorted([
    ...bookmarks,
    {
      positionSeconds: round(positionSeconds),
      note: [...note.trim()].slice(0, BOOKMARK_NOTE_MAX).join(""),
      createdAtMS: nowMS,
    },
  ]);
  return new TextEncoder().encode(encodeBookmarks(next)).length <= VALUE_MAX_BYTES ? next : null;
}

export function removeBookmark(bookmarks: readonly Bookmark[], target: Bookmark): Bookmark[] {
  return bookmarks.filter(
    (b) => !(b.createdAtMS === target.createdAtMS && b.positionSeconds === target.positionSeconds),
  );
}

function round(seconds: number): number {
  return Math.round(seconds * 10) / 10;
}

function sorted(list: Bookmark[]): Bookmark[] {
  return list.sort(
    (a, b) => a.positionSeconds - b.positionSeconds || a.createdAtMS - b.createdAtMS,
  );
}
