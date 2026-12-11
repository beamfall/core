import { beforeEach, describe, expect, it, vi } from "vitest";

const graphql = vi.fn();
vi.mock("@/lib/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  graphql: (...args: unknown[]) => graphql(...args),
}));

import type { GenericMediaInfo } from "@/lib/graphql/types";
import { rotateMedia, withRotation } from "./imageViewer";

describe("photo rotate (CORE-2991)", () => {
  beforeEach(() => {
    graphql.mockReset();
  });

  it("stores one clockwise quarter turn and reads back the angle and derivatives", async () => {
    graphql.mockResolvedValue({
      rotateMedia: { id: "m1", rotation: 90, artworkSlots: { poster: "/p?v=2" } },
    });
    await expect(rotateMedia("m1")).resolves.toEqual({
      rotation: 90,
      artworkSlots: { poster: "/p?v=2" },
    });
    expect(graphql).toHaveBeenCalledTimes(1);
    expect(graphql.mock.calls[0][0]).toContain(
      "rotateMedia(mediaID: $mediaID, quarterTurns: $quarterTurns)",
    );
    expect(graphql.mock.calls[0][1]).toEqual({ mediaID: "m1", quarterTurns: 1 });
  });

  it("reads an upright answer, which omits rotation, as 0", async () => {
    graphql.mockResolvedValue({ rotateMedia: { id: "m1" } });
    await expect(rotateMedia("m1")).resolves.toEqual({ rotation: 0, artworkSlots: undefined });
  });

  it("applies the answer to the loaded Media, keeping its slots when the answer has none", () => {
    const media: GenericMediaInfo = {
      id: "m1",
      title: "Beach",
      mediaClass: "image",
      favorited: false,
      artworkSlots: { poster: "/p?v=1" },
    };
    expect(withRotation(media, { rotation: 180, artworkSlots: { poster: "/p?v=3" } })).toEqual({
      ...media,
      rotation: 180,
      artworkSlots: { poster: "/p?v=3" },
    });
    expect(withRotation(media, { rotation: 0 })).toEqual({ ...media, rotation: 0 });
  });
});
