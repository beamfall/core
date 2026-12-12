import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import {
  containerSkipKey,
  containerSpeedKey,
  mediaSpeedKey,
  PREF_KEYS,
  parseContainerSkip,
  resolvePreferences,
} from "../lib/preferences";
import {
  chapterEndAt,
  chapterSleep,
  clampSpeed,
  effectiveSkips,
  hasChapters,
  minutesAndSeconds,
  nextPauseStart,
  parseSilenceMap,
  pauseSkipTarget,
  resolveContainerSkips,
  resolveSpeed,
  skipFirstTarget,
  skipLastReached,
  sleepFade,
  sleepFadeSeconds,
  sleepRemaining,
  speedValue,
  storedSpeedValue,
} from "./listening";

// feature:audiobooks-playback (per-book speed)
describe("speed", () => {
  it("clamps to 0.5–3 in 0.05 steps and stores a short form", () => {
    expect(clampSpeed(0.1)).toBe(0.5);
    expect(clampSpeed(9)).toBe(3);
    expect(speedValue(1.234)).toBe("1.25");
    expect(speedValue(2)).toBe("2");
    // The collection override stores an inherited speed at its stored precision (CORE-3153).
    expect(storedSpeedValue(1.23)).toBe("1.23");
    expect(storedSpeedValue(9)).toBe("3");
  });

  it("prefers the container's speed, then the Profile default, then 1x", () => {
    const key = containerSpeedKey("entity/1");
    expect(key).toBe("playback.speed.container.entity%2F1");
    const prefs = [
      { key: PREF_KEYS.playbackSpeedDefault, value: "1.2" },
      { key, value: "1.75" },
    ];
    expect(resolveSpeed(prefs, "entity/1")).toEqual({
      speed: 1.75,
      fromMedia: false,
      fromContainer: true,
    });
    expect(resolveSpeed(prefs, "other")).toEqual({
      speed: 1.2,
      fromMedia: false,
      fromContainer: false,
    });
    expect(resolveSpeed([{ key, value: "7" }], "entity/1")).toEqual({
      speed: 1,
      fromMedia: false,
      fromContainer: false,
    });
    expect(containerSpeedKey("x".repeat(200))).toBe("");
  });

  it("prefers the item's own Media speed; other items keep the default (CORE-3012)", () => {
    const key = mediaSpeedKey("media/book-1");
    expect(key).toBe("playback.speed.media.media%2Fbook-1");
    const prefs = [
      { key: PREF_KEYS.playbackSpeedDefault, value: "1.2" },
      { key: containerSpeedKey("series/1"), value: "1.5" },
      { key, value: "2.25" },
    ];
    expect(resolveSpeed(prefs, "series/1", "media/book-1")).toEqual({
      speed: 2.25,
      fromMedia: true,
      fromContainer: false,
    });
    expect(resolveSpeed(prefs, "", "media/book-2")).toEqual({
      speed: 1.2,
      fromMedia: false,
      fromContainer: false,
    });
    expect(resolveSpeed(prefs, "series/1", "media/book-2").speed).toBe(1.5);
    expect(resolveSpeed([{ key, value: "fast" }], "", "media/book-1").speed).toBe(1);
    expect(mediaSpeedKey("")).toBe("");
    expect(mediaSpeedKey("x".repeat(200))).toBe("");
  });

  it("honours any stored default speed in range", () => {
    const speed = (value: string) =>
      resolvePreferences([{ key: PREF_KEYS.playbackSpeedDefault, value }]).playbackSpeed;
    expect(speed("1.2")).toBe("1.2");
    expect(speed("2.50")).toBe("2.5");
    expect(speed("1.23")).toBe("1.23");
    expect(speed("0.2")).toBe("1");
    expect(speed("fast")).toBe("1");
  });
});

describe("long pauses", () => {
  const map = {
    version: 1,
    spans: [
      { startSeconds: 30, endSeconds: 31.5 },
      { startSeconds: 10, endSeconds: 10.5 },
      { startSeconds: 12, endSeconds: 14 },
      { startSeconds: 13.5, endSeconds: 15 },
      { startSeconds: "x", endSeconds: 2 },
      { startSeconds: 40, endSeconds: 40.7 },
      { startSeconds: 2, endSeconds: 2.8 },
    ],
  };

  it("keeps pauses of 0.8 s or more, sorted and merged", () => {
    expect(parseSilenceMap(map)).toEqual([
      { start: 2, end: 2.8 },
      { start: 12, end: 15 },
      { start: 30, end: 31.5 },
    ]);
    expect(parseSilenceMap({ version: 2, spans: map.spans })).toBeNull();
    expect(parseSilenceMap(null)).toBeNull();
    expect(parseSilenceMap({})).toBeNull();
    // A valid envelope with nothing long enough is mapped, with no spans.
    expect(parseSilenceMap({ version: 1, spans: [] })).toEqual([]);
  });

  it("jumps from inside a pause to its end and finds the next one", () => {
    const spans = parseSilenceMap(map) ?? [];
    expect(pauseSkipTarget(spans, 12.2)).toBe(15);
    expect(pauseSkipTarget(spans, 14.97)).toBeUndefined();
    expect(pauseSkipTarget(spans, 20)).toBeUndefined();
    expect(nextPauseStart(spans, 20)).toBe(30);
    expect(nextPauseStart(spans, 31)).toBeUndefined();
    expect(minutesAndSeconds(372.9)).toEqual({ minutes: 6, seconds: 12 });
  });
});

describe("sleep timer", () => {
  const markers = [
    { startSeconds: 0, segmentKind: "", title: "One" },
    { startSeconds: 5, endSeconds: 20, segmentKind: "intro", title: "" },
    { startSeconds: 60, endSeconds: 90, segmentKind: "", title: "Two" },
    { startSeconds: 120, segmentKind: "", title: "Three" },
  ];

  it("ends a chapter at its own end or the next chapter, ignoring skip segments", () => {
    expect(hasChapters(markers)).toBe(true);
    expect(hasChapters([markers[1]!])).toBe(false);
    expect(chapterEndAt(markers, 4)).toBe(60);
    expect(chapterEndAt(markers, 59.6)).toBe(60);
    expect(chapterEndAt(markers, 70)).toBe(90);
    expect(chapterEndAt(markers, 95)).toBe(120);
    expect(chapterEndAt(markers, 130)).toBeNull();
    expect(chapterSleep(markers, 70, 150)).toEqual({ kind: "chapter", end: 90 });
    expect(chapterSleep(markers, 95, 120.5)).toEqual({ kind: "item" });
    expect(chapterSleep(markers, 130, 150)).toEqual({ kind: "item" });
  });

  const media = { currentTime: 100, duration: 160, playbackRate: 2 };

  it("counts wall time for minutes and media time for the item or chapter", () => {
    expect(sleepRemaining({ kind: "minutes", minutes: 15, until: 61_000 }, 1_000, media)).toBe(60);
    expect(sleepRemaining({ kind: "item" }, 0, media)).toBeCloseTo(29.7);
    expect(sleepRemaining({ kind: "chapter", end: 120 }, 0, media)).toBe(10);
  });

  it("fades over at most 10 seconds, or a quarter of a short timer", () => {
    expect(sleepFadeSeconds(15 * 60)).toBe(10);
    expect(sleepFadeSeconds(40)).toBe(10);
    expect(sleepFadeSeconds(20)).toBe(5);
    expect(sleepFadeSeconds(0)).toBe(0);
  });

  it("fades with equal power from where the fade began", () => {
    expect(sleepFade(11, 10)).toBe(1);
    expect(sleepFade(10, 10)).toBe(1);
    expect(sleepFade(5, 10)).toBeCloseTo(Math.SQRT1_2);
    expect(sleepFade(0, 10)).toBeCloseTo(0);
    expect(sleepFade(5, 0)).toBe(1);
  });
});

describe("container skips (CORE-3670)", () => {
  it("reads whole-second offsets from the container's keys, 0 when absent or malformed", () => {
    const prefs = [
      { key: containerSkipKey("first", "e/1"), value: "30", updatedAt: "" },
      { key: containerSkipKey("last", "e/1"), value: "abc", updatedAt: "" },
    ];
    expect(resolveContainerSkips(prefs, "e/1")).toEqual({ first: 30, last: 0 });
    expect(resolveContainerSkips(prefs, "other")).toEqual({ first: 0, last: 0 });
    expect(parseContainerSkip("-5")).toBe(0);
    expect(parseContainerSkip("99999")).toBe(0);
  });

  it("ignores offsets as long as the item", () => {
    expect(effectiveSkips({ first: 30, last: 20 }, 600)).toEqual({ first: 30, last: 20 });
    expect(effectiveSkips({ first: 30, last: 20 }, 50)).toEqual({ first: 0, last: 0 });
    expect(effectiveSkips({ first: 90, last: 0 }, 60)).toEqual({ first: 0, last: 0 });
    expect(effectiveSkips({ first: 30, last: 0 }, Number.NaN)).toEqual({ first: 0, last: 0 });
  });

  it("jumps only from 0 or inside the skipped range", () => {
    expect(skipFirstTarget(0, 30)).toBe(30);
    expect(skipFirstTarget(12, 30)).toBe(30);
    expect(skipFirstTarget(30, 30)).toBeNull();
    expect(skipFirstTarget(400, 30)).toBeNull();
    expect(skipFirstTarget(0, 0)).toBeNull();
  });

  it("ends the item at duration minus the skip-last offset", () => {
    expect(skipLastReached(569, 600, 30)).toBe(false);
    expect(skipLastReached(570, 600, 30)).toBe(true);
    expect(skipLastReached(599, 600, 0)).toBe(false);
  });
});

// The published speed resolution (contracts/listening-playback) that Apple and
// Android implement: media, then container, then Profile default, then 1.
describe("published speed resolution", () => {
  const { speed } = JSON.parse(
    readFileSync(
      resolve(__dirname, "../../../../../../../contracts/listening-playback/v1/fixtures.json"),
      "utf8",
    ),
  ) as {
    speed: {
      cases: {
        name: string;
        mediaID: string;
        containerID: string;
        prefs: Record<string, string>;
        want: number;
        source: string;
      }[];
    };
  };
  it.each(speed.cases)("$name", ({ mediaID, containerID, prefs, want, source }) => {
    const list = Object.entries(prefs).map(([key, value]) => ({ key, value }) as never);
    const got = resolveSpeed(list, containerID, mediaID);
    expect(got.speed).toBe(want);
    expect(got.fromMedia).toBe(source === "media");
    expect(got.fromContainer).toBe(source === "container");
  });
});
