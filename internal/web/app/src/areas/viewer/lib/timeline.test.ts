import { describe, expect, it } from "vitest";
import {
  browseStateParams,
  DEFAULT_BROWSE_STATE,
  libraryItemsVariables,
  parseBrowseState,
  TIMELINE_BROWSE_STATE,
} from "./libraryBrowse";
import { timelineField, timelineMonthAt, timelineMonthLabel, timelineYears } from "./timeline";

const DATES = [
  { key: "2021-01", offset: 0, count: 3 },
  { key: "2019-06", offset: 3, count: 2 },
  { key: "2019-05", offset: 5, count: 4 },
];

describe("timeline", () => {
  it("names the photos plugin's capture date and nothing else", () => {
    const manifest = {
      libraries: [
        { id: "pics", pluginID: "photos" },
        { id: "films", pluginID: "filmtv" },
        { id: "bare", pluginID: null },
      ],
    };
    expect(timelineField(manifest, "pics")).toBe("capture-date");
    expect(timelineField(manifest, "films")).toBe("");
    expect(timelineField(manifest, "bare")).toBe("");
    expect(timelineField(null, "pics")).toBe("");
  });

  it("labels a month on the UTC calendar", () => {
    expect(timelineMonthLabel("2019-06", "en")).toBe("June 2019");
    expect(timelineMonthLabel("2019-06", "fr")).toBe("juin 2019");
    expect(timelineMonthLabel("odd", "en")).toBe("odd");
  });

  it("groups months into years in browse order", () => {
    expect(timelineYears(DATES)).toEqual([
      { year: "2021", first: 0, offset: 0, count: 3 },
      { year: "2019", first: 1, offset: 3, count: 6 },
    ]);
  });

  it("finds the month holding an offset", () => {
    expect(timelineMonthAt(DATES, 0)).toBe(0);
    expect(timelineMonthAt(DATES, 4)).toBe(1);
    expect(timelineMonthAt(DATES, 99)).toBe(2);
    expect(timelineMonthAt([], 4)).toBe(0);
  });

  it("sends a timeline as the plugin date field sort, by month", () => {
    const vars = libraryItemsVariables({
      libraryID: "pics",
      state: TIMELINE_BROWSE_STATE,
      timelineField: "capture-date",
      limit: 10,
      offset: 0,
    });
    expect(vars).toMatchObject({
      sort: "field:capture-date",
      direction: "desc",
      dateBucket: "month",
    });
    const bare = libraryItemsVariables({
      libraryID: "x",
      state: TIMELINE_BROWSE_STATE,
      limit: 1,
      offset: 0,
    });
    expect(bare.sort).toBe("title");
    expect(bare.dateBucket).toBeUndefined();
    const shuffle = libraryItemsVariables({
      libraryID: "pics",
      state: TIMELINE_BROWSE_STATE,
      timelineField: "capture-date",
      shuffleSeed: "s",
      limit: 1,
      offset: 0,
    });
    expect(shuffle.sort).toBe("random");
    expect(shuffle.dateBucket).toBeUndefined();
  });

  it("reads and writes URLs against a timeline Library's defaults", () => {
    const read = (query: string) =>
      parseBrowseState(new URLSearchParams(query), TIMELINE_BROWSE_STATE);
    expect(read("")).toEqual(TIMELINE_BROWSE_STATE);
    expect(read("dir=asc").direction).toBe("asc");
    expect(read("sort=title").sort).toBe("title");
    expect(browseStateParams(TIMELINE_BROWSE_STATE, TIMELINE_BROWSE_STATE).toString()).toBe("");
    expect(browseStateParams(DEFAULT_BROWSE_STATE, TIMELINE_BROWSE_STATE).toString()).toBe(
      "sort=title&dir=asc",
    );
    expect(parseBrowseState(new URLSearchParams("dir=asc")).direction).toBe("asc");
  });
});
