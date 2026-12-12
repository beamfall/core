import { describe, expect, it } from "vitest";
import { isRelativePreviewURL } from "@/lib/artworkCandidate";

describe("isRelativePreviewURL", () => {
  it("accepts the same-origin artwork-candidate path", () => {
    expect(isRelativePreviewURL("/api/media/artwork-candidate/tok/c1")).toBe(true);
  });

  it("rejects absolute, protocol-relative, backslash and other-path URLs", () => {
    for (const value of [
      undefined,
      "",
      "https://elsewhere.example/c.jpg",
      "//elsewhere.example/c.jpg",
      "/\\elsewhere.example/c.jpg",
      "/api/media/other/c1",
      "/api/media/artwork-candidate/../../secret",
    ]) {
      expect(isRelativePreviewURL(value)).toBe(false);
    }
  });
});
