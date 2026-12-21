import { renderHook, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { indexedPage, readRemote } from "./catalogIndexes";
import { useContainers, useRelatedAlbums } from "./mergedContainers";

vi.mock("./catalogIndexes", () => ({ indexedPage: vi.fn(), readRemote: vi.fn() }));
const members = ["a", "b"].map((id) => ({
  id,
  source: "Production",
  title: id,
  pluginID: "music",
}));
function useResults(term: string, parent: string | null = null, part: string | null = null) {
  const directory = useContainers("artist", members, parent, part, "", [], term, true);
  const albums = useRelatedAlbums(directory);
  return { directory, albums };
}
it("uses the matched artist for tracks and keeps only albums with visible media", async () => {
  vi.mocked(readRemote).mockImplementation(async (member, _index, _signal, params) => ({
    search: params?.q,
    cards: params?.value
      ? [
          { id: "empty", title: "Empty" },
          { id: "release", title: "Record" },
        ]
      : [{ id: "artist-" + member.id, title: "Oasis" }],
    more: false,
  }));
  vi.mocked(indexedPage).mockImplementation(async (member) => ({
    items:
      member.selection.part === "release"
        ? [
            {
              item: { id: "t", title: "Title", kind: "media", libraryID: member.id },
              mode: undefined,
              source: member.source,
              libraryTitle: member.title,
            },
          ]
        : [],
    more: false,
    folders: undefined,
  }));
  const { result, rerender, unmount } = renderHook(
    ({ term, parent, part }: { term: string; parent: string | null; part: string | null }) =>
      useResults(term, parent, part),
    { initialProps: { term: "oAsIs", parent: null as string | null, part: null as string | null } },
  );
  try {
    await waitFor(() =>
      expect(result.current.albums.items.map((a) => a.title)).toEqual(["Record"]),
    );
    const { directory } = result.current;
    expect(directory.targets.map((m) => m.selection.part)).toEqual(["artist-a", "artist-b"]);
    expect(directory.match?.title).toBe("Oasis");
    expect(result.current.albums.items[0].targets).toHaveLength(2);
    rerender({ term: "oAsIs", parent: directory.match!.key, part: "record" });
    await waitFor(() =>
      expect(result.current.directory.targets.map((m) => m.selection.part)).toEqual([
        "release",
        "release",
      ]),
    );
    for (const term of ["oAsIs", "oa", ""]) {
      rerender({ term, parent: null, part: null });
      await waitFor(() => expect(result.current.directory.pending).toBe(false));
      expect(result.current.directory.targets).toHaveLength(term === "oAsIs" ? 2 : 0);
      if (term !== "oAsIs") expect(result.current.albums.items).toEqual([]);
    }
  } finally {
    unmount();
  }
});
it("does not expand ambiguous same-name artists in one library", async () => {
  vi.mocked(readRemote).mockResolvedValue({
    search: "oasis",
    cards: [
      { id: "one", title: "Oasis" },
      { id: "two", title: "Oasis" },
    ],
  });
  const { result, unmount } = renderHook(() => useResults("oasis"));
  try {
    await waitFor(() => expect(result.current.directory.pending).toBe(false));
    expect(result.current.directory.groups[0]?.copies).toHaveLength(4);
    expect(result.current.directory.match).toBeUndefined();
    expect(result.current.directory.targets).toEqual([]);
  } finally {
    unmount();
  }
});
