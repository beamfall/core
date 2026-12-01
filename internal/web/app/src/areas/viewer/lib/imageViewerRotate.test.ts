import { beforeEach, describe, expect, it, vi } from "vitest";

const graphql = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  graphql: (...args: unknown[]) => graphql(...args),
}));

import { nextRotation, rotateMedia, withRotation } from "./imageViewer";

describe("image rotate (CORE-2991)", () => {
  beforeEach(() => {
    graphql.mockReset();
  });

  it("steps a quarter turn clockwise through the absolute angles", () => {
    expect(nextRotation(undefined)).toBe(90);
    expect(nextRotation(0)).toBe(90);
    expect(nextRotation(90)).toBe(180);
    expect(nextRotation(180)).toBe(270);
    expect(nextRotation(270)).toBe(0);
  });

  it("sends the absolute angle and reads back the stored rotation and poster", async () => {
    graphql.mockResolvedValue({
      rotateMedia: { mediaID: "m1", rotation: 90, artworkVersion: "v2", posterURL: "/p?v=v2" },
    });
    await expect(rotateMedia("m1", 90)).resolves.toEqual({ rotation: 90, posterURL: "/p?v=v2" });
    expect(graphql).toHaveBeenCalledTimes(1);
    expect(graphql.mock.calls[0][0]).toContain("rotateMedia(mediaID: $mediaID, degrees: $degrees)");
    expect(graphql.mock.calls[0][1]).toEqual({ mediaID: "m1", degrees: 90 });
  });

  it("reads an omitted rotation as upright", async () => {
    graphql.mockResolvedValue({ rotateMedia: { mediaID: "m1" } });
    await expect(rotateMedia("m1", 0)).resolves.toEqual({ rotation: 0, posterURL: "" });
  });

  it("surfaces a refused rotate to the caller", async () => {
    graphql.mockRejectedValue(new Error("forbidden"));
    await expect(rotateMedia("m1", 90)).rejects.toThrow("forbidden");
  });

  it("refreshes the poster to the new artwork version and keeps other slots", () => {
    const media = {
      id: "m1",
      title: "Sideways",
      favorited: false,
      mediaClass: "image",
      artworkSlots: { poster: "/p?v=v1", thumb: "/t" },
    } as Parameters<typeof withRotation>[0];
    const next = withRotation(media, { rotation: 90, posterURL: "/p?v=v2" });
    expect(next.rotation).toBe(90);
    expect(next.artworkSlots).toEqual({ poster: "/p?v=v2", thumb: "/t" });
    expect(media.artworkSlots?.poster).toBe("/p?v=v1");
  });

  it("keeps the old slots when the server returns no poster", () => {
    const media = {
      id: "m1",
      title: "",
      favorited: false,
      artworkSlots: { thumb: "/t" },
    } as Parameters<typeof withRotation>[0];
    expect(withRotation(media, { rotation: 180, posterURL: "" }).artworkSlots).toEqual({
      thumb: "/t",
    });
  });
});
