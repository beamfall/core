import { beforeEach, expect, it, vi } from "vitest";
import { graphql } from "@/lib/api";
import { combineMedia, reorderParts, splitMedia } from "./mediaParts";

vi.mock("@/lib/api", () => ({ graphql: vi.fn() }));

const result = { batchID: "b-1", kind: "media.parts_edit", affected: 2 };

beforeEach(() => vi.mocked(graphql).mockReset());

it("sends combine, split and reorder with their Part and Media IDs", async () => {
  vi.mocked(graphql).mockResolvedValueOnce({ combineMedia: result });
  await expect(combineMedia("m-1", ["m-2", "m-3"])).resolves.toEqual(result);
  expect(vi.mocked(graphql).mock.calls[0][0]).toContain("combineMedia(");
  expect(vi.mocked(graphql).mock.calls[0][1]).toEqual({
    targetMediaID: "m-1",
    sourceMediaIDs: ["m-2", "m-3"],
  });

  vi.mocked(graphql).mockResolvedValueOnce({ splitMedia: result });
  await expect(splitMedia("m-1", ["fp-2"])).resolves.toEqual(result);
  expect(vi.mocked(graphql).mock.calls[1][1]).toEqual({ mediaID: "m-1", partIDs: ["fp-2"] });

  vi.mocked(graphql).mockResolvedValueOnce({ reorderParts: result });
  await expect(reorderParts("m-1", ["fp-2", "fp-1"])).resolves.toEqual(result);
  expect(vi.mocked(graphql).mock.calls[2][1]).toEqual({
    mediaID: "m-1",
    partIDs: ["fp-2", "fp-1"],
  });
});
