import { describe, expect, it, vi } from "vitest";
import type { ScheduleSlot } from "@/lib/graphql/live";
import {
  airingProgress,
  GUIDE_KEEP_BEHIND_MS,
  GUIDE_SPAN_MS,
  GUIDE_STEP_MS,
  guidePaging,
  guideTicks,
  guideWindowStart,
  isLiveLibrary,
  livePlayerPath,
  minutesLeft,
  moveGuideFocus,
  placeSlot,
  slotsBySource,
} from "./liveGuide";

vi.mock("@/lib/session", () => ({ useSession: () => ({ manifest: null }) }));

const MIN = 60_000;
const T0 = Date.parse("2026-11-30T20:10:00Z");
const iso = (ms: number) => new Date(ms).toISOString();

function slot(source: string, startMin: number, endMin: number, extra: Partial<ScheduleSlot> = {}) {
  const base = Date.parse("2026-11-30T20:00:00Z");
  return {
    liveSourceID: source,
    start: iso(base + startMin * MIN),
    end: iso(base + endMin * MIN),
    title: `${source}@${startMin}`,
    ...extra,
  } satisfies ScheduleSlot;
}

describe("isLiveLibrary", () => {
  const manifest = {
    libraries: [
      { id: "tv", pluginID: "tuner" },
      { id: "films", pluginID: "movies" },
      { id: "bare", pluginID: null },
    ],
  };
  const plugins = [
    { id: "tuner", capabilities: ["live-source", "metadata"] },
    { id: "movies", capabilities: ["metadata"] },
  ];

  it("reads the live-source capability of the Library's plugin", () => {
    expect(isLiveLibrary(manifest, plugins, "tv")).toBe(true);
    expect(isLiveLibrary(manifest, plugins, "films")).toBe(false);
    expect(isLiveLibrary(manifest, plugins, "bare")).toBe(false);
    expect(isLiveLibrary(manifest, plugins, "missing")).toBe(false);
    expect(isLiveLibrary(manifest, [], "tv")).toBe(false);
    expect(isLiveLibrary(null, plugins, "tv")).toBe(false);
  });
});

describe("guide window", () => {
  it("opens half an hour before now on a half-hour boundary", () => {
    expect(iso(guideWindowStart(T0))).toBe("2026-11-30T19:30:00.000Z");
    expect(guideWindowStart(T0, 1) - guideWindowStart(T0)).toBe(GUIDE_STEP_MS);
  });

  it("never pages earlier than the server keeps", () => {
    const earliest = guideWindowStart(T0, -100);
    expect(earliest).toBeGreaterThanOrEqual(T0 - GUIDE_KEEP_BEHIND_MS);
    expect(guidePaging(T0, 0)).toEqual({ earlier: true, later: true });
    const floor = Math.round((guideWindowStart(T0) - earliest) / GUIDE_STEP_MS);
    expect(guidePaging(T0, -floor - 1).earlier).toBe(false);
  });

  it("ticks every half hour across the span", () => {
    const from = guideWindowStart(T0);
    const ticks = guideTicks(from, from + GUIDE_SPAN_MS);
    expect(ticks).toHaveLength(8);
    expect(iso(ticks[1])).toBe("2026-11-30T20:00:00.000Z");
  });
});

describe("slot placement", () => {
  const from = Date.parse("2026-11-30T20:00:00Z");
  const to = from + 120 * MIN;

  it("places and clips a slot to the window", () => {
    expect(placeSlot(slot("a", 30, 60), from, to)).toEqual({ left: 0.25, width: 0.25 });
    expect(placeSlot(slot("a", -30, 30), from, to)).toEqual({ left: 0, width: 0.25 });
    expect(placeSlot(slot("a", 120, 150), from, to)).toBeNull();
  });

  it("groups slots per source in start order, dropping those outside", () => {
    const rows = slotsBySource(
      [slot("b", 60, 90), slot("a", 30, 60), slot("a", 0, 30), slot("a", 200, 230)],
      from,
      to,
    );
    expect(rows.get("a")?.map((entry) => entry.title)).toEqual(["a@0", "a@30"]);
    expect(rows.get("b")).toHaveLength(1);
  });

  it("measures progress and time left", () => {
    const airing = slot("a", 0, 60);
    expect(airingProgress(airing, from + 15 * MIN)).toBe(0.25);
    expect(minutesLeft(airing, from + 15 * MIN)).toBe(45);
    expect(minutesLeft(airing, from + 90 * MIN)).toBe(0);
  });
});

describe("moveGuideFocus", () => {
  const rows = new Map<string, ScheduleSlot[]>([
    ["a", [slot("a", 0, 30), slot("a", 30, 90)]],
    ["b", []],
    ["c", [slot("c", 0, 60), slot("c", 60, 120)]],
  ]);
  const order = ["a", "b", "c"];

  it("walks a row left and right and stops at its ends", () => {
    expect(moveGuideFocus(order, rows, { sourceID: "a", index: 0 }, "right")).toEqual({
      sourceID: "a",
      index: 1,
    });
    expect(moveGuideFocus(order, rows, { sourceID: "a", index: 0 }, "left")).toBeNull();
    expect(moveGuideFocus(order, rows, { sourceID: "c", index: 0 }, "end")).toEqual({
      sourceID: "c",
      index: 1,
    });
  });

  it("moves down past an empty row to the slot airing mid-way through the focused one", () => {
    // a[1] runs 30–90, so its middle (60) falls on c[1] (60–120).
    expect(moveGuideFocus(order, rows, { sourceID: "a", index: 1 }, "down")).toEqual({
      sourceID: "c",
      index: 1,
    });
    expect(moveGuideFocus(order, rows, { sourceID: "c", index: 0 }, "up")).toEqual({
      sourceID: "a",
      index: 1,
    });
    expect(moveGuideFocus(order, rows, { sourceID: "a", index: 0 }, "up")).toBeNull();
  });
});

it("addresses the live player by Library and source", () => {
  expect(livePlayerPath("tv", "media/1")).toBe("/live/tv/media%2F1");
});
