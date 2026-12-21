import { describe, expect, it } from "vitest";
import type { SourceItem } from "@/lib/graphql/types";
import { channelItems } from "./libraryChannelGuide";

describe("Library Channels", () => {
  it("keeps only authorized timed audio and video from the chosen library in feed order", () => {
    const item: SourceItem = {
      id: "one",
      kind: "media",
      libraryID: "library",
      title: "One",
      mediaClass: "video",
      durationSeconds: 30,
    };
    expect(
      channelItems(
        [
          item,
          { ...item, locked: true },
          { ...item, libraryID: "other" },
          { ...item, kind: "entity" },
          { ...item, durationSeconds: 0 },
          { ...item, durationSeconds: undefined },
          { ...item, mediaClass: "image" },
          { ...item, mediaClass: "audio", id: "two", title: "Two" },
        ],
        "library",
      ),
    ).toEqual([
      { id: "one", title: "One", duration: 30 },
      { id: "two", title: "Two", duration: 30 },
    ]);
  });
});

import { fromStored, guideSlots } from "./libraryChannelGuide";

describe("Channel definitions and guide", () => {
  const definition = {
    id: "c",
    name: "Test",
    profileID: "p",
    libraryID: "l",
    repeat: "all",
    ordering: "shuffle",
    sourceExpr: JSON.stringify({
      kind: "all-items",
      entityFilter: { kind: "group", name: "One" },
      seed: "stable",
    }),
  };
  it("restores an exact private grouping and shuffle seed", () => {
    expect(fromStored(definition, "p", "l")).toMatchObject({
      shuffle: true,
      filter: { kind: "group", name: "One" },
      seed: "stable",
    });
    expect(fromStored(definition, "other", "l")).toBeNull();
    expect(fromStored(definition, "p", "other")).toBeNull();
    for (const sourceExpr of [
      "{",
      "null",
      '{"kind":"all-items","fieldFilters":{"x":"y"}}',
      '{"kind":"all-items","entityFilter":{"kind":"group"}}',
    ]) {
      expect(fromStored({ ...definition, sourceExpr }, "p", "l")).toBeNull();
    }
  });
  it("wraps an uneven cycle without duplicating a programme at the right edge", () => {
    const cycle = [
      { id: "a", title: "A", start: 10, end: 40 },
      { id: "b", title: "B", start: 40, end: 50 },
    ];
    expect(guideSlots(cycle, 90).map((s) => [s.id, s.start, s.end])).toEqual([
      ["a", 10, 40],
      ["b", 40, 50],
      ["a", 50, 80],
      ["b", 80, 90],
    ]);
    expect(guideSlots(cycle, 52).at(-1)?.end).toBe(80);
    expect(guideSlots([], 42)).toEqual([]);
  });
});

import type { LibraryFolderPage, LibraryFolderRequest } from "../lib/libraryFolders";
import { folderStations, folderVideos } from "./channelFolders";
import { type Channel, tuneWindow } from "./libraryChannelGuide";

describe("recursive stations", () => {
  const rule: Channel = {
    id: "a",
    custom: true,
    name: "Collection",
    folder: "/a",
    shuffle: false,
    libraryID: "l",
  };
  const video = (id: string): SourceItem => ({
    id,
    kind: "media",
    title: id,
    mediaClass: "video",
    durationSeconds: 100,
  });
  const paths: Record<string, string[]> = {
    "/a": ["/a/one", "/a/two", "/ab/other", "/a/.."],
    "/a/one": ["/a/one/deeper"],
  };
  const data: Record<string, SourceItem[]> = {
    "/a": [video("root"), video("second")],
    "/a/one": [video("child"), { ...video("hidden"), locked: true }],
    "/a/one/deeper": [video("deep"), video("child")],
    "/a/two": [video("sibling"), { ...video("photo"), mediaClass: "image" }],
  };
  async function read({ path, offset }: LibraryFolderRequest): Promise<LibraryFolderPage> {
    const items = data[path];
    return {
      path,
      rootCount: 1,
      crumbs: [],
      folders: (paths[path] ?? []).map((p) => ({
        path: p,
        name: p.split("/").at(-1) ?? "",
        mediaCount: 1,
      })),
      total: items.length,
      items: items.slice(offset, offset + 1),
    };
  }
  const signal = new AbortController().signal;
  it("includes root pages and authorized descendants only once", async () => {
    expect((await folderVideos(rule, signal, read)).map((v) => v.id)).toEqual([
      "root",
      "second",
      "child",
      "sibling",
      "deep",
    ]);
    const unavailable = async (r: LibraryFolderRequest) => ({ ...(await read(r)), path: "/" });
    expect(await folderVideos(rule, signal, unavailable)).toEqual([]);
  });
  it("splits direct children and keeps their descendants separate", async () => {
    const group = { ...rule, split: true };
    const rows = await folderStations(group, signal, read);
    expect(rows.map((r) => r.name)).toEqual(["Collection · one", "Collection · two"]);
    expect((await folderVideos(rows[0], signal, read)).map((v) => v.id)).toEqual(["child", "deep"]);
    expect((await folderVideos(rows[1], signal, read)).map((v) => v.id)).toEqual(["sibling"]);
  });
  it("joins beyond the first 200 entries and rotates across the end", () => {
    const items = Array.from({ length: 201 }, (_, i) => ({
      id: String(i),
      duration: 2,
      title: String(i),
    }));
    const plan = tuneWindow(
      (chunk, ms) => ({
        offset: ms / 1000,
        slots: [{ id: chunk[0].id, title: chunk[0].title, start: 0, end: 2000 }],
      }),
      items,
      401500,
      "a",
    );
    expect(plan?.slots.slice(0, 2).map((s) => s.id)).toEqual(["200", "0"]);
    expect(plan?.offset).toBe(1.5);
    expect(plan?.slots[1].start).toBe(402000);
  });
});

import { vi } from "vitest";
import * as api from "@/lib/api";
import { channels, lineup, saveChannel } from "./libraryChannelGuide";

describe("Profile channel round trip", () => {
  it.each([
    { kind: "folder-tree", rule: { folder: "/Training", split: false } },
    { kind: "folder-stations", rule: { folder: "/Training", split: true } },
    { kind: "all-items", rule: { filter: { kind: "genre", name: "Comedy" } } },
  ])("restores $kind after saving", async ({ kind, rule }) => {
    const signal = new AbortController().signal;
    const request = vi.spyOn(api, "graphql");
    try {
      let stored: Record<string, unknown> = {};
      request
        .mockImplementationOnce(async (_query, variables) => {
          stored = { ...variables, id: "saved", profileID: "me" };
          return { createChannel: stored };
        })
        .mockImplementationOnce(async () => ({ channels: [stored] }));
      const draft = {
        id: "",
        libraryID: "lib",
        name: "Station",
        shuffle: true,
        custom: true,
        seed: "seed",
        ...rule,
      };
      const saved = await saveChannel(draft, "me", signal);
      expect(JSON.parse(String(stored.sourceExpr)).kind).toBe(kind);
      expect(saved).toMatchObject({ ...draft, id: "saved" });
      expect(await channels("lib", "me", signal)).toEqual([saved]);
    } finally {
      request.mockRestore();
    }
  });
});

it("handles a filtered library with no matching titles", async () => {
  const request = vi.spyOn(api, "graphql").mockResolvedValueOnce({ libraryItems: { items: null } });
  try {
    const signal = new AbortController().signal;
    expect(
      await lineup(
        {
          id: "test",
          name: "Test",
          libraryID: "lib",
          custom: true,
          shuffle: true,
          filter: { kind: "genre", name: "Comedy" },
        },
        signal,
      ),
    ).toEqual([]);
    expect(request).toHaveBeenCalledWith(
      expect.stringContaining("ChannelLineup"),
      {
        libraryID: "lib",
        offset: 0,
        groupFilters: { genre: "Comedy" },
        sort: "random",
        seed: "test",
      },
      signal,
    );
  } finally {
    request.mockRestore();
  }
});

import { channelArtwork, programmeColour } from "./channelArtwork";

it("uses wide artwork, protects unplayed stills and colours missing art consistently", () => {
  const item: SourceItem = {
    id: "a",
    title: "A",
    kind: "media",
    mediaClass: "video",
    artworkSlots: { banner: "/wide", thumb: "/still" },
    artwork: { poster: "/poster", dominantColor: "invalid" },
  };
  expect(channelArtwork(item)).toEqual({ image: "/wide?bucket=w320", tint: undefined });
  expect(channelArtwork(item, true).image).toBe("/poster?bucket=w320");
  expect(
    channelArtwork({ ...item, container: { id: "s", title: "S", artwork: { poster: "/parent" } } })
      .image,
  ).toBe("/parent?bucket=w320");
  expect(programmeColour("a")).not.toBe(programmeColour("b"));
});

it("names the show above its episode and keeps the full programme label", () => {
  const item: SourceItem = {
    id: "ep",
    kind: "media",
    title: "S01E01 · Pilot",
    libraryID: "lib",
    durationSeconds: 1260,
    mediaClass: "video",
    container: { id: "series", title: "Example Show" },
  };
  expect(channelItems([item], "lib")[0]).toMatchObject({
    heading: "Example Show",
    subtitle: item.title,
    title: "Example Show · S01E01 · Pilot",
  });
  expect(channelItems([{ ...item, container: undefined }], "lib")[0].title).toBe(item.title);
});

import { choiceKey, orderedLibrary, selectProgrammes } from "./channelProgress";

describe("Programme selection", () => {
  const group = { id: "series", title: "Example" };
  const episode = (n: number): SourceItem => ({
    kind: "media",
    mediaClass: "video",
    libraryID: "lib",
    id: String(n),
    title: "Part " + n,
    durationSeconds: 120,
    sequence: 1,
    index: n,
    container: group,
  });
  const channel: Channel = {
    id: "guide",
    libraryID: "lib",
    name: "Guide",
    custom: false,
    shuffle: false,
  };
  const members = [
    { ...episode(1), engagement: { completed: true } },
    episode(2),
    { ...episode(3), engagement: { positionSeconds: 30, durationSeconds: 120 } },
  ];
  const pick = (children: SourceItem[], keys: string[] = [], source = channel, day = 1) =>
    selectProgrammes(
      channelItems([episode(2), episode(1)], "lib"),
      source,
      new Set(keys),
      new Map([[group.id, children]]),
      channelItems,
      day,
    ).map((item) => item.id);
  it("follows in-progress, then unfinished, independent of page order", () => {
    expect(pick(members)).toEqual(["3"]);
    expect(pick(members.slice(0, 2))).toEqual(["2"]);
    expect(pick(members, [], { ...channel, folder: "/one" })).toEqual([]);
    expect(pick(members, [], { ...channel, filter: { kind: "group", name: "one" } })).toEqual([]);
  });
  it("varies independent choices without changing another container", () => {
    const keys = [choiceKey(group.id)];
    expect(pick(members, [choiceKey("other")])).toEqual(["3"]);
    expect(new Set(pick(members, keys)).size).toBe(2);
    expect(new Set(pick(members, keys, { ...channel, folder: "/one" }))).toEqual(
      new Set(["1", "2"]),
    );
    expect(pick(members, keys, channel, 1)).toEqual(pick(members, keys, channel, 1));
  });
  it.each([true, false])(
    "includes later filtered matches when the first page is locked %s",
    async (locked) => {
      const request = vi
        .spyOn(api, "graphql")
        .mockResolvedValueOnce({
          libraryItems: {
            total: 201,
            items: [
              { ...episode(1), locked },
              ...Array.from({ length: 199 }, (_, i) => ({ ...episode(i + 10), locked: true })),
            ],
          },
        })
        .mockResolvedValueOnce({ libraryItems: { total: 201, items: [episode(2)] } });
      try {
        const result = await lineup(
          { ...channel, custom: true, filter: { kind: "genre", name: "Test" } },
          new AbortController().signal,
          undefined,
          { close: () => {}, load: async () => new Map([[group.id, members.slice(0, 2)]]) },
        );
        expect(result.map((item) => item.id)).toEqual(["2"]);
        expect(request.mock.calls[1][1]).toMatchObject({
          offset: 200,
          groupFilters: { genre: "Test" },
        });
      } finally {
        request.mockRestore();
      }
    },
  );
  it("orders across pages and excludes locked and unrelated children", async () => {
    const read = vi
      .fn()
      .mockResolvedValueOnce([
        episode(3),
        ...Array.from({ length: 199 }, (_, i) => ({ ...episode(i + 10), locked: true })),
      ])
      .mockResolvedValueOnce([episode(1), episode(2), { ...episode(4), libraryID: "other" }]);
    const library = await orderedLibrary("lib", new AbortController().signal, read);
    expect(library.get("series")?.map((row) => row.id)).toEqual(["1", "2", "3"]);
    expect(read.mock.calls[1][1]).toBe(200);
  });
});

import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import * as viewer from "@/lib/graphql/viewer";
import { I18nProvider } from "@/lib/i18n";
import { ChannelChoices } from "./ChannelChoices";

import { recommendations } from "./channelRecommendations";

it("uses local recommendations unless explicitly overridden", () => {
  const entry = { id: "e", title: "Pilot", duration: 100, group: { id: "s", title: "Example" } };
  const recommend = vi.fn(() => ({ independent: true, reason: "standalone" }));
  const key = choiceKey("s");
  expect(
    recommendations([entry, entry], new Map(), "plugin", new Map(), recommend).independent.has(key),
  ).toBe(true);
  expect(recommend).toHaveBeenCalledTimes(1);
  expect(
    recommendations(
      [entry],
      new Map(),
      "plugin",
      new Map([[key, false]]),
      recommend,
    ).independent.has(key),
  ).toBe(false);
  expect(recommendations([entry], new Map(), "", new Map(), recommend).independent.size).toBe(0);
  expect(
    recommendations([entry], new Map(), "", new Map([[key, true]]), recommend).independent.has(key),
  ).toBe(true);
});

it("pins Next Up over an automatic choice and clears only that override", async () => {
  const key = choiceKey("one");
  const save = vi.spyOn(viewer, "setClientPref").mockResolvedValue({ key });
  const changed = vi.fn();
  const groups = new Map([["one", { name: "First", independent: true, reason: "standalone" }]]);
  const other = choiceKey("two");
  const current = new Map([[other, true]]);
  try {
    const view = render(<ChannelChoices groups={groups} overrides={current} changed={changed} />, {
      wrapper: I18nProvider,
    });
    fireEvent.click(screen.getByRole("button", { name: "Episode rules" }));
    fireEvent.click(screen.getByRole("switch", { name: "Any episode for First" }));
    const updated = new Map(current).set(key, false);
    await waitFor(() => expect(changed).toHaveBeenCalledWith(updated));
    expect(save).toHaveBeenCalledWith(key, "off");
    view.rerender(<ChannelChoices groups={groups} overrides={updated} changed={changed} />);
    fireEvent.click(screen.getByRole("button", { name: "Restore Auto for First" }));
    await waitFor(() => expect(changed).toHaveBeenLastCalledWith(current));
    expect(save).toHaveBeenLastCalledWith(key, "");
  } finally {
    cleanup();
    save.mockRestore();
  }
});

it("checks later episodes for continuity evidence", () => {
  const group = { id: "s", title: "Series" };
  const children = Array.from({ length: 42 }, (_, i) => ({
    id: String(i),
    kind: "media",
    title: i === 41 ? "Part 2" : "Title",
  }));
  const recommend = vi.fn((_plugin: string, _title: string, items: string[]) => ({
    independent: !items.some((title) => title.includes("Part 2")),
    reason: "continuity",
  }));
  const result = recommendations(
    [{ group, id: "a", title: "Pilot", duration: 100 }],
    new Map([[group.id, children]]),
    "plugin",
    new Map(),
    recommend,
  );
  expect(result.independent.size).toBe(0);
  expect(recommend.mock.calls[0][2]).toHaveLength(42);
});
