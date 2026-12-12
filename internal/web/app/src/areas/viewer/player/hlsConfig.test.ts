import Hls from "hls.js";
import { describe, expect, it } from "vitest";
import { ABR_UP_FACTOR, BACK_BUFFER_SECONDS, FIRST_BYTE_TIMEOUT_MS, hlsConfig } from "./hlsConfig";

describe("hlsConfig", () => {
  it("switches up more conservatively than hls.js's default", () => {
    expect(Hls.DefaultConfig.abrBandWidthUpFactor).toBe(0.7);
    expect(ABR_UP_FACTOR).toBeLessThan(Hls.DefaultConfig.abrBandWidthUpFactor);
    expect(hlsConfig(0)).toMatchObject({ abrBandWidthUpFactor: ABR_UP_FACTOR });
  });

  it("bounds the back buffer, caps to the player size and outwaits the server start budget", () => {
    const config = hlsConfig(0);
    expect(Hls.DefaultConfig.backBufferLength).toBe(Infinity);
    expect(config.backBufferLength).toBe(BACK_BUFFER_SECONDS);
    expect(config.capLevelToPlayerSize).toBe(true);
    for (const policy of [
      config.fragLoadPolicy,
      config.manifestLoadPolicy,
      config.playlistLoadPolicy,
    ]) {
      expect(policy?.default?.maxTimeToFirstByteMs).toBeGreaterThanOrEqual(FIRST_BYTE_TIMEOUT_MS);
    }
    expect(FIRST_BYTE_TIMEOUT_MS).toBeGreaterThan(8_000);
  });

  it("starts at the resume position", () => {
    expect(hlsConfig(42)).toMatchObject({ abrBandWidthUpFactor: ABR_UP_FACTOR, startPosition: 42 });
  });

  it("follows the server start hint and seeds the estimate from it", () => {
    expect(hlsConfig(0, { level: 2, bandwidth: 6_000_000 })).toMatchObject({
      abrBandWidthUpFactor: ABR_UP_FACTOR,
      startLevel: 2,
      abrEwmaDefaultEstimate: 6_000_000,
    });
    expect(hlsConfig(0, { level: 0 })).toMatchObject({
      abrBandWidthUpFactor: ABR_UP_FACTOR,
      startLevel: 0,
    });
  });

  it("is a config hls.js accepts", () => {
    const hls = new Hls(hlsConfig(10, { level: 1, bandwidth: 3_000_000 }));
    expect(hls.config.abrBandWidthUpFactor).toBe(ABR_UP_FACTOR);
    expect(hls.config.startLevel).toBe(1);
    expect(hls.config.abrEwmaDefaultEstimate).toBe(3_000_000);
    hls.destroy();
  });
});
