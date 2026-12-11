import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { describe, expect, it } from "vitest";

// Amber is a warning role (--state-warning). Outside the token files a CSS rule
// may not carry a raw amber/gold colour literal, so focus halos, shell glows
// and other chrome derive from tokens (--focus-ring, --accent) instead.
// Reviewed exceptions go here as "file :: selector" with a written reason.
export const ALLOWLIST: Record<string, string> = {};

const SRC = "src";
const RGB_HUE = [28, 65] as const; // HSL degrees: orange through yellow
const OK_HUE = [60, 110] as const; // OKLCH degrees: orange through yellow
const NAMED = /\b(amber|orange|gold|goldenrod|yellow|khaki)\b(?=\s*[;,)])/i;

function cssFiles(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return cssFiles(path);
    return path.endsWith(".css") && !/^tokens.*\.css$/.test(name) ? [path] : [];
  });
}

function hexHue(hex: string): number | null {
  let h = hex.slice(1);
  if (h.length === 3 || h.length === 4) h = [...h].map((c) => c + c).join("");
  if (h.length !== 6 && h.length !== 8) return null;
  const [r, g, b] = [0, 2, 4].map((i) => Number.parseInt(h.slice(i, i + 2), 16) / 255);
  const max = Math.max(r, g, b);
  const min = Math.min(r, g, b);
  if (max - min < 0.12) return null; // grey
  const d = max - min;
  const hue = max === r ? ((g - b) / d) % 6 : max === g ? (b - r) / d + 2 : (r - g) / d + 4;
  return (hue * 60 + 360) % 360;
}

function inAmber(h: number | null, [lo, hi]: readonly [number, number] = RGB_HUE): boolean {
  return h !== null && h >= lo && h <= hi;
}

// Every raw amber colour literal in the CSS text, as the declaration it sits in.
export function amberLiterals(css: string): string[] {
  const found: string[] = [];
  for (const line of css.replace(/\/\*[\s\S]*?\*\//g, "").split("\n")) {
    if (line.includes("var(--") && !/#[0-9a-f]{3,8}\b|oklch\(|hsla?\(|rgba?\(/i.test(line))
      continue;
    for (const m of line.matchAll(/#[0-9a-fA-F]{3,8}\b/g)) {
      if (inAmber(hexHue(m[0]))) found.push(line.trim());
    }
    for (const m of line.matchAll(/\b(?:oklch|lch)\(\s*[\d.]+%?\s+[\d.]+%?\s+([\d.]+)/gi)) {
      if (inAmber(Number(m[1]), OK_HUE)) found.push(line.trim());
    }
    for (const m of line.matchAll(/\bhsla?\(\s*([\d.]+)/gi)) {
      if (inAmber(Number(m[1]))) found.push(line.trim());
    }
    for (const m of line.matchAll(/\brgba?\(\s*(\d+)[\s,]+(\d+)[\s,]+(\d+)/gi)) {
      const hex = `#${[m[1], m[2], m[3]].map((n) => Number(n).toString(16).padStart(2, "0")).join("")}`;
      if (inAmber(hexHue(hex))) found.push(line.trim());
    }
    if (NAMED.test(line) && !line.includes("var(--")) found.push(line.trim());
  }
  return found;
}

describe("amber colour literals", () => {
  it("flags raw amber literals", () => {
    expect(amberLiterals("a { box-shadow: 0 0 0 4px oklch(82% 0.145 92 / 18%); }")).toHaveLength(1);
    expect(amberLiterals("a { color: #e6be68; }")).toHaveLength(1);
    expect(amberLiterals("a { color: rgb(255 176 32); }")).toHaveLength(1);
    expect(amberLiterals("a { color: amber; }")).toHaveLength(1);
    expect(amberLiterals("a { outline: 2px solid var(--focus-ring); }")).toHaveLength(0);
    expect(amberLiterals("a { color: #3a86ff; }")).toHaveLength(0);
  });

  it("appear in no CSS outside the token files", () => {
    const offenders: string[] = [];
    for (const file of cssFiles(SRC)) {
      for (const decl of amberLiterals(readFileSync(file, "utf8"))) {
        const key = `${relative(SRC, file)} :: ${decl}`;
        if (!Object.keys(ALLOWLIST).some((k) => key.startsWith(k))) offenders.push(key);
      }
    }
    expect(offenders).toEqual([]);
  });

  it("keep the Viewer shell and card focus free of amber and glow", () => {
    const css = readFileSync("src/components/chrome/chrome.css", "utf8");
    const rule = (sel: string) => {
      const at = css.indexOf(`\n${sel} {`);
      expect(at, sel).toBeGreaterThanOrEqual(0);
      return css.slice(at, css.indexOf("}", at));
    };
    expect(rule('[data-register="viewer"] .bf-shell')).not.toMatch(
      /gradient|--state-warning|--orange/,
    );
    expect(rule('[data-register="viewer"] .bf-card:focus-visible .bf-poster')).toContain(
      "var(--focus-ring)",
    );
  });
});
