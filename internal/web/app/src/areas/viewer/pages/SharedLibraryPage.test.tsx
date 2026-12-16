import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { compatible, memberKey, resolveBinding } from "@/lib/circleDirectory";
import { grouped, nextPage, usePeerSearch } from "./SharedLibraryPage";

const members = ["A", "B", "C"].map((source, i) => ({
  source,
  id: "lib-" + i,
  title: "Library " + i,
  pluginID: "demo",
}));
describe("shared library bindings", () => {
  it("selects only explicit members across three servers, even when other libraries use the same plugin", () => {
    const binding = { id: "test", name: "Movies", plugin: "demo", keys: members.map(memberKey) };
    expect(compatible(members)).toBe(true);
    expect(
      resolveBinding(binding, [
        ...members,
        { ...members[0], id: "unrelated" },
        { ...members[2], source: "D" },
      ]),
    ).toEqual(members);
    expect(
      resolveBinding(binding, [members[0], { ...members[1], pluginID: "different" }, members[2]]),
    ).toEqual([members[0], members[2]]);
    expect(compatible([members[0], { ...members[1], pluginID: "other" }])).toBe(false);
    expect(compatible([members[0], members[0]])).toBe(false);
  });
  it("merges repeated content IDs across pages and keeps distinct editions, provisional IDs and source rights", () => {
    const hits = members.flatMap((m, i) =>
      ["media-sha256-shared", "media-sha256-" + i, "media-prov-same"].map((id) => ({
        source: m.source,
        item: { id, title: "Example", libraryID: m.id },
        mode: i === 2 ? "browse" : "direct",
        libraryTitle: m.title,
      })),
    );
    const rows = grouped([...hits, hits[0]]);
    expect(rows).toHaveLength(7);
    expect(rows.find((r) => r.length === 3)?.map((h) => [h.source, h.mode])).toEqual([
      ["A", "direct"],
      ["B", "direct"],
      ["C", "browse"],
    ]);
  });
});

it("keeps an independent cursor for a failed peer while other peers load more", () => {
  const first = { items: [], more: true };
  const failed = { items: [], more: false, failed: true };
  expect(nextPage([first, failed], "load")).toBeNull();
  expect(nextPage([first, first], "load")).toBe(2);
  expect(nextPage([first, failed], "retry")).toBe(1);
  expect(nextPage([first, first, first], "retry")).toBeNull();
  expect(nextPage([first, { items: [], more: false }], "load")).toBeNull();
  expect(nextPage([first, first, first], "first")).toBe(0);
});

vi.mock("@/lib/circleDirectory", async (original) => ({
  ...(await original<typeof import("@/lib/circleDirectory")>()),
  enabled: true,
}));

it("keeps the last search visible until a new result arrives", async () => {
  const response = (title: string) =>
    Response.json({
      more: false,
      libraries: { a: { id: "a", title: "Library", pluginID: "demo" } },
      items: [{ id: "one", libraryID: "a", title }],
    });
  let resolveNext!: (response: Response) => void;
  const next = new Promise<Response>((resolve) => {
    resolveNext = resolve;
  });
  const read = vi.fn().mockResolvedValueOnce(response("Before")).mockReturnValueOnce(next);
  vi.stubGlobal("fetch", read);
  try {
    const { result, rerender, unmount } = renderHook((term: string) => usePeerSearch(term), {
      initialProps: "before",
    });
    await waitFor(() => expect(result.current.hits[0]?.item.title).toBe("Before"));
    rerender("after");
    await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
    expect(result.current.pending).toBe(true);
    expect(result.current.stale).toBe(true);
    expect(result.current.hits[0].item.title).toBe("Before");
    resolveNext(response("After"));
    await waitFor(() => expect(result.current.hits[0]?.item.title).toBe("After"));
    expect(result.current.pending).toBe(false);
    expect(result.current.stale).toBe(false);
    act(() => result.current.retry());
    expect(result.current.pending).toBe(true);
    expect(result.current.stale).toBe(false);
    expect(result.current.hits[0].item.title).toBe("After");
    unmount();
  } finally {
    vi.unstubAllGlobals();
  }
});

it("makes a healthy server usable before a slow peer responds", async () => {
  const { peers } = await import("@/lib/circleDirectory");
  peers.push({ ...peers[0], name: "Slow", prefix: "/slow" });
  vi.stubGlobal(
    "fetch",
    vi
      .fn()
      .mockResolvedValueOnce(
        Response.json({
          more: false,
          libraries: { a: { id: "a", title: "Ready" } },
          items: [{ id: "one", libraryID: "a", title: "Ready" }],
        }),
      )
      .mockReturnValueOnce(new Promise(() => {})),
  );
  const { result, unmount } = renderHook(() => usePeerSearch("ready"));
  try {
    await waitFor(() => expect(result.current.hits[0]?.item.title).toBe("Ready"));
    expect(result.current.pending).toBe(true);
    expect(result.current.stale).toBe(false);
  } finally {
    unmount();
    peers.pop();
    vi.unstubAllGlobals();
  }
});
