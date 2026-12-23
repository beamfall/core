import { renderHook, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import type { GenericMediaInfo } from "@/lib/graphql/types";
import { fetchLibraryItems } from "../lib/libraryBrowse";
import { useVideoCopies } from "./VideoCopies";

vi.mock("../lib/libraryBrowse", () => ({
  fetchLibraryItems: vi.fn(),
  DEFAULT_BROWSE_STATE: {},
  LIBRARY_BROWSE_PAGE: 100,
}));
it("finds the active file and alternatives beyond title substring matches", async () => {
  const media = {
    id: "active",
    libraryID: "lib",
    mediaClass: "video",
    title: "It",
    year: 2017,
    summary: "story",
  } as GenericMediaInfo;
  const read = vi.mocked(fetchLibraryItems);
  read
    .mockResolvedValueOnce({
      total: 102,
      items: Array(100).fill({ ...media, id: "other", title: "Item" }),
    } as never)
    .mockResolvedValueOnce({
      total: 102,
      items: [media, { ...media, id: "alt", durationSeconds: 99 }],
    } as never);
  const { result } = renderHook(() => useVideoCopies(media));
  await waitFor(() => expect(result.current?.map((i) => i.id)).toEqual(["alt", "active"]));
  expect(read.mock.calls[1][0].offset).toBe(100);
});
