import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// Control boundaries (buttons, text fields, selects, toggles, segmented controls, tappable chips)
// stroke in the design system's --border-control role: >= 3:1 against the surface (WCAG 1.4.11),
// published since token release 1.5.0. Cards, panels and dividers keep their line token.
const read = (path: string) => readFileSync(join(__dirname, "..", path), "utf8");

const luminance = (hex: string) => {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = Number.parseInt(hex.slice(i, i + 2), 16) / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
const contrast = (a: string, b: string) => {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
};

describe("--border-control", () => {
  const preset = read("styles/tokens-preset.css");
  const value = (name: string) =>
    new RegExp(`--theme-${name}:\\s*(#[0-9a-f]{6});`).exec(preset)?.[1];

  it.each([
    ["dark", "dark-border-control", "dark-bg-surface"],
    ["light", "light-border-control", "light-bg-surface"],
    ["dark high contrast", "dark-border-control-hc", "dark-bg-surface"],
    ["light high contrast", "light-border-control-hc", "light-bg-surface"],
  ])("%s resolves at 3:1 or better on its surface", (_label, control, surface) => {
    const stroke = value(control);
    const ground = value(surface);
    expect(stroke).toBeDefined();
    expect(ground).toBeDefined();
    expect(contrast(stroke as string, ground as string)).toBeGreaterThanOrEqual(3);
  });

  it("the release tokens define it in every theme, high contrast included", () => {
    const tokens = read("styles/tokens.css");
    for (const theme of [
      ".theme-cinema",
      ".theme-workbench",
      ".theme-workbench.dark",
      ".theme-cinema-hc",
      ".theme-workbench-hc",
    ]) {
      const block = new RegExp(`\\n${theme.replaceAll(".", "\\.")} \\{([^}]*)\\}`).exec(tokens);
      expect(block?.[1], theme).toMatch(/--border-control:\s*#[0-9a-f]{6};/);
    }
  });

  it("theme.css maps it per scheme and under prefers-contrast: more", () => {
    const theme = read("styles/theme.css");
    expect(theme).toContain("--border-control: var(--theme-dark-border-control);");
    expect(theme).toContain("--border-control: var(--theme-light-border-control);");
    expect(theme).toContain("--border-control: var(--theme-dark-border-control-hc);");
    expect(theme).toContain("--border-control: var(--theme-light-border-control-hc);");
  });

  it("Tailwind's input border and the shared controls use it", () => {
    expect(read("styles/global.css")).toContain("--color-input: var(--border-control);");
    expect(read("components/ui/switch.tsx")).toContain(
      "data-[state=unchecked]:bg-[var(--border-control)]",
    );
    expect(read("areas/viewer/components/HeaderSearch.tsx")).toContain(
      "rounded-md border border-[var(--border-control)]",
    );
    expect(read("components/chrome/chrome.css")).toMatch(
      /\.bf-chip \{[^}]*border: 1px solid var\(--border-control\)/,
    );
    expect(read("areas/console/Segmented.css")).toMatch(
      /\.segmented \{[^}]*border: 1px solid var\(--border-control\)/,
    );
  });
});
