import { describe, expect, it } from "vitest";
import { compatible, memberKey, resolveBinding } from "@/lib/circleDirectory";
import { grouped, nextPage } from "./SharedLibraryPage";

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
