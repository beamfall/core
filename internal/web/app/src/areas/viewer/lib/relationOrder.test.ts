import { describe, expect, it } from "vitest";
import type { MediaCredit, SourceItem } from "@/lib/graphql/types";
import {
  creditAttribute,
  creditRoles,
  roleGroups,
  secondsLeft,
  sequenceLabel,
  sequencePosition,
} from "./relationOrder";

const item = (id: string, over: Partial<SourceItem> = {}): SourceItem => ({
  id,
  kind: "media",
  title: id,
  ...over,
});
const credit = (entityID: string, attributes?: Record<string, string>): MediaCredit => ({
  entityID,
  title: entityID,
  kind: "series",
  relation: "contains",
  attributes,
});

describe("creditAttribute", () => {
  it("reads the named attribute from the credit of the given entity only", () => {
    const credits = [credit("other", { sequence: "9" }), credit("s1", { sequence: " 4.5 " })];
    expect(creditAttribute(credits, "s1", "sequence")).toBe("4.5");
    expect(creditAttribute(credits, "s1", "role")).toBe("");
    expect(creditAttribute(credits, "missing", "sequence")).toBe("");
    expect(creditAttribute(undefined, "s1", "sequence")).toBe("");
  });
});

describe("creditRoles", () => {
  it("splits, trims, lower-cases and de-duplicates", () => {
    expect(creditRoles("Author, narrator,,author ")).toEqual(["author", "narrator"]);
    expect(creditRoles("")).toEqual([]);
  });
});

describe("sequenceLabel", () => {
  it("formats numeric sequences for the locale and keeps others as stored", () => {
    expect(sequenceLabel("4.5", "en")).toBe("4.5");
    expect(sequenceLabel("4.5", "fr")).toBe("4,5");
    expect(sequenceLabel("2", "en")).toBe("2");
    expect(sequenceLabel("IV", "en")).toBe("IV");
  });

  it("keeps every stored fraction digit and shows non-decimal sequences as stored", () => {
    expect(sequenceLabel("4.25", "en")).toBe("4.25");
    expect(sequenceLabel("4.125", "de")).toBe("4,125");
    expect(sequenceLabel("4.5555", "en")).toBe("4.5555");
    expect(sequenceLabel("1000", "en")).toBe("1000");
    expect(sequenceLabel("1e3", "en")).toBe("1e3");
    expect(sequenceLabel("0x10", "en")).toBe("0x10");
    expect(sequenceLabel("4a", "en")).toBe("4a");
    expect(sequenceLabel("", "en")).toBe("");
  });

  it("keeps fraction digits past float precision (CORE-3157)", () => {
    expect(sequenceLabel("4.1234567890123456789", "en")).toBe("4.1234567890123456789");
    expect(sequenceLabel("4.1234567890123456789", "de")).toBe("4,1234567890123456789");
    expect(sequenceLabel("4.5", "de")).toBe("4,5");
    expect(sequenceLabel("4.50", "ar-EG")).toBe("٤٫٥٠");
    expect(sequenceLabel("4", "ar-EG")).toBe("٤");
  });

  it("localizes fractions of any length (CORE-3157)", () => {
    const long = "4.123456789012345678901";
    expect(sequenceLabel(long, "de")).toBe("4,123456789012345678901");
    expect(sequenceLabel(`4.${"0".repeat(20)}1`, "ar-EG")).toBe(`٤٫${"٠".repeat(20)}١`);
  });
});

describe("roleGroups", () => {
  it("orders known roles first, other roles by first appearance and unroled Media last", () => {
    const items = [
      item("a"),
      item("b"),
      item("c"),
      item("d"),
      item("e"),
      item("x", { kind: "entity" }),
    ];
    const groups = roleGroups(items, {
      a: ["narrator"],
      b: ["author", "narrator"],
      c: ["editor"],
      e: ["author"],
    });
    expect(groups.map((g) => [g.role, g.items.map((i) => i.id)])).toEqual([
      ["author", ["b", "e"]],
      ["narrator", ["a", "b"]],
      ["editor", ["c"]],
      ["", ["d"]],
    ]);
  });

  it("is empty when no Media carries a role", () => {
    expect(roleGroups([item("a"), item("b")], {})).toEqual([]);
  });
});

describe("secondsLeft", () => {
  it("never goes negative", () => {
    expect(secondsLeft({ positionSeconds: 600, durationSeconds: 3600 })).toBe(3000);
    expect(secondsLeft({ positionSeconds: 4000, durationSeconds: 3600 })).toBe(0);
  });
});

describe("sequencePosition", () => {
  const sequenced = { ...credit("s1", { sequence: "4.5" }), archetype: "container" };
  it("reads the sequencing container of an audio Media only", () => {
    expect(sequencePosition({ mediaClass: "audio", credits: [sequenced] })).toEqual({
      id: "s1",
      title: "s1",
      sequence: "4.5",
    });
    expect(sequencePosition({ mediaClass: "video", credits: [sequenced] })).toBeNull();
    expect(
      sequencePosition({ mediaClass: "audio", credits: [{ ...sequenced, archetype: "person" }] }),
    ).toBeNull();
  });
});
