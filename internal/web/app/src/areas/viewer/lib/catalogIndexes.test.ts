import { expect, it } from "vitest";
import { local } from "@/lib/circleDirectory";
import { mergeIndexes } from "./catalogIndexes";

const member = { id: "a", source: local, title: "A", pluginID: "test" };
const other = { ...member, id: "b", source: "B" };
it("keeps private collections separate, rejects remote private and trashed entries and preserves original IDs", () => {
  const c = { id: "x", name: "Set", memberCount: 1 };
  const choices = mergeIndexes(
    [member, other].map((m, i) => ({
      member: m,
      directory: {
        collections: [
          { ...c, id: String(i), name: i ? " set " : "Set" },
          { ...c, private: true },
          { ...c, trashedAt: "today" },
        ],
      },
    })),
    "collections",
  );
  expect(choices).toHaveLength(2);
  expect(
    choices.find((c) => c.targets.length === 2)?.targets.map((t) => t.selection.value),
  ).toEqual(["0", "1"]);
  expect(choices.find((c) => c.targets.length === 1)?.targets[0].source).toBe(local);
});
it("merges within one category kind and retains the server spelling", () => {
  const choices = mergeIndexes(
    [member, other].map((m, i) => ({
      member: m,
      directory: { groupings: ["a", "b"].map((kind) => ({ kind, values: [i ? "abc" : "ABC"] })) },
    })),
    "categories",
  );
  expect(choices).toHaveLength(2);
  for (const choice of choices)
    expect(choice.targets.map((t) => t.selection.value)).toEqual(["ABC", "abc"]);
});
