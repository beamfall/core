import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  compatible,
  local,
  memberKey,
  mergedLibraries,
  mergeSuggestions,
  resolveBinding,
} from "@/lib/circleDirectory";
import { mergeContainers } from "../lib/mergedContainers";
import {
  grouped,
  nextPage,
  playbackOptions,
  scopedTracks,
  shelfTargets,
  usePeerSearch,
} from "./SharedLibraryPage";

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
  const deep = [
    { ...failed, number: 1999 },
    { ...first, number: 2000 },
  ];
  expect(nextPage(deep, "retry")).toBe(1999);
  expect(nextPage(deep, "load")).toBeNull();
  expect(nextPage(deep.slice(1), "previous")).toBe(1999);
  expect(nextPage(deep.slice(1), "load")).toBe(2001);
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
it("suggests all compatible library types separately without folding sibling libraries into each other", () => {
  const groups = ["one", "two", "three", "four", "five", "six", "seven"].flatMap((title, index) =>
    ["A", "B"].map((source) => ({
      source,
      title,
      id: title,
      pluginID: index < 2 ? "shared" : "plugin-" + index,
    })),
  );
  const saved = {
    id: "first",
    name: "First",
    plugin: "shared",
    keys: groups.slice(0, 2).map(memberKey),
  };
  expect(mergeSuggestions(groups, [saved]).map((g) => g.map((m) => m.title))).toEqual(
    ["two", "three", "four", "five", "six", "seven"].map((t) => [t, t]),
  );
  expect(mergeSuggestions([groups[0], { ...groups[1], pluginID: "other" }], [])).toEqual([]);
  expect(mergeSuggestions([...groups.slice(0, 2), { ...groups[0], id: "another" }], [])).toEqual(
    [],
  );
});
it("keeps ordered items grouped by container and uses numeric sequence ahead of title", () => {
  const rows = grouped(
    [
      ["Z", 1],
      ["A", 10],
      ["B", 2],
    ].map(([title, index]) => ({
      source: "a",
      libraryTitle: "set",
      item: {
        title: String(title),
        id: String(index),
        mediaClass: "audio",
        index: Number(index),
        container: { id: "set", title: "Set" },
      },
    })),
  );
  expect(rows.map(([h]) => h.item.index)).toEqual([1, 2, 10]);
});
it("derives stable automatic groups without shadowing saved groups or modifying the profile", () => {
  const set = members.map((m, i) => ({ ...m, title: i === 0 ? " Mix " : "mix" }));
  const [group] = mergedLibraries(set, []);
  expect(group.name).toBe("Mix");
  expect(mergedLibraries(set.toReversed(), [])[0].id).toBe(group.id);
  expect(resolveBinding(group, set)).toEqual(set);
  expect(mergedLibraries(set.slice(0, 1), [])).toEqual([]);
  const custom = {
    id: "mine",
    keys: set.slice(0, 2).map(memberKey),
    name: "My picks",
    plugin: "demo",
  };
  const saved = [custom];
  expect(mergedLibraries(set, saved)).toEqual(saved);
  expect(saved[0].keys).toHaveLength(2);
});

it("retains distinct video choices on the same server and across players in one card", () => {
  const hit = (source: string, id: string, durationSeconds: number) => ({
    source,
    libraryTitle: "Library",
    mode: "direct",
    item: {
      id,
      title: "Example",
      year: 2026,
      summary: "Same synopsis",
      mediaClass: "video",
      libraryID: "lib",
      durationSeconds,
    },
  });
  const clip = hit("A", "clip", 180),
    full = hit("A", "feature", 9000),
    other = hit("B", "other", 9000);
  expect(grouped([clip, full, other, clip])).toEqual([[full, other, clip]]);
});

it("pairs sampled copies even with incomplete credits, preserving server rights", () => {
  for (const mediaClass of ["audio", "video"]) {
    const pair = members.slice(0, 2).map((m, i) => ({
      source: m.source,
      libraryTitle: m.title,
      mode: i ? "browse" : "direct",
      item: {
        id: "media-sample1-0123456789abcdef0",
        title: "Example",
        mediaClass,
        byline: i ? undefined : ["Creator"],
        durationSeconds: 3600,
        libraryID: m.id,
      },
    }));
    expect(grouped(pair)).toEqual([pair]);
  }
});
it("requires matching credits for alternate audio and matching series and episode positions for video", () => {
  const a = {
    source: "A",
    libraryTitle: "Example",
    item: {
      id: "one",
      title: "Pilot",
      year: 2020,
      durationSeconds: 100,
      mediaClass: "video",
      container: { id: "p", title: "Parent" },
      sequence: 1,
      index: 1,
      byline: ["Creator"],
    },
  };
  for (const mediaClass of ["audio", "video"]) {
    const x = { ...a, item: { ...a.item, mediaClass } },
      y = { ...a, source: "B", item: { ...x.item, id: "two" } };
    expect(grouped([x, y])).toHaveLength(1);
    for (const diff of [
      { sequence: 2 },
      { index: 2 },
      { year: 2021 },
      { durationSeconds: 101 },
      { container: { id: "q", title: "Other" } },
      ...(mediaClass === "audio" ? [{ byline: ["Other"] }, { byline: [] }] : []),
    ]) {
      expect(grouped([x, { ...y, item: { ...y.item, ...diff } }])).toHaveLength(2);
    }
  }
});

it("uses each declared feed and never treats a category as an unfiltered shelf", () => {
  const section = {
    id: "feed",
    kind: "shelf",
    artworkSlot: "poster",
    title: { en: "Feed" },
    source: { kind: "recently-added" },
  };
  const targets = shelfTargets(
    [
      section,
      {
        ...section,
        id: "filter",
        source: { kind: "all-items", entityFilter: { kind: "group", name: "Example" } },
      },
      { ...section, id: "other", source: { kind: "all-items" } },
    ],
    members,
  );
  expect(targets).toHaveLength(6);
  expect(targets[0].selection).toMatchObject({ index: "shelf", kind: "recently-added" });
  expect(targets[5].selection).toMatchObject({
    index: "categories",
    kind: "group",
    value: "Example",
  });
});
it("keeps different series years distinct and preserves both server parents", () => {
  const entries = members.map((m, i) => ({
    member: { ...m, source: "Development" },
    offset: 0,
    card: { title: i ? "Series" : " SERIES ", year: i === 2 ? 2020 : 1999, id: m.id },
  }));
  const groups = mergeContainers(entries, "container");
  expect(groups).toHaveLength(2);
  expect(groups.map((g) => g.copies.length)).toEqual([2, 1]);
});

it("merges ranked and ordinary grid feeds without mixing role indexes into the track results", () => {
  const spec = {
    id: "rank",
    kind: "shelf",
    title: { en: "Recent" },
    artworkSlot: "poster",
    source: { kind: "recently-played" },
  };
  const targets = shelfTargets(
    [
      spec,
      { ...spec, id: "all", kind: "grid", source: { kind: "all-items" } },
      {
        ...spec,
        id: "credits",
        source: { kind: "entity-items", entityKind: "person", creditRole: "writer" },
      },
    ],
    [{ ...members[0], source: local }, ...members.slice(1)],
  );
  expect(targets[0].source).toBe(local);
  expect(targets.map((m) => m.selection.kind)).toEqual([
    "recently-played",
    "all-items",
    "all-items",
    "all-items",
  ]);
});

it("prefers the nearer equal-quality stream while keeping the long grid representative", () => {
  const item = {
    id: "short",
    mediaClass: "video",
    title: "Sample",
    year: 2026,
    durationSeconds: 5400,
    summary: "Same feature",
  };
  const near = { source: local, libraryTitle: "Films", item };
  const far = {
    source: "External",
    libraryTitle: "Films",
    item: { ...item, id: "long", durationSeconds: 6000 },
  };
  const [row] = grouped([near, far]);
  expect(row).toEqual([far, near]);
  expect(playbackOptions(row, () => "1080p")).toEqual([near, far]);
  expect(playbackOptions(row, (hit) => hit.source)).toEqual([far, near]);
  expect(row[0]).toBe(far);
});

it("keeps shared audio siblings inside the selected server and library", () => {
  const track = (id: string, source: string, libraryID = "a") => ({
    source,
    libraryTitle: "Album",
    item: {
      id,
      title: id,
      mediaClass: "audio",
      libraryID,
      container: { id: "same", title: "Album" },
    },
  });
  const selected = track("first", "peer"),
    next = track("next", "peer");
  expect(
    scopedTracks([selected, track("next", local), track("next", "peer", "b"), next], [selected]),
  ).toEqual([[selected], [next]]);
});
