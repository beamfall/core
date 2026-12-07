import { afterEach, describe, expect, it } from "vitest";
import { getBeamfallHost, isBeamfallAppStoreHost } from "./beamfallHost";

describe("beamfallHost", () => {
  afterEach(() => {
    delete window.beamfallHost;
  });

  it("identifies iPad App Store Manager hosts", () => {
    window.beamfallHost = {
      kind: "apple-manager",
      platform: "ipad",
      clientClass: "ipad-manager-app-store",
    };

    expect(getBeamfallHost()).toEqual({
      kind: "apple-manager",
      platform: "ipad",
      clientClass: "ipad-manager-app-store",
    });
    expect(isBeamfallAppStoreHost()).toBe(true);
  });

  it("does not treat direct macOS Manager hosts as App Store hosts", () => {
    window.beamfallHost = {
      kind: "apple-manager",
      platform: "macos",
      clientClass: "apple-manager-macos-direct",
    };

    expect(getBeamfallHost()?.clientClass).toBe("apple-manager-macos-direct");
    expect(isBeamfallAppStoreHost()).toBe(false);
  });

  it("returns undefined and false when no native host bridge is present", () => {
    delete window.beamfallHost;

    expect(getBeamfallHost()).toBeUndefined();
    expect(isBeamfallAppStoreHost()).toBe(false);
  });
});
