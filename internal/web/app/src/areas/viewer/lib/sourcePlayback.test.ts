import { expect, it } from "vitest";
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
