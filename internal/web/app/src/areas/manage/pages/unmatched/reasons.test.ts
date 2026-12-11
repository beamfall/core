import { describe, expect, it } from "vitest";
import type { UnmatchedGroup } from "./groups";
import { parseFolderName } from "./groups";
import { groupProblem } from "./reasons";

const t = ((key: string, vars?: Record<string, string>) =>
  `${key}${vars ? JSON.stringify(vars) : ""}`) as unknown as Parameters<typeof groupProblem>[0];

function group(candidateTitle: string): UnmatchedGroup {
  return {
    key: "k",
    pluginID: "p",
    scraperID: "s",
    candidateID: "c",
    candidateTitle,
    reason: "below-threshold",
    confidence: 0.64,
    threshold: 0.75,
    items: [],
  };
}

describe("groupProblem qualifier hint (CORE-4050)", () => {
  it("names the folder's country code when the candidate title lacks it", () => {
    const { hint } = groupProblem(t, group("The Office"), parseFolderName("The Office (US)"));
    expect(hint).toContain("unmatchedHintQualifier");
  });

  it("says nothing about a code the candidate title already carries", () => {
    const { hint } = groupProblem(t, group("The Office (US)"), parseFolderName("The Office (US)"));
    expect(hint).toBe("");
  });

  it("never calls a word of the name a qualifier", () => {
    const { hint } = groupProblem(
      t,
      group("Dogs Behaving (Very) Badly"),
      parseFolderName("Dogs Behaving (Very) Badly"),
    );
    expect(hint).toBe("");
  });
});
