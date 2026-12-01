import Hls from "hls.js";
import { describe, expect, it } from "vitest";
import { ABR_UP_SWITCH_FACTOR, hlsConfigFor, startRendition } from "./hlsConfig";

// Advertised out of order on purpose: hls.js orders levels lowest first.
const ladder = [
  { id: "1080p", height: 1080, bandwidth: 8_000_000 },
  { id: "480p", height: 480, bandwidth: 1_500_000 },
  { id: "720p", height: 720, bandwidth: 4_000_000 },
];

describe("startRendition", () => {
  it("starts on the lowest rung when the device declared no bitrate", () => {
    expect(startRendition(ladder)).toEqual({ level: 0, bandwidth: 1_500_000 });
  });

  it("starts on the highest rung within the declared bitrate", () => {
    expect(startRendition(ladder, 5_000_000)).toEqual({ level: 1, bandwidth: 4_000_000 });
    expect(startRendition(ladder, 8_000_000)).toEqual({ level: 2, bandwidth: 8_000_000 });
  });

  it("falls back to the lowest rung when the declared bitrate is below every rung", () => {
    expect(startRendition(ladder, 500_000)).toEqual({ level: 0, bandwidth: 1_500_000 });
  });

  it("gives no hint when no rendition names a bitrate", () => {
    expect(startRendition(undefined)).toBeNull();
    expect(startRendition([{ id: "src" }])).toBeNull();
  });
});

describe("hlsConfigFor", () => {
  it("snapshots the start hint and a conservative up-switch", () => {
    expect(hlsConfigFor(ladder, 5_000_000, 42)).toEqual({
      abrBandWidthUpFactor: ABR_UP_SWITCH_FACTOR,
      abrEwmaDefaultEstimate: Math.ceil(4_000_000 / 0.95),
      startLevel: 1,
      startPosition: 42,
    });
  });

  it("switches up more conservatively than hls.js's default", () => {
    expect(ABR_UP_SWITCH_FACTOR).toBeLessThan(Hls.DefaultConfig.abrBandWidthUpFactor);
  });

  it("seeds an estimate that holds the start rung but not the next one", () => {
    const config = hlsConfigFor(ladder, undefined, 0);
    const estimate = config.abrEwmaDefaultEstimate ?? 0;
    expect(config.startLevel).toBe(0);
    expect(estimate * Hls.DefaultConfig.abrBandWidthFactor).toBeGreaterThanOrEqual(1_500_000);
    expect(estimate * ABR_UP_SWITCH_FACTOR).toBeLessThan(4_000_000);
    expect(config).not.toHaveProperty("startPosition");
  });

  it("leaves hls.js's own start when there is no hint", () => {
    expect(hlsConfigFor(undefined, undefined, 0)).toEqual({
      abrBandWidthUpFactor: ABR_UP_SWITCH_FACTOR,
    });
  });
});
