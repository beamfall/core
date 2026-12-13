import { describe, expect, it, vi } from "vitest";
import { type SearchResultItem, searchResult } from "@/lib/graphql";
import { searchPartyLibraries } from "./HostLive";

vi.mock("@/lib/graphql", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/graphql")>();
  return { ...actual, searchResult: vi.fn() };
});

function hit(id: string, kind: string): SearchResultItem {
  return { id, kind, title: id, libraryID: "karaoke" } as SearchResultItem;
}

describe("searchPartyLibraries", () => {
  it("asks core for the party's Libraries only and keeps media hits", async () => {
    vi.mocked(searchResult).mockResolvedValueOnce({
      mode: "keyword",
      hasMore: false,
      restrictedResultsPresent: false,
      items: [hit("song", "media"), hit("album", "entity")],
    });
    const signal = new AbortController().signal;

    const items = await searchPartyLibraries("lanterns", new Set(["karaoke"]), signal);

    expect(items.map((item) => item.id)).toEqual(["song"]);
    expect(searchResult).toHaveBeenCalledTimes(1);
    expect(searchResult).toHaveBeenCalledWith(
      "lanterns",
      "keyword",
      signal,
      { offset: 0, limit: 50 },
      ["karaoke"],
    );
  });
});
