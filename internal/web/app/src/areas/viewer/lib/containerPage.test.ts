import { describe, expect, it } from "vitest";
import type { EntityInfo, SourceItem } from "@/lib/graphql/types";
import {
  ancestorOf,
  confirmedEmptyCopies,
  groupHeading,
  groupSections,
  isRankedShelf,
  itemRuntimeSeconds,
  nextUpName,
  nextUpOrdinal,
  rankShelfItems,
  rowOrdinals,
  siblingContainers,
  similarContainers,
  textOverview,
  withoutItem,
} from "./containerPage";

const entityItem = (id: string, title: string, extra: Partial<SourceItem> = {}): SourceItem => ({
  id,
  kind: "entity",
  title,
  ...extra,
});
const media = (id: string, title: string, subtitle?: string): SourceItem => ({
  id,
  kind: "media",
  title,
  subtitle: subtitle ? { en: subtitle } : undefined,
});

describe("ancestorOf (CORE-2510)", () => {
  const part: EntityInfo = {
    id: "p2",
    kind: "part",
    archetype: "container",
    title: "Part 2",
    fields: [],
    relatedEntities: [
      {
        kind: "maker",
        archetype: "person",
        items: [entityItem("m1", "Maker", { engagement: { totalCount: 50 } })],
      },
      {
        kind: "whole",
        archetype: "container",
        items: [entityItem("w1", "Whole", { engagement: { totalCount: 20 } })],
      },
    ],
  };

  it("finds the larger related container of another kind", () => {
    expect(ancestorOf(part, 10)?.id).toBe("w1");
  });

  it("ignores a same-kind group when its direction is unknown", () => {
    const peer = {
      kind: "part",
      archetype: "container",
      items: [entityItem("p1", "Part 1", { engagement: { totalCount: 30 } })],
    };
    expect(
      ancestorOf({ ...part, relatedEntities: [peer, ...(part.relatedEntities ?? [])] }, 10)?.id,
    ).toBe("w1");
  });

  it("uses relation direction when a child sorts before a same-kind parent", () => {
    const relatedEntities: EntityInfo["relatedEntities"] = [
      {
        kind: "group",
        direction: "child",
        archetype: "container",
        items: [entityItem("g1", "Group", { engagement: { totalCount: 30 } })],
      },
      {
        kind: "part",
        direction: "parent",
        archetype: "container",
        items: [entityItem("p1", "Parent", { engagement: { totalCount: 20 } })],
      },
    ];
    expect(ancestorOf({ ...part, relatedEntities }, 10)?.id).toBe("p1");
  });

  it("finds none without own Media, for a non-container, or when no container is larger", () => {
    expect(ancestorOf(part, 0)).toBeNull();
    expect(ancestorOf({ ...part, archetype: "person" }, 10)).toBeNull();
    expect(ancestorOf(part, 21)).toBeNull();
    expect(ancestorOf(null, 10)).toBeNull();
  });

  it("drops the ancestor from the container groups", () => {
    const groups = withoutItem(part.relatedEntities ?? [], "w1");
    expect(groups.map((group) => group.kind)).toEqual(["maker"]);
    expect(withoutItem(part.relatedEntities ?? [], undefined)).toHaveLength(2);
  });
});

describe("withoutItem", () => {
  it("updates the containing section and drops an empty section", () => {
    const group = {
      kind: "record",
      items: [entityItem("a", "A"), entityItem("b", "B"), entityItem("c", "C")],
      sections: [
        { value: "long", count: 2 },
        { value: "short", count: 1 },
      ],
    };

    const [shorter] = withoutItem([group], "b");
    expect(
      groupSections(shorter, "en").map(({ title, count, items }) => [
        title,
        count,
        items.map((item) => item.id),
      ]),
    ).toEqual([
      ["long", 1, ["a"]],
      ["short", 1, ["c"]],
    ]);
    const [oneSection] = withoutItem([group], "c");
    expect(oneSection.sections).toEqual([{ value: "long", count: 2 }]);
    expect(group.sections.map(({ count }) => count)).toEqual([2, 1]);
  });
});

describe("groupHeading (CORE-2831)", () => {
  it("heads a group with the plugin's plural, then its display name, then the kind", () => {
    const items: SourceItem[] = [];
    expect(
      groupHeading(
        {
          kind: "album",
          kindDisplayName: { en: "Album", fr: "Album" },
          kindPluralDisplayName: { en: "Albums", fr: "Albums (fr)" },
          items,
        },
        "fr",
      ),
    ).toBe("Albums (fr)");
    expect(groupHeading({ kind: "album", kindDisplayName: { en: "Album" }, items }, "en")).toBe(
      "Album",
    );
    expect(groupHeading({ kind: "album", items }, "en")).toBe("album");
  });
});

describe("siblingContainers (CORE-2522)", () => {
  const whole: EntityInfo = {
    id: "w1",
    kind: "whole",
    title: "Whole",
    fields: [],
    relatedEntities: [
      { kind: "maker", items: [entityItem("p1", "Not a part")] },
      {
        kind: "part",
        items: [entityItem("p1", "Part 1"), entityItem("p2", "Part 2"), entityItem("p1", "Part 1")],
      },
    ],
  };

  it("lists the ancestor's Entities of the page's kind in the server's order, each once", () => {
    const siblings = siblingContainers(whole, { id: "p2", kind: "part" });
    expect(siblings?.group.kind).toBe("part");
    expect(siblings?.items.map((item) => item.id)).toEqual(["p1", "p2"]);
  });

  it("offers no switcher for a lone container or an unrelated page", () => {
    const lone: EntityInfo = {
      ...whole,
      relatedEntities: [{ kind: "part", items: [entityItem("p2", "Part 2")] }],
    };
    expect(siblingContainers(lone, { id: "p2", kind: "part" })).toBeNull();
    expect(siblingContainers(whole, { id: "p9", kind: "part" })).toBeNull();
    expect(siblingContainers(null, { id: "p2", kind: "part" })).toBeNull();
  });
});

describe("row ordinals and the On Deck name (CORE-2510)", () => {
  it("keeps each row's own ordinal, without its title or the parts every sibling shares", () => {
    const ordinals = rowOrdinals(
      [
        media("m1", "Countdown", "Show · S1 · E1 · Countdown"),
        media("m2", "Liftoff", "Show · S1 · E2 · Liftoff"),
        media("m3", "No subtitle"),
      ],
      "en",
    );
    expect(ordinals.get("m1")).toBe("E1");
    expect(ordinals.get("m2")).toBe("E2");
    expect(ordinals.get("m3")).toBe("");
  });

  it("keeps a lone subtitle whole apart from the title", () => {
    expect(rowOrdinals([media("m1", "Countdown", "S1 · E1 · Countdown")], "en").get("m1")).toBe(
      "S1 · E1",
    );
  });

  it("names the next child once", () => {
    expect(nextUpName(media("m1", "Countdown", "S1 · E1 · Countdown"), "en")).toBe(
      "S1 · E1 · Countdown",
    );
    expect(nextUpName(media("m1", "Countdown", "S1 · E1"), "en")).toBe("S1 · E1 · Countdown");
    expect(nextUpName(media("m1", "Countdown"), "en")).toBe("Countdown");
  });

  it("recognises a title that already carries its own ordinal", () => {
    const item = media("m1", "S01E01 · Countdown", "S1 · E1 · Countdown");
    expect(nextUpName(item, "en")).toBe("S1 · E1 · Countdown");
    expect(nextUpOrdinal(item, "en")).toBe("S1 E1");
    expect(rowOrdinals([item], "en").get("m1")).toBe("S1 · E1");
  });

  it("reads the runtime from the item, then its engagement, ignoring under a minute", () => {
    expect(itemRuntimeSeconds({ ...media("m", "x"), durationSeconds: 1800 })).toBe(1800);
    expect(itemRuntimeSeconds({ ...media("m", "x"), engagement: { durationSeconds: 600 } })).toBe(
      600,
    );
    expect(itemRuntimeSeconds({ ...media("m", "x"), durationSeconds: 30 })).toBeUndefined();
    expect(itemRuntimeSeconds(media("m", "x"))).toBeUndefined();
  });
});

describe("textOverview (CORE-2522)", () => {
  const long = "A long overview sentence that keeps going. ".repeat(4).trim();
  const fields = [
    { name: "studio", type: "text", value: "North" },
    { name: "overview", type: "text", value: long },
    { name: "year", type: "number", value: "2004" },
  ];

  it("reads the first long free-text field as the overview when there is no summary", () => {
    const split = textOverview("", fields);
    expect(split.overview).toBe(long);
    expect(split.fields.map((field) => field.name)).toEqual(["studio", "year"]);
  });

  it("keeps the builtin summary and short text facts as they are", () => {
    expect(textOverview("Summary.", fields)).toEqual({ overview: "Summary.", fields });
    expect(textOverview("", [fields[0], fields[2]]).overview).toBe("");
  });
});

describe("similarContainers (CORE-2512)", () => {
  const through = (id: string, ids: string[]): EntityInfo => ({
    id,
    kind: "genre",
    title: id,
    fields: [],
    relatedEntities: [
      { kind: "whole", items: ids.map((item) => entityItem(item, item.toUpperCase())) },
      { kind: "film", items: [entityItem("f1", "A film")] },
    ],
  });

  it("ranks same-kind Entities by how many genres, networks and people they share", () => {
    const ranked = similarContainers(
      { id: "self", kind: "whole" },
      [
        through("g1", ["self", "a", "b"]),
        through("g2", ["b", "c", "b"]),
        null,
        through("p1", ["c", "b"]),
      ],
      10,
    );
    expect(ranked.map((item) => item.id)).toEqual(["b", "c", "a"]);
  });

  const poster = (id: string) => ({ poster: `/api/entity/artwork/${id}/poster?v=av1` });

  it("keeps separate populated releases with matching title, year, credits and poster", () => {
    const copy = entityItem("copy", " Same Record ", {
      year: 2022,
      byline: ["Artist"],
      artworkSlots: { poster: "/api/entity/artwork/copy/poster?v=av1" },
      engagement: { remainingCount: 3 },
    });
    const best = entityItem("best", "Same Record", {
      year: 2022,
      byline: ["Artist"],
      artworkSlots: { poster: "/api/entity/artwork/best/poster?v=av1" },
      engagement: { remainingCount: 9 },
    });
    const remake = entityItem("other", "Same Record", { year: 1990 });
    const shared = (id: string, items: SourceItem[]) => ({
      ...through(id, []),
      relatedEntities: [{ kind: "whole", items }],
    });
    expect(
      similarContainers(
        { id: "self", kind: "whole" },
        [shared("g1", [copy, best, remake]), shared("p1", [best])],
        2,
      ),
    ).toEqual([best, copy]);
  });

  it("omits the current ID and confirmed shell but keeps populated namesakes", () => {
    const self = entityItem("self", "One", {
      year: 2022,
      artwork: { poster: "/api/entity/artwork/self/poster?v=av1" },
      engagement: { totalCount: 12 },
    });
    const other = { ...self, id: "other", year: 1990 };
    const namesake = { ...self, id: "namesake", byline: ["Another artist"] };
    const sameYear = {
      ...self,
      id: "different",
      artwork: { poster: "/api/entity/artwork/different/poster?v=av2" },
    };
    const populated = { ...self, id: "copy", artwork: poster("copy") };
    const items = [
      entityItem("shell", "ONE", { artwork: poster("shell") }),
      populated,
      other,
      self,
      namesake,
      sameYear,
    ];
    const shared = { ...through("g", []), relatedEntities: [{ kind: "whole", items }] };
    expect(similarContainers({ ...self, kind: "whole" }, [shared], 4, new Set(["shell"]))).toEqual([
      populated,
      other,
      namesake,
      sameYear,
    ]);
  });

  it("keeps populated namesakes when the year is unknown", () => {
    const self = entityItem("self", "One", {
      artwork: poster("self"),
      byline: ["Artist"],
      engagement: { totalCount: 8 },
    });
    const other = { ...self, id: "other", artwork: poster("other") };
    const remake = { ...other, id: "remake", year: 2020 };
    const items = [self, other, remake];
    const shared = { ...through("g", []), relatedEntities: [{ kind: "whole", items }] };
    expect(similarContainers({ ...self, kind: "whole" }, [shared], 3)).toEqual([other, remake]);
  });

  it("keeps unordered media and cards without a matching poster", () => {
    const full = entityItem("full", "One", {
      artwork: poster("full"),
      engagement: { totalCount: 12 },
    });
    const unordered = entityItem("unordered", "One", {
      mediaClass: "video",
      artwork: poster("unordered"),
    });
    const unknown = entityItem("unknown", "One");
    const items = [full, unordered, unknown];
    const group = { kind: "whole", archetype: "container", items };
    expect(groupSections(group, "en")[0].items).toEqual(items);
    const shared = { ...through("g", []), relatedEntities: [group] };
    expect(similarContainers({ id: "full", kind: "whole" }, [shared], 2)).toEqual([
      unordered,
      unknown,
    ]);
  });

  it("bounds copy checks and stops scheduling reads on navigation", async () => {
    const items = Array.from({ length: 10 }, (_, i) =>
      entityItem(String(i), "One", { artwork: poster(String(i)) }),
    );
    items[0].engagement = { totalCount: 4 };
    const group = { kind: "whole", archetype: "container", items };
    const controller = new AbortController();
    let active = 0;
    let peak = 0;
    let calls = 0;
    const read = async () => {
      calls++;
      peak = Math.max(peak, ++active);
      await Promise.resolve();
      active--;
      return [];
    };
    const detail = async (id: string) => ({ ...through(id, []), relatedEntities: [] });
    const empty = await confirmedEmptyCopies([group], read, detail);
    expect(empty.size).toBe(9);
    expect(peak).toBe(3);
    calls = 0;
    const pending = confirmedEmptyCopies([group], read, detail, controller.signal);
    controller.abort();
    expect((await pending).size).toBe(0);
    expect(calls).toBe(3);
  });

  it("requires successful empty reads and keeps unknown classes and child containers", async () => {
    const items = ["empty", "mixed", "parent", "offline", "full"].map((id) =>
      entityItem(id, "One", { artwork: poster(id) }),
    );
    items[4].engagement = { totalCount: 1 };
    const group = { kind: "whole", archetype: "container", items };
    const empty = await confirmedEmptyCopies(
      [group],
      async (id) => {
        if (id === "offline") throw new Error("offline");
        return id === "mixed" ? [media("m", "Playable")] : [];
      },
      async (id) => ({
        ...through(id, []),
        relatedEntities: id === "parent" ? [group] : [{ ...group, direction: "parent" }],
      }),
    );
    expect([...empty]).toEqual(["empty"]);
    expect(groupSections(group, "en", empty)[0].items).toEqual(items.slice(1));
  });

  it("recognizes an uncredited shell without dropping a different credit", async () => {
    const full = entityItem("full", "One", {
      artwork: poster("full"),
      byline: ["A"],
      engagement: { totalCount: 12 },
    });
    const distinct = entityItem("other", "One", { artwork: poster("other"), byline: ["B"] });
    const items = [entityItem("shell", "One", { artwork: poster("shell") }), full, distinct];
    const group = { kind: "whole", archetype: "container", items };
    const empty = await confirmedEmptyCopies(
      [group],
      async () => [],
      async (id) => ({ ...through(id, []), relatedEntities: [] }),
    );
    expect(groupSections(group, "en", empty)[0].items).toEqual([full, distinct]);
    const shared = { ...through("g", []), relatedEntities: [group] };
    expect(similarContainers({ id: "full", kind: "whole" }, [shared], 2, empty)).toEqual([
      distinct,
    ]);
  });

  it("drops an empty copy on a person page and in Related, keeping the populated card", async () => {
    const full = entityItem("full", "One", {
      artwork: poster("full"),
      year: 2022,
      engagement: { totalCount: 12 },
    });
    const items = [
      entityItem("shell", "One", { artwork: poster("shell") }),
      full,
      entityItem("other", "Two"),
    ];
    const group = { kind: "whole", archetype: "container", items };
    const empty = await confirmedEmptyCopies(
      [group],
      async () => [],
      async (id) => ({ ...through(id, []), relatedEntities: undefined }),
    );
    expect(groupSections(group, "en", empty)[0].items).toEqual([full, items[2]]);
    expect(groupSections({ ...group, items: [items[0]] }, "en", empty)).toEqual([]);
    const split = { ...group, sections: [{ value: "all", count: 3 }] };
    expect(groupSections(split, "en", empty)[0]).toMatchObject({
      count: 2,
      items: [full, items[2]],
    });
    const classified = {
      ...group,
      items: [full, items[0], items[2]],
      sections: [
        { value: "album", count: 1 },
        { value: "", count: 1 },
        { value: "single", count: 1 },
      ],
    };
    expect(groupSections(classified, "en", empty)).toMatchObject([
      { title: "album", count: 1, items: [full] },
      { title: "single", count: 1, items: [items[2]] },
    ]);
    const shared = { ...through("g", []), relatedEntities: [group] };
    expect(similarContainers({ id: "self", kind: "whole" }, [shared], 1, empty)).toEqual([full]);
  });

  it("caps the rail and finds nothing through nothing", () => {
    expect(
      similarContainers({ id: "self", kind: "whole" }, [through("g1", ["a", "b", "c"])], 2),
    ).toHaveLength(2);
    expect(similarContainers({ id: "self", kind: "whole" }, [], 10)).toEqual([]);
  });
});

describe("catalog shelf ranking (CORE-2512)", () => {
  it("ranks only catalog shelves", () => {
    expect(isRankedShelf({ kind: "shelf", source: { kind: "entity-items" } })).toBe(true);
    expect(isRankedShelf({ kind: "shelf", source: { kind: "all-items" } })).toBe(true);
    expect(isRankedShelf({ kind: "shelf", source: { kind: "continue-watching" } })).toBe(false);
    expect(isRankedShelf({ kind: "grid", source: { kind: "entity-items" } })).toBe(false);
  });

  it("puts in-progress first, then unstarted, then finished, newer first, never A-Z", () => {
    const ranked = rankShelfItems([
      entityItem("alpha", "Alpha", {
        year: 2001,
        engagement: { totalCount: 5, remainingCount: 0 },
      }),
      entityItem("bravo", "Bravo", { year: 2010 }),
      entityItem("charlie", "Charlie", { year: 2020 }),
      entityItem("delta", "Delta", {
        year: 1999,
        engagement: { totalCount: 5, remainingCount: 2 },
      }),
      entityItem("echo", "Echo", { engagement: { positionSeconds: 300, durationSeconds: 3000 } }),
    ]);
    expect(ranked.map((item) => item.id)).toEqual(["delta", "echo", "charlie", "bravo", "alpha"]);
  });
});

describe("groupSections (CORE-2769)", () => {
  it("lists no run when every card is a confirmed empty copy (CORE-4899)", () => {
    const group = { kind: "whole", archetype: "container", items: [entityItem("shell", "One")] };
    expect(groupSections(group, "en", new Set(["shell"]))).toEqual([]);
    expect(groupSections(group, "en", new Set(["other"]))).toHaveLength(1);
  });

  const items = ["a", "b", "c", "d"].map((id) => entityItem(id, id.toUpperCase()));
  const base = {
    kind: "record",
    direction: "child" as const,
    kindPluralDisplayName: { en: "Records" },
    items,
  };

  it("lists a group without sections as one run under its heading", () => {
    expect(groupSections(base, "en")).toEqual([{ key: "record:child:a", title: "Records", items }]);
  });

  it("splits a group into its sections in order, titled by display name, then value", () => {
    const sections = groupSections(
      {
        ...base,
        sections: [
          { value: "", count: 1 },
          { value: "long", displayName: { en: "Long Players", fr: "Longs" }, count: 2 },
          { value: "odd", count: 1 },
        ],
      },
      "fr",
    );
    expect(sections.map((s) => [s.key, s.title, s.count, s.items.map((i) => i.id)])).toEqual([
      ["record:child:a", "Records", 1, ["a"]],
      ["record:child:b", "Longs", 2, ["b", "c"]],
      ["record:child:d", "odd", 1, ["d"]],
    ]);
  });

  it("falls back to one run when sections do not cover the items", () => {
    expect(groupSections({ ...base, sections: [{ value: "long", count: 3 }] }, "en")).toHaveLength(
      1,
    );
  });
});
