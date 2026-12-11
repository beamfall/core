import { describe, expect, it } from "vitest";
import type { MediaCredit } from "@/lib/graphql/types";
import {
  joinRoles,
  normaliseSequence,
  parseRoles,
  personCredits,
  seriesLinks,
} from "./audiobookRelations";
import { moveItem, partName, partRows } from "./mediaPartsOrder";

const credit = (over: Partial<MediaCredit>): MediaCredit =>
  ({ entityID: "e", title: "T", kind: "person", relation: "credited-on", ...over }) as MediaCredit;

describe("audiobook relations", () => {
  it("normalises series numbers like hydration does", () => {
    expect(normaliseSequence("4.5")).toEqual({ sequence: "4.5", sortOrder: 4500 });
    expect(normaliseSequence(" 04,50 ")).toEqual({ sequence: "4.5", sortOrder: 4500 });
    expect(normaliseSequence("3")).toEqual({ sequence: "3", sortOrder: 3000 });
    expect(normaliseSequence("")).toEqual({ sequence: "" });
    expect(normaliseSequence("4b")).toBeNull();
    expect(normaliseSequence("2000000")).toEqual({ sequence: "2000000" });
  });

  it("reads series links and person credits from media credits", () => {
    const credits = [
      credit({
        entityID: "s1",
        title: "Saga",
        kind: "series",
        relation: "contains-book",
        attributes: { sequence: "4.5" },
      }),
      credit({ entityID: "p1", title: "Ann", attributes: { role: "narrator, author,author" } }),
      credit({ entityID: "g1", kind: "genre", relation: "in-genre" }),
    ];
    expect(seriesLinks(credits)).toEqual([{ entityID: "s1", title: "Saga", sequence: "4.5" }]);
    expect(personCredits(credits)).toEqual([
      { entityID: "p1", title: "Ann", roles: ["narrator", "author"] },
    ]);
  });

  it("joins roles with known roles first", () => {
    expect(parseRoles(undefined)).toEqual([]);
    expect(joinRoles(["editor", "narrator", "author", "narrator"])).toBe("author,narrator,editor");
  });
});

describe("parts order", () => {
  it("names Parts by file and keeps one row per fingerprint", () => {
    const file = (path: string, fp: string) => ({
      mediaID: "m",
      path,
      contentFingerprint: fp,
      versionLabel: "",
      partOrdinal: 0,
    });
    expect(
      partRows([file("/a/01.mp3", "x"), file("C:\\b\\02.m4b", "y"), file("/a/01.mp3", "x")]),
    ).toEqual([
      { id: "x", name: "01.mp3" },
      { id: "y", name: "02.m4b" },
    ]);
    expect(partName("/books/one/")).toBe("one");
    expect(moveItem(["a", "b", "c"], 2, 0)).toEqual(["c", "a", "b"]);
    expect(moveItem(["a", "b"], 1, 5)).toEqual(["a", "b"]);
  });
});
