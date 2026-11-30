import { describe, expect, it } from "vitest";
import type { PlaybackInfo } from "../lib/playback";
import { mediaPosition, partAt, partTimeline } from "./partTimeline";

const info: PlaybackInfo = {
  mediaClass: "audio",
  timeline: { durationSeconds: 4513 },
  parts: [
    { ordinal: 0, selector: "first", startSeconds: 0, durationSeconds: 1801.25 },
    { ordinal: 1, selector: "second", startSeconds: 1801.25, durationSeconds: 1799.5 },
    { ordinal: 2, selector: "third", startSeconds: 3600.75, durationSeconds: 912.125 },
  ],
};
const direct = { kind: "direct-play", url: "/api/media/direct/grant?param=1" };

// feature:audiobooks-playback (multi-Part audiobook timeline)
describe("Part timeline", () => {
  it("round-trips fractional positions and assigns each seam to the following Part", () => {
    const timeline = partTimeline(info, direct);
    if (!timeline) throw new Error("missing Part timeline");
    expect(timeline.durationSeconds).toBe(4512.875);
    expect(timeline.parts[2].url).toBe("/api/media/direct/grant/parts/third?param=1");
    expect(partAt(timeline, 1801.249).index).toBe(0);
    expect(partAt(timeline, 1801.25)).toEqual({ index: 1, offset: 0 });
    expect(partAt(timeline, 3600.75)).toEqual({ index: 2, offset: 0 });
    const { index, offset } = partAt(timeline, 3624.875);
    expect({ index, offset }).toEqual({ index: 2, offset: 24.125 });
    expect(mediaPosition(timeline, index, offset)).toBe(3624.875);
    expect(partAt(timeline, -1)).toEqual({ index: 0, offset: 0 });
    expect(partAt(timeline, Number.POSITIVE_INFINITY)).toEqual({ index: 2, offset: 912.125 });
    expect(mediaPosition(timeline, 1, 2000)).toBe(3600.75);
  });

  it("keeps the primary stream when Parts are missing timing or not direct playable", () => {
    expect(partTimeline(info, { ...direct, kind: "hls" })).toBeNull();
    expect(
      partTimeline({ ...info, parts: [{ ordinal: 0, selector: "first" }] }, direct),
    ).toBeNull();
    expect(
      partTimeline(
        { ...info, parts: info.parts?.map(({ ordinal, selector }) => ({ ordinal, selector })) },
        direct,
      ),
    ).toBeNull();
  });
});
