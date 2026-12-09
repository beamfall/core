import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { expect, it } from "vitest";
import { compiledPreset } from "../lib/playerSpec";
import {
  PREF_KEYS,
  resolvePreferences,
  resolveSkipIntervals,
  SKIP_INTERVAL_DEFAULT,
  SKIP_INTERVALS,
  skipIntervalOverrideKey,
} from "../lib/preferences";
import { smartRewindPosition } from "./smartRewind";

const { rewindCases, profilePreferences } = JSON.parse(
  readFileSync(
    resolve(__dirname, "../../../../../../../contracts/listening-playback/v1/fixtures.json"),
    "utf8",
  ),
) as {
  rewindCases: { name: string; pausedMS: number; position: number; want: number }[];
  profilePreferences: Record<string, unknown>;
};

it.each(rewindCases)("$name", ({ pausedMS, position, want }) => {
  expect(smartRewindPosition(position, pausedMS)).toBe(want);
});

it("uses the published preference keys, choices and defaults", () => {
  expect(profilePreferences).toMatchObject({
    skipBackKey: PREF_KEYS.skipBack,
    skipForwardKey: PREF_KEYS.skipForward,
    smartRewindKey: PREF_KEYS.smartRewind,
    legacySkipKey: PREF_KEYS.skipInterval,
    collectionOverridePrefix: skipIntervalOverrideKey(""),
    skipChoices: SKIP_INTERVALS,
    mediaDefaultValue: SKIP_INTERVAL_DEFAULT,
    resumableAudioDefaults: resolveSkipIntervals(
      resolvePreferences([]),
      compiledPreset("audio-long-form").skip,
      "",
    ),
    otherDefaults: resolveSkipIntervals(resolvePreferences([]), compiledPreset("video").skip, ""),
  });
});
