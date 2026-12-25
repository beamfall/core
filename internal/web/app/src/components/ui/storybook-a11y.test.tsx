import "@testing-library/jest-dom/vitest";
import { readdirSync, readFileSync } from "node:fs";
import { basename, join, relative, resolve } from "node:path";
import { composeStories, type Meta, type ReactRenderer } from "@storybook/react-vite";
import { act, cleanup, render } from "@testing-library/react";
import type { ComposedStoryFn, Store_CSFExports } from "storybook/internal/types";
import { afterEach, describe, expect, it, vi } from "vitest";
import { resetRescansForTest } from "@/components/beamfall/LibraryRescan";
import { expectNoAxeViolations, expectNoPositiveTabindex } from "@/test/axe";
import preview from "../../../.storybook/preview";

type StoryModule = Store_CSFExports<ReactRenderer> & {
  default: Meta;
};

const storyModules = import.meta.glob<StoryModule>("../../**/*.stories.tsx", {
  eager: true,
});

afterEach(() => {
  cleanup();
  // The rescan story starts a poll that would outlive this file's document.
  resetRescansForTest();
  vi.restoreAllMocks();
});

function ensureJsdomInteractionApis(): void {
  if (typeof Element !== "undefined") {
    if (typeof Element.prototype.scrollIntoView !== "function") {
      Element.prototype.scrollIntoView = () => {};
    }
    if (typeof Element.prototype.hasPointerCapture !== "function") {
      Element.prototype.hasPointerCapture = () => false;
    }
    if (typeof Element.prototype.setPointerCapture !== "function") {
      Element.prototype.setPointerCapture = () => {};
    }
    if (typeof Element.prototype.releasePointerCapture !== "function") {
      Element.prototype.releasePointerCapture = () => {};
    }
  }
}

ensureJsdomInteractionApis();

type ComposedStory = ComposedStoryFn<ReactRenderer>;

async function assertStoryAccessibleAndInteractive(
  Story: ComposedStory,
  silenceConsoleError = false,
): Promise<void> {
  if (silenceConsoleError) {
    vi.spyOn(console, "error").mockImplementation(() => {});
  }
  const { container } = render(<Story />);
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  if (Story.play) {
    await Story.play({ canvasElement: container });
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 0));
    });
  }
  expectNoPositiveTabindex(container);
  await expectNoAxeViolations(container);
}

const sourceRoot = resolve(import.meta.dirname, "../..");

function toSourceRelPath(globPath: string): string {
  const rel = relative(sourceRoot, resolve(import.meta.dirname, globPath)).replaceAll("\\", "/");
  return `src/${rel}`;
}

function moduleLabel(globPath: string, mod: StoryModule): string {
  const relPath = toSourceRelPath(globPath);
  const title = mod.default?.title ?? basename(relPath, ".stories.tsx");
  return `${title} (${relPath})`;
}

const discoveredModules = Object.entries(storyModules)
  .map(([globPath, mod]) => ({
    globPath,
    relPath: toSourceRelPath(globPath),
    label: moduleLabel(globPath, mod),
    stories: Object.entries(composeStories(mod, preview)) as [string, ComposedStory][],
  }))
  .sort((a, b) => (a.relPath < b.relPath ? -1 : a.relPath > b.relPath ? 1 : 0));

describe("Storybook play() & accessibility (axe-core)", () => {
  it("auto-discovers every *.stories.tsx file on disk", () => {
    const onDisk = collectStoryFiles(sourceRoot)
      .map((fullPath) => `src/${relative(sourceRoot, fullPath).replaceAll("\\", "/")}`)
      .sort();
    expect(discoveredModules.map((m) => m.relPath)).toEqual(onDisk);
  });

  for (const mod of discoveredModules) {
    describe(mod.label, () => {
      it.each(mod.stories)(
        "%s passes play(), axe-core, and tabindex checks",
        async (name, Story) => {
          await assertStoryAccessibleAndInteractive(Story, name === "ErrorBoundaryFallback");
        },
      );
    });
  }
});

function collectStoryFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const fullPath = join(directory, entry.name);
    if (entry.isDirectory()) return collectStoryFiles(fullPath);
    return /\.stories\.tsx?$/.test(entry.name) ? [fullPath] : [];
  });
}

function collectComponentModules(tierDir: "ui" | "layout"): string[] {
  const dir = join(sourceRoot, "components", tierDir);
  return readdirSync(dir, { withFileTypes: true })
    .filter(
      (entry) =>
        entry.isFile() &&
        entry.name.endsWith(".tsx") &&
        !/\.(?:test|spec|stories)\.tsx$/.test(entry.name),
    )
    .map((entry) => join(dir, entry.name))
    .sort();
}

function exportedComponentSymbols(source: string): string[] {
  const symbols = new Set<string>();
  for (const match of source.matchAll(
    /\bexport\s+(?:function|const|class)\s+([A-Z][A-Za-z0-9_]*)/g,
  )) {
    symbols.add(match[1]);
  }
  for (const match of source.matchAll(/\bexport\s*\{([^}]+)\}/g)) {
    const body = match[1];
    for (const part of body.split(",")) {
      const cleaned = part.trim().replace(/^type\s+/, "");
      const alias = cleaned
        .split(/\s+as\s+/)
        .pop()
        ?.trim();
      if (alias && /^[A-Z][A-Za-z0-9_]*$/.test(alias)) {
        symbols.add(alias);
      }
    }
  }
  return [...symbols];
}

function isModuleCoveredByStories(
  modulePath: string,
  tierDir: "ui" | "layout",
  storyContents: readonly { path: string; content: string }[],
): boolean {
  const stem = basename(modulePath, ".tsx");
  const exportsList = exportedComponentSymbols(readFileSync(modulePath, "utf8"));
  const directImportRe = new RegExp(
    `from\\s+["'](?:\\./|\\.\\./${tierDir}/|@/components/${tierDir}/)${stem}["']`,
  );

  return storyContents.some(({ content }) => {
    if (directImportRe.test(content)) return true;
    if (exportsList.length === 0) return false;
    const barrelImportRe = new RegExp(`from\\s+["'](?:\\./index|@/components/${tierDir})["']`);
    if (!barrelImportRe.test(content)) return false;
    return exportsList.some((sym) => new RegExp(`\\b${sym}\\b`).test(content));
  });
}

describe("Storybook core element coverage guard", () => {
  it("covers every component module in src/components/ui/ and src/components/layout/", () => {
    const storyContents = collectStoryFiles(sourceRoot).map((path) => ({
      path: relative(sourceRoot, path),
      content: readFileSync(path, "utf8"),
    }));

    const missing: string[] = [];
    for (const tierDir of ["ui", "layout"] as const) {
      for (const modulePath of collectComponentModules(tierDir)) {
        if (!isModuleCoveredByStories(modulePath, tierDir, storyContents)) {
          missing.push(relative(sourceRoot, modulePath).replaceAll("\\", "/"));
        }
      }
    }

    expect(missing).toEqual([]);
  });
});
