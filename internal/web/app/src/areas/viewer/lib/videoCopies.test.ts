import { expect, it } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import { videoGrid, videoKey } from "./videoCopies";

const clip: SourceItem = {
  id: "clip",
  kind: "media",
  title: "Sample",
  year: 2026,
  mediaClass: "video",
  durationSeconds: 180,
  summary: "3 min",
  certification: "PG",
  audienceScore: 7.4,
};
const full = { ...clip, id: "feature", durationSeconds: 8734, summary: "146 min" };

it("projects one full-length card across sparse out-of-order pages without losing adjacent titles", () => {
  const other = { ...full, title: "Other", id: "other" };
  const grid = videoGrid(
    new Map([
      [1, [full, { ...full, id: "copy" }]],
      [0, [other, clip]],
      [3, [{ ...other, title: "Last", id: "last" }]],
    ]),
    2,
  );
  expect(grid.removed).toBe(2);
  expect(grid.at(0)).toBe(other);
  expect(grid.at(1)).toBe(full);
  expect(grid.raw(2)).toBe(4);
  expect(grid.at(2)).toBeUndefined();
  expect(grid.at(4)?.id).toBe("last");
  expect(
    grid.rail([
      { offset: 0, count: 4 },
      { offset: 4, count: 3 },
    ]),
  ).toEqual([
    { offset: 0, count: 2 },
    { offset: 2, count: 3 },
  ]);
});
it("keeps remakes, sequences, different descriptions, locked records and ambiguous titles apart", () => {
  expect(videoKey(full)).toBeTruthy();
  for (const patch of [
    { year: 1984 },
    { sequence: 1 },
    { container: { id: "x", title: "Series" } },
    { locked: true },
    { summary: "A different story" },
    { audienceScore: undefined },
    { mediaClass: "audio" },
  ]) {
    expect(videoKey({ ...clip, ...patch })).not.toEqual(videoKey(full));
  }
});

it("preserves compact offsets after the duplicate page leaves the window", () => {
  const later = { ...clip, id: "later", title: "Later" };
  const pages = new Map([
    [0, [clip, full]],
    [1, [later]],
  ]);
  const before = videoGrid(pages, 2);
  pages.delete(0);
  const after = videoGrid(pages, 2, before.offsets);
  expect(after.raw(1)).toBe(before.raw(1));
  expect(after.at(1)).toBe(later);
});

it("keeps the full film after evicting the next page with its longer copy", () => {
  const other = { ...clip, title: "Other", id: "other" };
  const pages = new Map([
    [0, [other, clip]],
    [1, [full]],
  ]);
  const before = videoGrid(pages, 2);
  expect(before.at(1)).toBe(full);
  pages.clear();
  const empty = videoGrid(pages, 2, before.offsets);
  pages.set(0, [other, clip]);
  expect(videoGrid(pages, 2, empty.offsets).at(1)).toBe(full);
  expect(videoGrid(pages, 2).at(1)).toBe(clip);
});

it("rechecks the files occupying duplicate slots after a rescan", () => {
  const before = videoGrid(
    new Map([
      [0, [clip]],
      [1, [full]],
    ]),
    1,
  );
  const replacement = { ...full, id: "other", title: "Other" };
  const after = videoGrid(
    new Map([
      [0, [clip]],
      [1, [replacement]],
    ]),
    1,
    before.offsets,
  );
  expect(after.at(0)).toBe(clip);
  expect(after.at(1)).toBe(replacement);
  expect(after.removed).toBe(0);
});
