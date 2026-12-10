import { describe, expect, it } from "vitest";
import type { UnmatchedItemInfo } from "@/lib/graphql/types";
import {
  countReasons,
  filterByLibrary,
  folderHint,
  groupBestCandidate,
  groupDisplayTitle,
  groupUnmatched,
  isJustUnderThreshold,
  matchesReasonFilter,
  matchesSearch,
  parseFolderName,
  seriesTitle,
  sortGroups,
} from "./groups";

function row(over: Partial<UnmatchedItemInfo>): UnmatchedItemInfo {
  return {
    mediaID: "m",
    title: "t",
    pluginID: "p",
    scraperID: "s",
    confidence: 0.5,
    threshold: 0.75,
    ...over,
  };
}

describe("groupUnmatched", () => {
  it("folds rows sharing source and candidate, largest group first", () => {
    const groups = groupUnmatched([
      row({ mediaID: "solo", candidateID: "x", failureReason: "below-threshold" }),
      row({ mediaID: "a", candidateID: "c1", failureReason: "ambiguous", confidence: 0.8 }),
      row({ mediaID: "b", candidateID: "c1", failureReason: "ambiguous", confidence: 0.9 }),
      row({ mediaID: "c", candidateID: "c1", failureReason: "below-threshold" }),
    ]);
    expect(groups.map((g) => g.items.map((i) => i.mediaID))).toEqual([["a", "b", "c"], ["solo"]]);
    expect(groups[0].reason).toBe("ambiguous");
    expect(groups[0].confidence).toBe(0.9);
  });

  it("groups by candidate title without an id, and never merges unrelated rows with no guess", () => {
    const groups = groupUnmatched([
      row({ mediaID: "a", candidateTitle: "Name" }),
      row({ mediaID: "b", candidateTitle: "Name" }),
      row({ mediaID: "c", title: "Harbour Lights" }),
      row({ mediaID: "d", title: "Quiet Fields" }),
      row({ mediaID: "e", candidateTitle: "Name", scraperID: "other" }),
    ]);
    expect(groups.map((g) => g.items.length)).toEqual([2, 1, 1, 1]);
  });

  it("groups rows with no guess by their series-like title, per source", () => {
    const groups = groupUnmatched([
      row({ mediaID: "a", title: "Lindsay Adler Posing S01E05" }),
      row({ mediaID: "b", title: "lindsay adler posing s01e06 - Hands" }),
      row({ mediaID: "c", title: "Lindsay.Adler.Posing.1x07" }),
      row({ mediaID: "d", title: "Lindsay Adler Posing S01E08", scraperID: "other" }),
      row({ mediaID: "e", title: "Lindsay Adler Posing S01E09", pluginID: "other" }),
      row({ mediaID: "f", title: "Northwind Part 2" }),
      row({ mediaID: "g", title: "Northwind - Part 3" }),
      row({ mediaID: "h", title: "Lindsay Adler Lighting S01E01" }),
    ]);
    const ids = groups.map((g) => g.items.map((i) => i.mediaID));
    expect(ids).toContainEqual(["a", "b", "c"]);
    expect(ids).toContainEqual(["f", "g"]);
    expect(ids).toContainEqual(["d"]);
    expect(ids).toContainEqual(["e"]);
    expect(ids).toContainEqual(["h"]);
  });

  it("strips episode and part markers but keeps years", () => {
    expect(seriesTitle("Lindsay Adler Posing S01E05")).toBe("lindsay adler posing");
    expect(seriesTitle("Show_Name.2x10.Some.Title")).toBe("show name");
    expect(seriesTitle("Northwind - Episode 4")).toBe("northwind");
    expect(seriesTitle("Blade Runner 2049")).toBe("blade runner 2049");
    expect(seriesTitle("  The Outsider  ")).toBe("the outsider");
    expect(seriesTitle("S01E01")).toBe("");
  });

  it("keeps a candidate id ahead of the title when grouping", () => {
    const groups = groupUnmatched([
      row({ mediaID: "a", title: "Show S01E01", candidateID: "c1" }),
      row({ mediaID: "b", title: "Show S01E02" }),
    ]);
    expect(groups.map((g) => g.items.map((i) => i.mediaID))).toEqual([["a"], ["b"]]);
  });
});

describe("groupBestCandidate", () => {
  const result = (id: string, year?: number) => ({
    id,
    title: id.toUpperCase(),
    year,
    pluginID: "p",
    scraperID: "s",
    confidence: 0.6,
    threshold: 0.75,
    scored: true,
    reason: "below-threshold",
  });

  it("prefers the pipeline candidate and only borrows details from a matching result", () => {
    const [group] = groupUnmatched([
      row({ mediaID: "a", candidateID: "pipe", candidateTitle: "Pipe", confidence: 0.7 }),
    ]);
    const best = groupBestCandidate(group, {
      results: [result("other", 2001), result("pipe", 1999)],
      topID: "other",
    });
    expect(best).toMatchObject({ id: "pipe", title: "Pipe", year: 1999, confidence: 0.7 });
    expect(groupBestCandidate(group)).toMatchObject({ id: "pipe", title: "Pipe" });
  });

  it("falls back to the search's top result, then its first, and to nothing", () => {
    const [group] = groupUnmatched([row({ mediaID: "a", title: "Show" })]);
    expect(groupBestCandidate(group)).toBeUndefined();
    expect(
      groupBestCandidate(group, { results: [result("one"), result("two")], topID: "two" })?.id,
    ).toBe("two");
    expect(groupBestCandidate(group, { results: [result("one")], topID: "" })?.id).toBe("one");
  });

  it("never offers a candidate for a source with no catalog", () => {
    const [group] = groupUnmatched([row({ mediaID: "a", scraperID: "manual", candidateID: "x" })]);
    expect(groupBestCandidate(group, { results: [result("one")], topID: "one" })).toBeUndefined();
  });
});

describe("parseFolderName", () => {
  it("reads a bracketed year", () => {
    expect(parseFolderName("The Outsider (2020)")).toEqual({
      folder: "The Outsider (2020)",
      title: "The Outsider",
      year: 2020,
      qualifier: undefined,
    });
  });

  it("reads a qualifier and a dotted trailing year", () => {
    expect(parseFolderName("The Office (US)")).toMatchObject({
      title: "The Office",
      qualifier: "US",
    });
    expect(parseFolderName("Some.Name.1999")).toMatchObject({ title: "Some Name", year: 1999 });
    expect(parseFolderName("Name [UK] (2005) {tmdb-123}")).toMatchObject({
      title: "Name",
      year: 2005,
      qualifier: "UK",
    });
  });
});

describe("parseFolderName keeps words that belong to the name", () => {
  it("keeps a bracketed word that is not a country or edition code (CORE-4050)", () => {
    expect(parseFolderName("Dogs Behaving (Very) Badly")).toMatchObject({
      title: "Dogs Behaving (Very) Badly",
      qualifier: undefined,
    });
    expect(parseFolderName("The Traitors (UK)")).toMatchObject({
      title: "The Traitors",
      qualifier: "UK",
    });
  });
});

describe("folderHint", () => {
  it("skips numbered subfolders up to the folder that names the entry", () => {
    expect(folderHint("/data/lib/The Outsider (2020)/Disc 01/part.mkv")).toMatchObject({
      title: "The Outsider",
      year: 2020,
    });
    expect(folderHint("/data/lib/The Office (US)/S02/file.mkv")).toMatchObject({
      title: "The Office",
      qualifier: "US",
    });
  });

  it("prefers a year-bearing folder even when it is numbered, and handles bare paths", () => {
    expect(folderHint("/lib/Alien 3 (1992)/file.mkv")).toMatchObject({
      title: "Alien 3",
      year: 1992,
    });
    expect(folderHint("file.mkv")).toBeUndefined();
    expect(folderHint(undefined)).toBeUndefined();
  });
  it("keeps the nearest folder over a dated grandparent", () => {
    expect(folderHint("/archive/Collection (1990)/North (US)/part.mkv")).toMatchObject({
      title: "North",
      qualifier: "US",
      year: undefined,
    });
  });

  it("keeps a numbered title folder unless its parent is dated", () => {
    expect(folderHint("/data/Alien 3/file.mkv")).toMatchObject({ title: "Alien 3" });
    expect(folderHint("/data/Heat 2/Extras 1/file.mkv")).toMatchObject({ title: "Extras 1" });
    expect(folderHint("/data/Heat (1995)/Extras 1/file.mkv")).toMatchObject({
      title: "Heat",
      year: 1995,
    });
  });

  it("climbs past a numbered folder under a qualified parent or a sibling marker", () => {
    expect(folderHint("/media/Northwind (US)/Season 2/file.mkv")).toMatchObject({
      title: "Northwind",
      qualifier: "US",
    });
    expect(folderHint("/media/Northwind/Book 2/file.mkv")).toMatchObject({ title: "Northwind" });
  });
});

describe("filtering, counting and sorting unmatched groups", () => {
  it("filters by library, dropping rows without a libraryID once a library is chosen", () => {
    const items = [
      row({ mediaID: "a", libraryID: "tv" }),
      row({ mediaID: "b", libraryID: "films" }),
      row({ mediaID: "c" }),
    ];
    expect(filterByLibrary(items, "").map((i) => i.mediaID)).toEqual(["a", "b", "c"]);
    expect(filterByLibrary(items, "tv").map((i) => i.mediaID)).toEqual(["a"]);
    expect(filterByLibrary(items, "films").map((i) => i.mediaID)).toEqual(["b"]);
  });

  it("counts reasons and identifies just-under-threshold groups", () => {
    const groups = groupUnmatched([
      row({
        mediaID: "near-1",
        candidateID: "c1",
        confidence: 0.64,
        threshold: 0.75,
        failureReason: "below-threshold",
      }),
      row({
        mediaID: "far-1",
        candidateID: "c2",
        confidence: 0.34,
        threshold: 0.75,
        failureReason: "below-threshold",
      }),
      row({
        mediaID: "none-1",
        confidence: 0,
        threshold: 0.75,
        failureReason: "no-candidates",
      }),
      row({
        mediaID: "amb-1",
        candidateID: "c3",
        confidence: 0.9,
        threshold: 0.75,
        failureReason: "ambiguous",
      }),
    ]);

    expect(countReasons(groups)).toEqual({
      all: 4,
      near: 1,
      none: 1,
      ambiguous: 1,
      nearThreshold: 0.75,
    });
    expect(groups.filter((g) => isJustUnderThreshold(g)).map((g) => g.items[0].mediaID)).toEqual([
      "near-1",
    ]);
    expect(
      countReasons(
        groupUnmatched([
          row({ mediaID: "n1", candidateID: "c1", confidence: 0.64, threshold: 0.75 }),
          row({ mediaID: "n2", candidateID: "c2", confidence: 0.55, threshold: 0.6 }),
        ]).map((g) => ({ ...g, reason: "below-threshold" })),
      ).nearThreshold,
    ).toBeUndefined();
    expect(
      groups.filter((g) => matchesReasonFilter(g, "none")).map((g) => g.items[0].mediaID),
    ).toEqual(["none-1"]);
    expect(
      groups.filter((g) => matchesReasonFilter(g, "ambiguous")).map((g) => g.items[0].mediaID),
    ).toEqual(["amb-1"]);
  });

  it("matches search across folder name, candidate title and item titles", () => {
    const groups = groupUnmatched([
      row({
        mediaID: "m1",
        title: "Episode 1",
        candidateID: "c1",
        candidateTitle: "The Office (2005)",
      }),
      row({
        mediaID: "m2",
        title: "Yellowstone S01E01",
        candidateID: "",
        candidateTitle: "",
        failureReason: "no-candidates",
      }),
    ]);
    const paths = { m1: "/tv/The Office (US)/S01E01.mkv", m2: "/tv/Yellowstone (2018)/ep1.mkv" };

    expect(groupDisplayTitle(groups[0], folderHint(paths.m1))).toBe("The Office (US)");
    expect(groups.filter((g) => matchesSearch(g, paths, "office (us)")).length).toBe(1);
    expect(groups.filter((g) => matchesSearch(g, paths, "2005")).length).toBe(1);
    expect(groups.filter((g) => matchesSearch(g, paths, "S01E01")).length).toBe(1);
    expect(groups.filter((g) => matchesSearch(g, paths, "missing")).length).toBe(0);
  });

  it("sorts by most files, closest to matching, lowest score and name", () => {
    const groups = groupUnmatched([
      row({
        mediaID: "a1",
        title: "Zebra",
        candidateID: "cz",
        candidateTitle: "Zebra",
        confidence: 0.7,
        threshold: 0.75,
        failureReason: "below-threshold",
      }),
      row({
        mediaID: "b1",
        title: "Alpha",
        candidateID: "ca",
        candidateTitle: "Alpha",
        confidence: 0.4,
        threshold: 0.75,
        failureReason: "below-threshold",
      }),
      row({
        mediaID: "b2",
        title: "Alpha 2",
        candidateID: "ca",
        candidateTitle: "Alpha",
        confidence: 0.4,
        threshold: 0.75,
        failureReason: "below-threshold",
      }),
      row({
        mediaID: "c1",
        title: "Beta",
        candidateID: "",
        candidateTitle: "",
        confidence: 0,
        threshold: 0.75,
        failureReason: "no-candidates",
      }),
    ]);
    const paths = {
      a1: "/tv/Zebra/1.mkv",
      b1: "/tv/Alpha/1.mkv",
      c1: "/tv/Beta/1.mkv",
    };

    expect(sortGroups(groups, paths, "most-files").map((g) => g.items[0].mediaID)).toEqual([
      "b1",
      "a1",
      "c1",
    ]);
    expect(sortGroups(groups, paths, "closest").map((g) => g.items[0].mediaID)).toEqual([
      "a1",
      "b1",
      "c1",
    ]);
    expect(sortGroups(groups, paths, "lowest-score").map((g) => g.items[0].mediaID)).toEqual([
      "b1",
      "a1",
      "c1",
    ]);
    expect(sortGroups(groups, paths, "name").map((g) => g.items[0].mediaID)).toEqual([
      "b1",
      "c1",
      "a1",
    ]);
  });

  it("sorts closest by distance to each group's own threshold, no-candidate groups last", () => {
    const groups = groupUnmatched([
      row({ mediaID: "none", confidence: 0, failureReason: "no-candidates", title: "None" }),
      row({ mediaID: "over", candidateID: "c1", confidence: 0.95, threshold: 0.9 }),
      row({ mediaID: "far", candidateID: "c2", confidence: 0.2, threshold: 0.75 }),
      row({ mediaID: "near", candidateID: "c3", confidence: 0.58, threshold: 0.6 }),
    ]);
    expect(sortGroups(groups, {}, "closest").map((g) => g.items[0].mediaID)).toEqual([
      "near",
      "over",
      "far",
      "none",
    ]);
  });
});
