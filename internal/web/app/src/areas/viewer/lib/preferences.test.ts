import { describe, expect, it } from "vitest";
import { compiledPreset } from "./playerSpec";
import {
  DOWNSTREAM_AUDIO_DEFAULT,
  encodeBool,
  encodeGaplessPlayback,
  PLAYBACK_SPEED_DEFAULT,
  PRE_PLAY_EXTRAS_DEFAULT,
  PREF_KEYS,
  parseStillWatchingAfter,
  resolvePreferences,
  resolveSkipIntervals,
  SKIP_INTERVAL_DEFAULT,
  STILL_WATCHING_DEFAULT,
  skipIntervalOverrideKey,
  skipIntervalOverrideValue,
} from "./preferences";

const LONG_FORM = compiledPreset("audio-long-form").skip;
const VIDEO = compiledPreset("video").skip;

describe("resolvePreferences", () => {
  it("defaults every preference to its opt-out posture on an empty list", () => {
    expect(resolvePreferences([])).toEqual({
      autoSkipIntro: false,
      autoSkipRecap: false,
      autoSkipCredits: false,
      autoSkipAd: false,
      recommendOptIn: false,
      reduceMotion: false,
      playbackSpeed: PLAYBACK_SPEED_DEFAULT,
      trimSilence: false,
      gaplessPlayback: true,
      skipBack: SKIP_INTERVAL_DEFAULT,
      skipForward: SKIP_INTERVAL_DEFAULT,
      smartRewind: true,
      downstreamAudio: DOWNSTREAM_AUDIO_DEFAULT,
      stillWatchingAfter: STILL_WATCHING_DEFAULT,
      prePlayEnabled: false,
      prePlayExtras: PRE_PLAY_EXTRAS_DEFAULT,
      hideWatched: false,
      showUnplayedDetails: false,
      offlinePackReclaimWatched: false,
    });
  });

  it("reads the pre-play opt-in and falls back on an unknown extras count", () => {
    const prefs = resolvePreferences([
      { key: PREF_KEYS.prePlayEnabled, value: "on" },
      { key: PREF_KEYS.prePlayExtras, value: " 4 " },
    ]);
    expect(prefs.prePlayEnabled).toBe(true);
    expect(prefs.prePlayExtras).toBe("4");
  });

  it("reads Hide watched only from the on value", () => {
    expect(resolvePreferences([{ key: PREF_KEYS.hideWatched, value: "on" }]).hideWatched).toBe(
      true,
    );
    expect(resolvePreferences([{ key: PREF_KEYS.hideWatched, value: "" }]).hideWatched).toBe(false);
    expect(resolvePreferences([{ key: PREF_KEYS.prePlayExtras, value: "9" }]).prePlayExtras).toBe(
      PRE_PLAY_EXTRAS_DEFAULT,
    );
  });

  it("reads the 'on' boolean convention shared with the server", () => {
    const prefs = resolvePreferences([
      { key: PREF_KEYS.autoSkipIntro, value: "on" },
      { key: PREF_KEYS.autoSkipAd, value: "on" },
      { key: PREF_KEYS.recommendOptIn, value: "on" },
      { key: PREF_KEYS.reduceMotion, value: "on" },
    ]);
    expect(prefs.autoSkipIntro).toBe(true);
    expect(prefs.autoSkipAd).toBe(true);
    expect(prefs.recommendOptIn).toBe(true);
    expect(prefs.reduceMotion).toBe(true);
    expect(prefs.autoSkipRecap).toBe(false);
  });

  it("resolves autoskip.ad on the kind alone, like the other three booleans", () => {
    expect(PREF_KEYS.autoSkipAd).toBe("autoskip.ad");
    expect(resolvePreferences([{ key: PREF_KEYS.autoSkipAd, value: "on" }]).autoSkipAd).toBe(true);
    // `sponsor` is a reserved, non-binding placeholder (ADR-0193 Decision 2): the
    // autoskip.sponsor <- autoskip.ad read-time fallback is a recorded contract
    // only, so no sponsor key exists and none is read.
    expect(Object.values(PREF_KEYS)).not.toContain("autoskip.sponsor");
  });

  it("treats any non-'on' value as false (fail-closed)", () => {
    const prefs = resolvePreferences([
      { key: PREF_KEYS.autoSkipIntro, value: "true" },
      { key: PREF_KEYS.autoSkipRecap, value: "" },
      { key: PREF_KEYS.autoSkipCredits, value: "1" },
      { key: PREF_KEYS.autoSkipAd, value: "yes" },
    ]);
    expect(prefs.autoSkipIntro).toBe(false);
    expect(prefs.autoSkipRecap).toBe(false);
    expect(prefs.autoSkipCredits).toBe(false);
    expect(prefs.autoSkipAd).toBe(false);
  });

  it("accepts a valid playback speed and rejects an invalid one", () => {
    expect(
      resolvePreferences([{ key: PREF_KEYS.playbackSpeedDefault, value: "1.5" }]).playbackSpeed,
    ).toBe("1.5");
    expect(
      resolvePreferences([{ key: PREF_KEYS.playbackSpeedDefault, value: "9" }]).playbackSpeed,
    ).toBe(PLAYBACK_SPEED_DEFAULT);
  });

  it("accepts downstream audio modes and rejects an invalid one", () => {
    expect(
      resolvePreferences([{ key: PREF_KEYS.downstreamAudio, value: "surround" }]).downstreamAudio,
    ).toBe("surround");
    expect(
      resolvePreferences([{ key: PREF_KEYS.downstreamAudio, value: "bogus" }]).downstreamAudio,
    ).toBe(DOWNSTREAM_AUDIO_DEFAULT);
  });

  it("defaults to the Player Spec skip pair and ignores an invalid legacy choice", () => {
    const prefs = resolvePreferences([{ key: PREF_KEYS.skipInterval, value: "99" }]);
    expect(resolveSkipIntervals(prefs, LONG_FORM, "")).toEqual({ skipBack: 15, skipForward: 30 });
    expect(resolveSkipIntervals(prefs, VIDEO, "")).toEqual({ skipBack: 10, skipForward: 10 });
  });

  it("preserves the legacy choice independently in both directions", () => {
    const legacy = { key: PREF_KEYS.skipInterval, value: "45" };
    const resolve = (back?: string, forward?: string) =>
      resolveSkipIntervals(
        resolvePreferences([
          legacy,
          { key: PREF_KEYS.skipBack, value: back ?? "" },
          { key: PREF_KEYS.skipForward, value: forward ?? "" },
        ]),
        LONG_FORM,
        "",
      );
    expect(resolve()).toEqual({ skipBack: 45, skipForward: 45 });
    expect(resolve("10")).toEqual({ skipBack: 10, skipForward: 45 });
    expect(resolve("default", "60")).toEqual({ skipBack: 15, skipForward: 60 });
    expect(resolve("99", "15")).toEqual({ skipBack: 45, skipForward: 15 });
    const explicitlySetTen = resolvePreferences([{ ...legacy, value: "10" }]);
    expect(resolveSkipIntervals(explicitlySetTen, LONG_FORM, "")).toEqual({
      skipBack: 10,
      skipForward: 10,
    });
  });

  it("preserves a collection's existing symmetric override", () => {
    const raw = [
      { key: PREF_KEYS.skipBack, value: "15" },
      { key: PREF_KEYS.skipForward, value: "30" },
      { key: skipIntervalOverrideKey("show/1"), value: "45" },
    ];
    const prefs = resolvePreferences(raw);
    expect(
      resolveSkipIntervals(prefs, LONG_FORM, skipIntervalOverrideValue(raw, "show/1")),
    ).toEqual({
      skipBack: 45,
      skipForward: 45,
    });
    expect(
      resolveSkipIntervals(prefs, LONG_FORM, skipIntervalOverrideValue(raw, "show/2")),
    ).toEqual({
      skipBack: 15,
      skipForward: 30,
    });
  });

  it.each([
    ["off", false],
    ["on", true],
    ["", true],
    ["bad value", true],
  ])("resolves smart rewind value %s", (value, enabled) => {
    expect(resolvePreferences([{ key: PREF_KEYS.smartRewind, value }]).smartRewind).toBe(enabled);
  });

  it.each([
    ["off", false],
    ["on", true],
    ["", true],
    ["bad value", true],
  ])("resolves gapless playback value %s", (value, enabled) => {
    expect(resolvePreferences([{ key: PREF_KEYS.gaplessPlayback, value }]).gaplessPlayback).toBe(
      enabled,
    );
  });
});

describe("parseStillWatchingAfter", () => {
  it("reads 1..10, 'off' as never, and defaults anything else to 3", () => {
    expect(STILL_WATCHING_DEFAULT).toBe(3);
    expect(parseStillWatchingAfter("1")).toBe(1);
    expect(parseStillWatchingAfter("10")).toBe(10);
    expect(parseStillWatchingAfter("off")).toBe(0);
    for (const raw of [
      undefined,
      "",
      "0",
      "11",
      "-1",
      "2.5",
      "on",
      "03x",
      "01",
      " 2",
      "+3",
      " off ",
      "OFF",
    ]) {
      expect(parseStillWatchingAfter(raw)).toBe(STILL_WATCHING_DEFAULT);
    }
  });

  it("resolves the stillwatching.after key", () => {
    expect(
      resolvePreferences([{ key: PREF_KEYS.stillWatchingAfter, value: "off" }]).stillWatchingAfter,
    ).toBe(0);
    expect(PREF_KEYS.stillWatchingAfter).toBe("stillwatching.after");
  });
});

describe("encodeBool", () => {
  it("encodes true as 'on' and false as '' (clear)", () => {
    expect(encodeBool(true)).toBe("on");
    expect(encodeBool(false)).toBe("");
  });
});

describe("encodeGaplessPlayback", () => {
  it("encodes true as '' (clear) and false as 'off'", () => {
    expect(encodeGaplessPlayback(true)).toBe("");
    expect(encodeGaplessPlayback(false)).toBe("off");
  });
});
