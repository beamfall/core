import { afterEach, describe, expect, it, vi } from "vitest";
import { setExpectedProfile } from "@/lib/api";
import type { CapabilityProfile } from "./capabilityProfile";
import { readQualityChoice, withQualityCeiling, writeQualityChoice } from "./qualityChoice";

const profile = { client: "web" } as CapabilityProfile;

describe("quality choice (CORE-1971)", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    window.localStorage.clear();
  });

  it("remembers a step and caps later profiles at its bandwidth", () => {
    writeQualityChoice({ id: "720p", maxBitrate: 4_256_000 });
    expect(readQualityChoice()).toEqual({ id: "720p", maxBitrate: 4_256_000 });
    expect(withQualityCeiling(profile)).toEqual({ client: "web", maxStreamingBitrate: 4_256_000 });
  });

  it("forgets the step on Auto and leaves the profile as probed", () => {
    writeQualityChoice({ id: "720p", maxBitrate: 4_256_000 });
    writeQualityChoice(null);
    expect(readQualityChoice()).toBeNull();
    expect(withQualityCeiling(profile)).toBe(profile);
  });

  it.each([
    ["not JSON", "{"],
    ["no id", JSON.stringify({ maxBitrate: 1 })],
    ["zero bitrate", JSON.stringify({ id: "480p", maxBitrate: 0 })],
    ["fractional bitrate", JSON.stringify({ id: "480p", maxBitrate: 1.5 })],
  ])("reads a stored value with %s as Auto", (_name, raw) => {
    window.localStorage.setItem("beamfall.quality", raw);
    expect(readQualityChoice()).toBeNull();
  });

  it("is Auto when storage is unavailable", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("blocked");
    });
    expect(() => writeQualityChoice({ id: "720p", maxBitrate: 4_256_000 })).not.toThrow();
    expect(readQualityChoice()).toBeNull();
    expect(withQualityCeiling(profile)).toBe(profile);
  });
});

describe("quality choice per Profile on this device (CORE-3714)", () => {
  afterEach(() => {
    setExpectedProfile();
    window.localStorage.clear();
  });

  it("keeps each Profile's step apart in the same browser", () => {
    setExpectedProfile("profile-a");
    writeQualityChoice({ id: "720p", maxBitrate: 4_256_000 });
    setExpectedProfile("profile-b");
    expect(readQualityChoice()).toBeNull();
    expect(withQualityCeiling(profile)).toBe(profile);
    writeQualityChoice({ id: "480p", maxBitrate: 1_628_000 });
    setExpectedProfile("profile-a");
    expect(withQualityCeiling(profile)).toEqual({ client: "web", maxStreamingBitrate: 4_256_000 });
    setExpectedProfile("profile-b");
    expect(withQualityCeiling(profile)).toEqual({ client: "web", maxStreamingBitrate: 1_628_000 });
  });

  it("forgets only this Profile's step on Auto", () => {
    setExpectedProfile("profile-a");
    writeQualityChoice({ id: "720p", maxBitrate: 4_256_000 });
    setExpectedProfile("profile-b");
    writeQualityChoice({ id: "480p", maxBitrate: 1_628_000 });
    writeQualityChoice(null);
    expect(readQualityChoice()).toBeNull();
    setExpectedProfile("profile-a");
    expect(readQualityChoice()).toEqual({ id: "720p", maxBitrate: 4_256_000 });
  });

  it("keeps a step stored before Profiles had their own until a Profile picks again", () => {
    window.localStorage.setItem(
      "beamfall.quality",
      JSON.stringify({ id: "720p", maxBitrate: 4_256_000 }),
    );
    setExpectedProfile("profile-a");
    expect(readQualityChoice()).toEqual({ id: "720p", maxBitrate: 4_256_000 });
    writeQualityChoice(null);
    expect(readQualityChoice()).toBeNull();
    expect(window.localStorage.getItem("beamfall.quality")).toBeNull();
    setExpectedProfile("profile-b");
    expect(readQualityChoice()).toBeNull();
  });
});
