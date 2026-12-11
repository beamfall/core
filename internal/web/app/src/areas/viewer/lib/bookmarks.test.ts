import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import {
  addBookmark,
  BOOKMARK_MAX_ENTRIES,
  BOOKMARK_NOTE_MAX,
  bookmarksFor,
  bookmarksKey,
  encodeBookmarks,
  parseBookmarks,
  removeBookmark,
} from "./bookmarks";

const { bookmarks, speed } = JSON.parse(
  readFileSync(
    resolve(__dirname, "../../../../../../../contracts/listening-playback/v1/fixtures.json"),
    "utf8",
  ),
) as {
  bookmarks: {
    keyPrefix: string;
    noteMaxCharacters: number;
    maxEntries: number;
    cases: { mediaID: string; key: string; value: string; want: unknown[] }[];
  };
  speed: unknown;
};

describe("published bookmark contract", () => {
  it("matches the client limits and key prefix", () => {
    expect(speed).toBeDefined();
    expect(bookmarks.noteMaxCharacters).toBe(BOOKMARK_NOTE_MAX);
    expect(bookmarks.maxEntries).toBe(BOOKMARK_MAX_ENTRIES);
  });
  it.each(bookmarks.cases)("reads $mediaID as published", ({ mediaID, key, value, want }) => {
    expect(bookmarksKey(mediaID)).toBe(key);
    expect(bookmarksFor([{ key, value } as never], mediaID)).toEqual(want);
    expect(parseBookmarks(value)).toEqual(want);
  });
});

describe("bookmark list", () => {
  it("creates, lists in position order, and deletes", () => {
    let list = addBookmark([], 300, "  later  ", 2);
    list = addBookmark(list ?? [], 20.04, "", 1);
    expect(list).toEqual([
      { positionSeconds: 20, note: "", createdAtMS: 1 },
      { positionSeconds: 300, note: "later", createdAtMS: 2 },
    ]);
    const stored = encodeBookmarks(list ?? []);
    expect(parseBookmarks(stored)).toEqual(list);
    const rest = removeBookmark(list ?? [], (list ?? [])[0]);
    expect(rest).toEqual([{ positionSeconds: 300, note: "later", createdAtMS: 2 }]);
    expect(encodeBookmarks(removeBookmark(rest, rest[0]))).toBe("");
  });
  it("cuts a long note and refuses past the entry cap or the value size", () => {
    const one = addBookmark([], 1, "x".repeat(BOOKMARK_NOTE_MAX + 20), 1);
    expect(one?.[0].note).toHaveLength(BOOKMARK_NOTE_MAX);
    let list: ReturnType<typeof parseBookmarks> = [];
    for (let i = 0; i < BOOKMARK_MAX_ENTRIES; i++) {
      list = addBookmark(list, i, "", i) ?? list;
    }
    expect(list).toHaveLength(BOOKMARK_MAX_ENTRIES);
    expect(addBookmark(list, 99, "", 99)).toBeNull();
    let wide: ReturnType<typeof parseBookmarks> = [];
    let refused = false;
    for (let i = 0; i < BOOKMARK_MAX_ENTRIES; i++) {
      const next = addBookmark(
        wide,
        i * 1000,
        "語".repeat(BOOKMARK_NOTE_MAX),
        1_790_000_000_000 + i,
      );
      if (!next) refused = true;
      else wide = next;
    }
    expect(refused).toBe(true);
    expect(new TextEncoder().encode(encodeBookmarks(wide)).length).toBeLessThanOrEqual(4096);
  });
  it("has no key for an id that would overflow the server's key limit", () => {
    expect(bookmarksKey("")).toBe("");
    expect(bookmarksKey("a".repeat(300))).toBe("");
  });
});
