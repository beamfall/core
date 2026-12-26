import { expect, it, vi } from "vitest";
import { local, type Member } from "@/lib/circleDirectory";
import { DEFAULT_BROWSE_STATE } from "./libraryBrowse";
import { type Copy, compareCopies } from "./sourceCatalog";
import { playbackPages } from "./sourcePlayback";

const owners: Member[] = [local, "Production"].map((source) => ({
  source,
  mode: "direct",
  pluginID: "music",
  id: "lib",
  title: "Music",
}));
const copy = (index: number, value: string): Copy => ({
  source: owners[index].source,
  mode: "direct",
  libraryTitle: "Music",
  item: { title: value, id: value, libraryID: "lib", mediaClass: "audio" },
});
const select = async (items: Copy[]) => items;
it("walks ordered owner pages past the retained browse window", async () => {
  const lists = [Array.from({ length: 143 }, (_, i) => "A" + i), ["Z1", "Z2"]];
  let ctrl = new AbortController();
  let feed: ReturnType<typeof playbackPages> | undefined = playbackPages({
    members: owners,
    limit: 36,
    shuffle: false,
    select: async (items, signal) => {
      signal.throwIfAborted();
      return items;
    },
    compare: compareCopies(DEFAULT_BROWSE_STATE)!,
    read: async (i, n) => ({
      items: lists[i].slice(n, n + 36).map((s) => copy(i, s)),
      more: n + 36 < lists[i].length,
    }),
  });
  const heard: string[] = [];
  while (feed) {
    const page: Awaited<ReturnType<typeof feed>> = await feed(ctrl.signal);
    ctrl.abort();
    ctrl = new AbortController();
    heard.push(...page.items.map((x) => x.item.id));
    feed = page.more;
  }
  expect(heard).toEqual(lists.flat());
});
it("skips isolated and browse-only media, never coalesces colliding source IDs and cancels safely", async () => {
  const same = "media-sha256-1234567890123456";
  const feed = playbackPages({
    members: owners,
    limit: 2,
    shuffle: false,
    select,
    read: async (i, n) => {
      const lone = copy(i, "alone");
      lone.item.playsAlone = true;
      return n === 0
        ? { items: [lone, { ...copy(i, "b"), mode: "browse" }], more: true }
        : { items: [copy(i, "1"), copy(i, same)], more: false };
    },
  });
  const data = await feed(new AbortController().signal);
  expect(data.items.map((h) => h.item.id)).toEqual(["1", same, "1"]);
  expect(data.items[1].source).toBe(local);
  await expect(feed(AbortSignal.abort())).rejects.toThrow();
});

it("orders parts across uneven owner page boundaries", async () => {
  const { compareParts } = await import("./sourcePlayback");
  const parts = [40, 5].map((size, i) =>
    Array.from({ length: size }, (_, n) => {
      const index = n + 1 + (i ? 40 : 0);
      const entry = copy(i, String(index));
      return { ...entry, item: { ...entry.item, index } };
    }),
  );
  const read = playbackPages({
    members: owners,
    limit: 36,
    shuffle: false,
    select,
    compare: compareParts,
    read: async (i, n) => ({ items: parts[i].slice(n, n + 36), more: n + 36 < parts[i].length }),
  });
  const { signal } = new AbortController();
  const first = await read(signal);
  const next = await first.more!(signal);
  expect([...first.items, ...next.items].map((c) => c.item.index)).toEqual(
    Array.from({ length: 45 }, (_, i) => i + 1),
  );
});

it("continues a selected album track across owner pages", async () => {
  const tracks = ["a", "b", "c", "d", "e"].map((id) => copy(1, id));
  const read = playbackPages({
    members: [owners[1]],
    limit: 2,
    shuffle: false,
    from: tracks[2],
    select,
    read: async (_, offset) => ({
      items: tracks.slice(offset, offset + 2),
      more: offset + 2 < tracks.length,
    }),
  });
  const signal = new AbortController().signal;
  const page = await read(signal);
  expect(page.items.map((t) => t.item.id)).toEqual(["c", "d"]);
  expect((await page.more!(signal)).items).toEqual([tracks[4]]);
});
it("can shuffle later album pages into the first batch", async () => {
  const random = vi.spyOn(Math, "random").mockReturnValue(0);
  try {
    const tracks = ["a", "b", "c"].map((id) => copy(0, id));
    const read = playbackPages({
      members: [owners[0]],
      limit: 1,
      shuffle: true,
      select,
      read: async (_, offset) => ({ items: [tracks[offset]], more: offset + 1 < tracks.length }),
    });
    const page = await read(new AbortController().signal);
    expect(page.items.map((t) => t.item.id)).toEqual(["b", "c", "a"]);
  } finally {
    random.mockRestore();
  }
});

it("groups equivalent recordings but starts the explicitly selected file", async () => {
  const left = copy(0, "local"),
    right = copy(1, "peer");
  for (const row of [left, right])
    Object.assign(row.item, { title: "Same", durationSeconds: 150, byline: ["Band"] });
  const sample = "media-sample1-" + "a".repeat(17);
  const read = playbackPages({
    members: owners,
    limit: 2,
    shuffle: false,
    from: right,
    select,
    read: async (i) => ({ items: [i ? right : left, copy(i, sample)], more: false }),
  });
  const page = await read(new AbortController().signal);
  expect(page.items.map((c) => c.item.id)).toEqual(["peer", sample]);
  expect(page.items[0]).toBe(right);
});

it("respects file identity across pages even when only one owner has credits", async () => {
  const id = "media-sha256-" + "c".repeat(64);
  const rich = copy(1, id);
  Object.assign(rich.item, { durationSeconds: 140, byline: ["Singer"] });
  const read = playbackPages({
    members: owners,
    limit: 1,
    shuffle: false,
    select,
    read: async (i, n) => ({ items: i ? [] : [n ? rich : copy(0, id)], more: !i && !n }),
  });
  const signal = new AbortController().signal;
  const page = await read(signal);
  expect(page.items).toHaveLength(1);
  expect((await page.more!(signal)).items).toEqual([]);
});

it("rewinds a shrinking owner without skipping unheard tracks", async () => {
  let rows = ["a", "b", "c", "d", "e"].map((id) => copy(0, id));
  const feed = playbackPages({
    members: [owners[0]],
    limit: 2,
    shuffle: false,
    select,
    read: async (_, n) => ({
      items: rows.slice(n, n + 2),
      more: n + 2 < rows.length,
      total: rows.length,
    }),
  });
  const signal = new AbortController().signal;
  const first = await feed(signal);
  rows = rows.slice(2);
  const second = await first.more!(signal);
  expect(second.items.map((c) => c.item.id)).toEqual(["c", "d"]);
});
