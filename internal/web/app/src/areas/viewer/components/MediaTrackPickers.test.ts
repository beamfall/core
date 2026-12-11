import { describe, expect, it } from "vitest";
import { versionOptionLabel } from "./MediaTrackPickers";

describe("Version picker option labels (CORE-3082)", () => {
  it("names the resolution once when the label already carries it", () => {
    expect(versionOptionLabel(["1080p", "H264", "1080p", ""])).toBe("1080p · H264");
    expect(versionOptionLabel(["Theatrical 1080p", "H264", "1080p", "HDR10"])).toBe(
      "Theatrical 1080p · H264 · HDR10",
    );
  });

  it("keeps every distinct fact and leaves similar words alone", () => {
    expect(versionOptionLabel(["Director's Cut", "HEVC", "2160p", "HDR10+"])).toBe(
      "Director's Cut · HEVC · 2160p · HDR10+",
    );
    expect(versionOptionLabel(["HDR10", "HEVC", "", "HDR"])).toBe("HDR10 · HEVC · HDR");
  });
});
