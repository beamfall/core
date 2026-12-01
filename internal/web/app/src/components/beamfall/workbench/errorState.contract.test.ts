import { readdirSync, readFileSync } from "node:fs";
import { dirname, relative, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

// CORE-0060 consumer contract: a shared ErrorState is a load failure, and a
// load failure must offer the screen's own retry. ErrorState still falls back
// to a page reload without one, but that is a last resort; every consumer
// wires `onRetry` so the recovery stays scoped to what failed.

const sourceRoot = resolve(dirname(fileURLToPath(import.meta.url)), "../../..");

function sourceFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = resolve(directory, entry.name);
    if (entry.isDirectory()) return sourceFiles(path);
    if (!entry.name.endsWith(".tsx") || /\.test\.tsx$/.test(entry.name)) return [];
    return [path];
  });
}

/** Every `<ErrorState ... />` element in the source tree, with its location. */
function errorStateUsages(root: string): { where: string; tag: string }[] {
  return sourceFiles(root).flatMap((file) => {
    const text = readFileSync(file, "utf8");
    return [...text.matchAll(/<ErrorState\b[\s\S]*?\/>/g)].map((match) => ({
      where: `${relative(root, file)}:${text.slice(0, match.index).split("\n").length}`,
      tag: match[0],
    }));
  });
}

describe("ErrorState consumer contract", () => {
  it("finds the shared error consumers", () => {
    expect(errorStateUsages(sourceRoot).length).toBeGreaterThan(30);
  });

  it("gives every shared error a contextual recovery action", () => {
    const missing = errorStateUsages(sourceRoot)
      .filter(({ tag }) => !/\bonRetry=/.test(tag))
      .map(({ where }) => where);
    expect(missing).toEqual([]);
  });
});
