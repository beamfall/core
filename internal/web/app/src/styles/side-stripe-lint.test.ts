import { readdirSync, readFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// The canon bans a side stripe: a border on one side of a card or row wider
// than 1px (CWEB-15). Status reads as a tinted surface plus an icon, or a
// 1px full border. Reviewed exceptions go here as "file :: declaration" with
// a written reason.
export const ALLOWLIST: Record<string, string> = {
  "src/areas/console/console.css :: border-right: 2px":
    "the nav summary chevron is two 2px borders of an 8px rotated square, not a card edge",
};

function files(dir: string, ext: RegExp): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return files(path, ext);
    return ext.test(name) && !/\.test\./.test(name) ? [path] : [];
  });
}

const SIDE = /\bborder-(?:left|right|inline-start|inline-end)(?:-width)?\s*:\s*([\d.]+)px/g;
const TW = /\bborder-[lrse]-(?:[2-9]|\d{2,}|\[[2-9]px\])\b/;

export function sideStripes(text: string, isCss: boolean): string[] {
  const out: string[] = [];
  const body = isCss ? text.replace(/\/\*[\s\S]*?\*\//g, "") : text;
  if (isCss) {
    for (const m of body.matchAll(SIDE)) if (Number(m[1]) > 1) out.push(m[0]);
  } else {
    for (const line of body.split("\n")) if (TW.test(line)) out.push(line.trim());
  }
  return out;
}

describe("side stripes", () => {
  it("detects wide side borders and ignores 1px hairlines", () => {
    expect(sideStripes("a { border-left: 3px solid red; }", true)).toHaveLength(1);
    expect(sideStripes("a { border-inline-start: 4px solid; }", true)).toHaveLength(1);
    expect(sideStripes("a { border-left: 1px solid red; }", true)).toHaveLength(0);
    expect(sideStripes("a { border-left: 0; }", true)).toHaveLength(0);
    expect(sideStripes('<div className="border-l-4 p-2" />', false)).toHaveLength(1);
    expect(sideStripes('<div className="border-l p-2" />', false)).toHaveLength(0);
  });

  it("keeps CSS and TSX free of side stripes wider than 1px", () => {
    const hits: string[] = [];
    for (const [ext, isCss] of [
      [/\.css$/, true],
      [/\.tsx$/, false],
    ] as const) {
      for (const path of files("src", ext)) {
        for (const hit of sideStripes(readFileSync(path, "utf8"), isCss)) {
          if (!ALLOWLIST[`${path} :: ${hit}`]) hits.push(`${path} :: ${hit}`);
        }
      }
    }
    expect(hits).toEqual([]);
  });
});
