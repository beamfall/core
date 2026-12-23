import { act, renderHook, waitFor } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { local } from "@/lib/circleDirectory";
import { trimPages } from "./browseWindow";
import { fetchLibraryEntities } from "./libraryViews";
import { useContainers } from "./mergedContainers";

vi.mock("./libraryViews", () => ({ fetchLibraryEntities: vi.fn() }));
it("keeps a bounded range during a full 300,000-track traversal", () => {
  const cache = new Map<number, number>();
  const stale = new Set<number>();
  for (let i = 0; i < 3000; i++) {
    cache.set(i, i);
    stale.add(i);
    trimPages(cache, i, i, stale);
    expect(cache.size).toBeLessThanOrEqual(2);
  }
  expect([...stale]).toEqual([2998, 2999]);
});
it("fetches one artist page per source per step, including backwards", async () => {
  const members = ["a", "b"].map((id) => ({ source: local, id, title: id, pluginID: null }));
  const fetch = vi.mocked(fetchLibraryEntities);
  fetch.mockImplementation(async ({ offset, limit }) => ({
    total: 300000,
    kind: "artist",
    kinds: [],
    childKinds: [],
    letters: [],
    items: Array.from({ length: limit }, (_, i) => ({
      id: "artist-" + (i + offset),
      title: "Artist " + (i + offset),
      kind: "entity",
      childCount: 0,
      childCounts: [],
      mediaCount: 1,
      parents: [],
    })),
  }));
  const { result, unmount } = renderHook(() => useContainers("artist", members, null, null));
  try {
    await waitFor(() => expect(result.current.pending).toBe(false));
    for (let i = 1; i <= 4; i++) {
      act(() => result.current.load());
      await waitFor(() => expect(result.current.pending).toBe(false));
      expect(result.current.groups.length).toBe(Math.min(3, i + 1) * 36);
      expect(result.current.groups[0].copies).toHaveLength(2);
    }
    expect(result.current.earlier).toBe(true);
    act(() => result.current.previous());
    await waitFor(() => expect(result.current.groups[0].title).toBe("Artist 36"));
    for (const member of members)
      expect(
        fetch.mock.calls.filter(([r]) => r.libraryID === member.id).map(([r]) => r.offset),
      ).toEqual([0, 36, 72, 108, 144, 36]);
  } finally {
    unmount();
  }
});

it("searches beyond the loaded artist page and resets each server offset", async () => {
  const members = ["a", "b"].map((id) => ({ source: local, id, title: id, pluginID: null }));
  const fetch = vi.mocked(fetchLibraryEntities);
  fetch.mockClear();
  fetch.mockImplementation(async ({ offset, state }) => ({
    total: state?.query ? 1 : 300000,
    kind: "artist",
    kinds: [],
    childKinds: [],
    letters: [],
    items: [
      {
        id: "artist-" + offset,
        title: state?.query === "oasis" ? "Oasis" : "Artist " + offset,
        kind: "entity",
        childCount: 0,
        childCounts: [],
        mediaCount: 1,
        parents: [],
      },
    ],
  }));
  const { result, rerender, unmount } = renderHook(
    (term: string) => useContainers("artist", members, null, null, "", [], term),
    { initialProps: "" },
  );
  try {
    await waitFor(() => expect(result.current.pending).toBe(false));
    act(() => result.current.load());
    await waitFor(() =>
      expect(result.current.earlier || result.current.groups.length === 2).toBe(true),
    );
    rerender("oasis");
    await waitFor(() => expect(result.current.groups[0]?.title).toBe("Oasis"));
    expect(result.current.groups[0].copies).toHaveLength(2);
    expect(result.current.more).toBe(false);
    expect(
      fetch.mock.calls.slice(-2).map(([r]) => [r.libraryID, r.offset, r.state?.query]),
    ).toEqual([
      ["a", 0, "oasis"],
      ["b", 0, "oasis"],
    ]);
    rerender("");
    await waitFor(() => expect(result.current.groups[0]?.title).toBe("Artist 0"));
  } finally {
    unmount();
  }
});
