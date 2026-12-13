import { describe, expect, it } from "vitest";
import type { UnmatchedItemInfo } from "@/lib/graphql/types";
import { type FolderHint, groupUnmatched } from "./groups";
import { listGroups, oneClick } from "./listControls";

function row(over: Partial<UnmatchedItemInfo>): UnmatchedItemInfo {
  return {
    mediaID: "m",
    title: "t",
    pluginID: "p",
    scraperID: "s",
    confidence: 0.5,
    threshold: 0.8,
    ...over,
  };
}

const groups = groupUnmatched([
  row({
    mediaID: "a1",
    candidateID: "a",
    candidateTitle: "Alpha",
    confidence: 0.75,
    failureReason: "below-threshold",
  }),
  row({
    mediaID: "a2",
    candidateID: "a",
    candidateTitle: "Alpha",
    confidence: 0.6,
    failureReason: "below-threshold",
  }),
  row({
    mediaID: "b1",
    candidateID: "b",
    candidateTitle: "Bravo",
    confidence: 0.4,
    failureReason: "ambiguous",
  }),
  row({ mediaID: "c1", title: "Charlie", confidence: 0, failureReason: "no-candidates" }),
]);
const noHints = () => undefined;

describe("listGroups", () => {
  it("keeps item order by default and filters by reason", () => {
    expect(
      listGroups(groups, noHints, { query: "", reason: "all", sort: "items" }).map(
        (g) => g.candidateTitle || g.items[0].title,
      ),
    ).toEqual(["Alpha", "Bravo", "Charlie"]);
    expect(
      listGroups(groups, noHints, { query: "", reason: "ambiguous", sort: "items" }),
    ).toHaveLength(1);
    expect(
      listGroups(groups, noHints, { query: "", reason: "no-result", sort: "items" })[0].items[0]
        .mediaID,
    ).toBe("c1");
    expect(
      listGroups(groups, noHints, { query: "", reason: "low-score", sort: "items" })[0].candidateID,
    ).toBe("a");
  });

  it("sorts by lowest score and searches names and item titles", () => {
    expect(
      listGroups(groups, noHints, { query: "", reason: "all", sort: "score" })[0].items[0].mediaID,
    ).toBe("c1");
    expect(
      listGroups(groups, noHints, { query: "brav", reason: "all", sort: "items" }),
    ).toHaveLength(1);
    expect(
      listGroups(groups, noHints, { query: "CHARLIE", reason: "all", sort: "items" }),
    ).toHaveLength(1);
  });
});

describe("oneClick", () => {
  const hint: FolderHint = { folder: "Alpha (2020)", title: "alpha", year: 2020 };
  it("accepts a near-threshold candidate named like the folder", () => {
    expect(oneClick(groups[0], hint)).toBe(true);
  });
  it("refuses other titles, other reasons and far scores", () => {
    expect(oneClick(groups[0], { ...hint, title: "Alpha Two" })).toBe(false);
    expect(oneClick(groups[1], { folder: "Bravo", title: "Bravo" })).toBe(false);
    expect(oneClick({ ...groups[0], confidence: 0.5 }, hint)).toBe(false);
    expect(oneClick(groups[0], undefined)).toBe(false);
  });
});
