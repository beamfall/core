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

  it("theme.css does not re-override --border-control after @media (prefers-contrast: more)", () => {
    const theme = read("styles/theme.css").replace(/\/\*[\s\S]*?\*\//g, "");
    const hcIndex = theme.indexOf("@media (prefers-contrast: more)");
    expect(hcIndex).toBeGreaterThan(-1);
    const afterHc = theme.slice(hcIndex);
    // Find the closing brace of the @media block (depth returns to 0).
    let depth = 0;
    let mediaEnd = -1;
    for (let i = afterHc.indexOf("{"); i < afterHc.length; i++) {
      if (afterHc[i] === "{") depth++;
      else if (afterHc[i] === "}") {
        depth--;
        if (depth === 0) {
          mediaEnd = i;
          break;
        }
      }
    }
    expect(mediaEnd).toBeGreaterThan(0);
    const outsideAfterHc = afterHc.slice(mediaEnd + 1);
    expect(outsideAfterHc).not.toMatch(/--border-control\s*:/);
    expect(theme).not.toMatch(/--border-control:\s*color-mix\(/);
  });

  it("wires full cinema-hc / workbench-hc overrides under @media (prefers-contrast: more)", () => {
    const theme = read("styles/theme.css");
    const hcIndex = theme.indexOf("@media (prefers-contrast: more)");
    expect(hcIndex).toBeGreaterThan(-1);
    const hcBlock = theme.slice(hcIndex);
    for (const token of [
      "--line:",
      "--border-strong:",
      "--text-muted: var(--text);",
      "--focus-ring:",
      "--focus-ring-width: var(--effect-focus-ring-width);",
      "--focus-ring-style: solid;",
      "--state-direct:",
      "--state-remote:",
      "--state-restricted:",
      "--state-warning:",
      "--state-danger:",
      "--border-control: var(--theme-dark-border-control-hc);",
      "--border-control: var(--theme-light-border-control-hc);",
    ]) {
      expect(hcBlock, token).toContain(token);
    }
  });

  it("wires and uses --accent-fg, --accent-fill, and --danger-ink roles", () => {
    const theme = read("styles/theme.css");
    expect(theme).toContain("--accent-fill: var(--accent);");
    expect(theme).toContain("--accent-fg: var(--accent);");
    expect(theme).toContain("--danger-ink: var(--bg-root);");
    expect(theme).toContain("--accent-fg: var(--accent-on-light);");
    expect(theme).toContain("--danger-ink: var(--bg-raised);");
    expect(theme).toMatch(/--accent-fill:\s*color-mix\(/);

    const globalCss = read("styles/global.css");
    expect(globalCss).toContain("--color-primary: var(--accent-fill);");
    expect(globalCss).toContain("--color-destructive-foreground: var(--danger-ink);");
    expect(globalCss).toContain("var(--focus-ring-width");
    expect(globalCss).toContain("var(--focus-ring-style");
  });

  it("Tailwind's input border and the shared controls use it (including high-contrast fallback)", () => {
    expect(read("styles/global.css")).toContain("--color-input: var(--border-control);");
    expect(read("components/ui/switch.tsx")).toContain(
      "contrast-more:data-[state=unchecked]:bg-[var(--border-control)]",
    );
    expect(read("areas/viewer/components/HeaderSearch.tsx")).toContain(
      "contrast-more:border-[var(--border-control)]",
    );
    expect(read("components/ui/textarea.tsx")).toContain(
      "contrast-more:border-[var(--border-control)]",
    );
    expect(read("components/ui/select.tsx")).toContain(
      "contrast-more:border-[var(--border-control)]",
    );
    expect(read("components/ui/checkbox.tsx")).toContain(
      "contrast-more:border-[var(--border-control)]",
    );
    expect(read("components/chrome/chrome.css")).toMatch(
      /@media \(prefers-contrast: more\)\s*\{[\s\S]*?\.bf-chip[\s\S]*?border-color:\s*var\(--border-control\)/,
    );
    expect(read("components/ui/segmented.css")).toMatch(
      /@media \(prefers-contrast: more\)\s*\{[\s\S]*?\.segmented[\s\S]*?border-color:\s*var\(--border-control\)/,
    );
  });
});

describe("--direct-ink", () => {
  const preset = read("styles/tokens-preset.css");
  const value = (name: string) =>
    new RegExp(`--theme-${name}:\\s*(#[0-9a-f]{6});`).exec(preset)?.[1] as string;

  it.each([
    ["dark", "dark-state-direct", "dark-bg-root"],
    ["light", "light-state-direct", "light-bg-raised"],
  ])("%s text clears 4.5:1 on a state-direct fill", (_label, fill, ink) => {
    expect(contrast(value(ink), value(fill))).toBeGreaterThanOrEqual(4.5);
  });

  it("theme.css maps it per scheme and the culling Picked chip uses it", () => {
    const theme = read("styles/theme.css");
    expect(theme).toContain("--direct-ink: var(--bg-root);");
    expect(theme).toContain("--direct-ink: var(--bg-raised);");
    const view = read("areas/viewer/components/PhotoCullView.tsx");
    expect(view).toContain("bg-[var(--state-direct)] text-[var(--direct-ink)]");
    expect(view).not.toContain("bg-[var(--state-direct)] text-[var(--accent-ink)]");
  });
});
