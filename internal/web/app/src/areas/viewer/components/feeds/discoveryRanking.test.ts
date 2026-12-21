import { expect, it } from "vitest";
import { discoveryPicks } from "./discoveryRanking";

it("uses follows, reduces affinity to hidden topics and ignores locked history", () => {
  const chart = [
    "History of Space",
    "History of Crime",
    "Crime weekly",
    "Politics explained",
    "History Monthly",
  ].map((title) => ({ title, feedURL: title, source: "directory-chart" as const }));
  const result = discoveryPicks(
    chart,
    [],
    ["History Monthly"],
    [
      {
        id: "locked",
        kind: "media",
        title: "Politics",
        mediaClass: "audio",
        locked: true,
        container: { id: "a", title: "Politics world" },
      },
    ],
    (key) => key === "Crime weekly",
  );
  expect(result.ranked.map((item) => item.title)).toEqual(["History of Space"]);
});
