import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

const css = readFileSync(resolve("src/components/chrome/chrome.css"), "utf8");

// The body of every rule whose selector (or last selector of a list) is this one.
function rules(selector: string): string[] {
  const bodies: string[] = [];
  for (
    let at = css.indexOf(`\n${selector} {`);
    at >= 0;
    at = css.indexOf(`\n${selector} {`, at + 1)
  ) {
    bodies.push(css.slice(at, css.indexOf("}", at)));
  }
  return bodies;
}

// Forced-colors mode drops box-shadows and fills, so a focus style drawn with
// either must keep an outline (a transparent one shows there in a system color).
describe("chrome focus styles in forced-colors mode", () => {
  it("never removes the outline", () => {
    expect(css).not.toMatch(/outline:\s*(none|0)\b/);
  });

  it.each([".bf-account-item:focus-visible"])("keeps an outline on %s", (selector) => {
    expect(rules(selector).join("\n")).toMatch(/outline:\s*2px solid transparent;/);
  });
});

// CORE-2882: under viewport-fit=cover the phone tab bar must clear the home
// indicator, and everything it would otherwise cover must move up by the same
// inset.
describe("phone tab bar safe-area insets", () => {
  it.each([
    [
      ".bf-tabbar",
      /padding: 0 env\(safe-area-inset-right, 0px\) env\(safe-area-inset-bottom, 0px\)\s+env\(safe-area-inset-left, 0px\);/,
    ],
    [
      ".bf-shell.has-tabbar .bf-content",
      /padding-bottom: calc\(var\(--bf-tabbar-height\) \+ env\(safe-area-inset-bottom, 0px\)\)/,
    ],
    [
      ":root:has(.bf-tabbar) .bf-mini-player",
      /bottom: calc\(var\(--bf-tabbar-height\) \+ env\(safe-area-inset-bottom, 0px\)\)/,
    ],
  ])("%s includes the bottom inset", (selector, pattern) => {
    expect(rules(selector).join("\n")).toMatch(pattern);
  });
});

// CORE-1228: on landscape phones the fixed account menu is taller than the
// viewport, so it must cap its height and scroll to keep Activity and Console
// reachable.
describe("account menu viewport scroll", () => {
  it("caps .bf-account-panel height within the viewport and scrolls", () => {
    const base = rules(".bf-account-panel").join("\n");
    expect(base).toMatch(/overflow-y:\s*auto;/);
    expect(base).toMatch(/max-height:\s*calc\(100dvh - \d+px\);/);

    const phoneRules: string[] = [];
    for (
      let at = css.indexOf("\n  .bf-account-panel {");
      at >= 0;
      at = css.indexOf("\n  .bf-account-panel {", at + 1)
    ) {
      phoneRules.push(css.slice(at, css.indexOf("}", at)));
    }
    const phoneRule = phoneRules.find((rule) => rule.includes("position: fixed;")) ?? "";
    expect(phoneRule).toMatch(/max-height:\s*calc\(100dvh - 68px/);
  });
});

describe("Folders view split", () => {
  // CORE-3853: a wide sidebar can leave the view narrow in a wide window.
  it("stacks the panes while half the view cannot fit one thumbnail card", () => {
    const at = css.indexOf("@container folder-view (max-width: ");
    expect(at).toBeGreaterThan(-1);
    const block = css.slice(at, css.indexOf("\n}\n", at));
    expect(block).toMatch(/\.bf-folder-split\s*\{\s*grid-template-columns:\s*minmax\(0, 1fr\);/);
    expect(block).toMatch(/\.bf-folder-resizer\s*\{\s*display:\s*none;/);
    const stackedUpTo = Number(block.match(/max-width: (\d+)px/)?.[1]);
    const card = Number(css.match(/--bf-grid-wide-min: (\d+)px/)?.[1]);
    // The narrowest side-by-side view, less the 17px handle and two 8px gaps.
    expect((stackedUpTo + 1) / 2 - 33).toBeGreaterThanOrEqual(card);
  });
});

describe("folder list wrapping for reduced motion and touch pointers", () => {
  it("wraps .bf-folder-name instead of animating marquee truncation", () => {
    const marker = "@media (prefers-reduced-motion: reduce), (pointer: coarse) {";
    const at = css.indexOf(marker);
    expect(at).toBeGreaterThan(-1);
    const blockEnd = css.indexOf("\n}\n", at);
    const block = css.slice(at, blockEnd > at ? blockEnd : undefined);
    expect(block).toMatch(/\[data-register="viewer"\]\s+\.bf-folder-name/);
    expect(block).toMatch(/white-space:\s*normal;/);
    expect(block).toMatch(/overflow:\s*visible;/);
    expect(block).toMatch(/text-overflow:\s*clip;/);
    expect(block).toMatch(/overflow-wrap:\s*anywhere;/);
    expect(block).toMatch(/animation:\s*none;/);
  });

  it("provides a wrapping desktop fallback when scroll-driven marquee is unsupported", () => {
    const marker = "@supports not (animation-timeline: scroll(self inline)) {";
    const at = css.indexOf(marker);
    expect(at).toBeGreaterThan(-1);
    const block = css.slice(at, css.indexOf("\n}\n", at));
    expect(block).toMatch(/\.bf-folder:is\(:hover,\s*:focus-visible\)\s+\.bf-folder-name/);
    expect(block).toMatch(/white-space:\s*normal;/);
    expect(block).toMatch(/overflow:\s*visible;/);
    expect(block).toMatch(/text-overflow:\s*clip;/);
    expect(block).toMatch(/overflow-wrap:\s*anywhere;/);
  });

  it("clips .bf-folder-name outside the @container self-style query when scroll-driven marquee is supported", () => {
    const marker = "@supports (animation-timeline: scroll(self inline)) {";
    const at = css.indexOf(marker);
    expect(at).toBeGreaterThan(-1);
    const containerAt = css.indexOf("@container style(--bf-truncated: 1)", at);
    expect(containerAt).toBeGreaterThan(at);
    const beforeContainer = css.slice(at, containerAt);
    expect(beforeContainer).toMatch(
      /\[data-register="viewer"\]\s+\.bf-folder:is\(:hover,\s*:focus-visible\)\s+\.bf-folder-name\s*\{[^}]*text-overflow:\s*clip;/,
    );
  });
});

describe("poster dominantColor backing and 140ms fade-in", () => {
  it("tints .bf-poster[data-dominant-color] with --bf-poster-tint", () => {
    const rule = rules('[data-register="viewer"] .bf-poster[data-dominant-color]').join("\n");
    expect(rule).toMatch(/var\(--bf-poster-tint\)/);
  });

  it("keeps artwork inside the frame on hover", () => {
    const hover = rules('[data-register="viewer"] .bf-card:hover .bf-poster img').join("\n");
    expect(hover).not.toMatch(/scale\(/);
    expect(
      rules('[data-register="viewer"] .bf-related-artwork .bf-card .bf-poster img').join(""),
    ).toContain("object-fit: contain");
  });

  it("fades card poster images from opacity 0 to 1 over 140ms while keeping other posters visible", () => {
    const base = rules('[data-register="viewer"] .bf-poster img').join("\n");
    const unloaded = rules('[data-register="viewer"] .bf-poster img[data-loaded="false"]').join(
      "\n",
    );
    expect(base).toMatch(/opacity:\s*1;/);
    expect(base).toMatch(/opacity\s+140ms/);
    expect(unloaded).toMatch(/opacity:\s*0;/);
    expect(css).toMatch(
      /@media \(prefers-reduced-motion: reduce\)\s*\{[\s\S]*?\[data-register="viewer"\]\s+\.bf-poster img\s*\{[^}]*opacity:\s*1;[^}]*transition:\s*none;/,
    );
  });
});

describe("responsive header layout prevents nav/search overlap", () => {
  it("keeps desktop .bf-area-switch non-shrinking and allows .bf-actions / .bf-search to shrink smoothly", () => {
    const areaSwitch = rules(".bf-area-switch").join("\n");
    expect(areaSwitch).toMatch(/flex-shrink:\s*0;|flex:\s*0 0 auto;/);

    const actions = rules(".bf-actions").join("\n");
    expect(actions).toMatch(/flex:\s*0 1 auto;/);
    expect(actions).toMatch(/min-width:\s*0;/);

    expect(css).toMatch(
      /@media \(min-width:\s*640px\)\s*\{[\s\S]*?\.bf-search\s*\{[^}]*flex:\s*0 1 280px;[^}]*min-width:\s*0;/,
    );
  });

  it("hides .bf-build-label at <=1200px, compacts header/nav at <=1120px, and hides .bf-wordmark at <=960px", () => {
    expect(css).toMatch(
      /@media \(max-width:\s*1200px\)\s*\{[\s\S]*?\.bf-build-label\s*\{[^}]*display:\s*none;/,
    );
    expect(css).toMatch(
      /@media \(max-width:\s*1120px\)\s*\{[\s\S]*?\.bf-header\s*\{[^}]*gap:\s*12px;[^}]*padding-inline:\s*16px;/,
    );
    expect(css).toMatch(
      /@media \(max-width:\s*1120px\)\s*\{[\s\S]*?\.bf-area-link\s*\{[^}]*padding:\s*0 10px;/,
    );
    expect(css).toMatch(
      /@media \(max-width:\s*960px\)\s*\{[\s\S]*?\.bf-wordmark\s*\{[^}]*display:\s*none;/,
    );
    expect(css).toMatch(
      /@media \(min-width:\s*640px\) and \(max-width:\s*960px\)\s*\{[\s\S]*?\.bf-search\s*\{[^}]*flex:\s*0 1 200px;/,
    );
  });
});
