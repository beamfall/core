import { afterEach, expect, it, vi } from "vitest";
import { local, type Member, memberKey } from "@/lib/circleDirectory";
import { DEFAULT_BROWSE_STATE, fetchLibraryItems } from "./libraryBrowse";
import { combineIndexes, coveredPlugins, ownerPage, supportsIndexedBrowse } from "./sourceCatalog";

vi.mock("./libraryBrowse", async (orig) => ({
  ...(await orig<typeof import("./libraryBrowse")>()),
  fetchLibraryItems: vi.fn(),
}));
afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});
it.each(["music", "filmtv", "audiobook"])(
  "uses the same query, visible scope and letters for %s in all three modes",
  async (pluginID) => {
    const members: Member[] = [local, "Production"].map((source) => ({
      source,
      title: "Library",
      id: "a",
      pluginID,
      indexed: true,
    }));
    const page = {
      items: [
        { kind: "media", id: "visible", libraryID: "a", title: "Music" },
        { kind: "media", id: "secret", libraryID: "b", title: "Other" },
        { kind: "media", id: "blocked", libraryID: "a", title: "Blocked", locked: true },
      ],
      total: 12,
      letters: [{ letter: "M", offset: 5, count: 3 }],
      facets: { groupings: [], qualities: [], decades: [2000] },
      dates: [],
    };
    vi.mocked(fetchLibraryItems).mockResolvedValue(page);
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: string) => {
        const params = new URL(input, "http://localhost").searchParams;
        expect(params.get("q")).toBe("first");
        expect(params.get("offset")).toBe("4");
        const opts = JSON.parse(params.get("value")!);
        expect(opts.watch).toBeFalsy();
        expect(opts.minRating).toBeFalsy();
        expect(opts).toMatchObject({
          sort: "title",
          direction: "asc",
          limit: 4,
        });
        return Response.json({ ...page, index: "library", library: "a", plugin: pluginID });
      }),
    );
    for (const owners of [[members[0]], [members[1]], members]) {
      expect(supportsIndexedBrowse(owners)).toBe(true);
      const pages = await Promise.all(
        owners.map((owner) =>
          ownerPage(
            owner,
            {
              starts: {},
              state: { ...DEFAULT_BROWSE_STATE, query: "first", watch: "watched", minRating: 6 },
            },
            4,
            4,
            new AbortController().signal,
          ),
        ),
      );
      expect(pages.flatMap((p) => p.items.map((i) => [i.source, i.item.id]))).toEqual(
        owners.map((m) => [m.source, "visible"]),
      );
      const combined = combineIndexes(owners, pages);
      expect(combined.facets.decades).toEqual([2000]);
      expect(combined.seek(0)).toEqual(Object.fromEntries(owners.map((m) => [memberKey(m), 5])));
    }
    expect(supportsIndexedBrowse([{ ...members[1], indexed: false }])).toBe(false);
  },
);
it("keeps the initial requirement separate from general merge eligibility", () => {
  expect(coveredPlugins).toEqual(["music", "filmtv", "audiobook"]);
});

it("advances only consumed rows on skewed servers", async () => {
  const { mergePage, compareCopies } = await import("./sourceCatalog");
  const page = (titles: string[], more = false) => ({
    more,
    items: titles.map((title) => ({
      item: { title, id: title },
      source: "server",
      libraryTitle: "Library",
    })),
  });
  const compare = compareCopies(DEFAULT_BROWSE_STATE)!;
  const [ten, two] = page(["Track 10", "Track 2"]).items;
  expect(compare(ten, two)).toBeLessThan(0);
  expect(compare({ ...ten, item: { ...ten.item, browseTitleKey: "zzz" } }, two)).toBeGreaterThan(0);
  const z = page(["Z", "ZZ"]);
  const first = mergePage([page(["A", "B"], true), z], [0, 0], 2, 0, compare);
  expect(first.next).toEqual([2, 0]);
  const filtered = page(["A", "Z"]);
  const sparse = {
    ...filtered,
    span: 4,
    items: filtered.items.map((row, i) => ({ ...row, pageOffset: i * 2 + 1 })),
  };
  expect(mergePage([sparse, page(["B"])], [10, 0], 2, 0, compare).next).toEqual([13, 1]);
  expect(mergePage([{ items: [], more: true, span: 4 }, z], [0, 0], 4, 0, compare).next).toEqual([
    4, 0,
  ]);
  const second = mergePage([page(["C"]), z], first.next, 2, 1, compare);
  expect(second.pages.flatMap((p) => p.items.map((c) => c.item.title))).toEqual(["C", "Z"]);
  expect(second.next).toEqual([3, 1]);
});
it("offers owner-only sort keys only when a single owner performs the ordering", async () => {
  const { comparableState, sharedSorts, compareCopies } = await import("./sourceCatalog");
  const added = { ...DEFAULT_BROWSE_STATE, sort: "added" as const, direction: "desc" as const };
  expect(comparableState(added, 1)).toBe(added);
  expect(comparableState(added, 2).sort).toBe("title");
  for (const sort of sharedSorts) expect(compareCopies({ ...added, sort })).toBeTypeOf("function");
});
