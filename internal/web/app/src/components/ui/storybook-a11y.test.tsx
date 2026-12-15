import "@testing-library/jest-dom/vitest";
import { readdirSync, readFileSync } from "node:fs";
import { basename, join, relative, resolve } from "node:path";
import { composeStories } from "@storybook/react-vite";
import { act, cleanup, render } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import * as consoleStories from "@/areas/console/console.stories";
import * as manageStories from "@/areas/manage/manage.stories";
import * as browseStories from "@/areas/viewer/components/browse.stories";
import * as pluginStories from "@/areas/viewer/components/plugins.stories";
import * as viewerElementStories from "@/areas/viewer/components/viewer-elements.stories";
import * as playerStories from "@/areas/viewer/player/player.stories";
import * as domainStories from "@/components/beamfall/domain.stories";
import * as surfaceStories from "@/components/beamfall/surface/surface.stories";
import * as workbenchStories from "@/components/beamfall/workbench/workbench.stories";
import * as chromeStories from "@/components/chrome/chrome.stories";
import * as layoutStories from "@/components/layout/layout.stories";
import * as platformGalleryStories from "@/components/storybook/PlatformGallery.stories";
import { DirectionProvider } from "@/components/ui/astryx-primitives";
import * as atomStories from "@/components/ui/atoms.stories";
import { TooltipProvider } from "@/components/ui/tooltip";
import { I18nProvider } from "@/lib/i18n";
import * as interactiveStateStories from "@/storybook/interactive-states.stories";
import { expectNoAxeViolations, expectNoPositiveTabindex } from "@/test/axe";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function StoryProviders({ children }: { children: ReactNode }) {
  return (
    <I18nProvider initialLocale="en">
      <DirectionProvider direction="ltr">
        <TooltipProvider>
          <MemoryRouter>{children}</MemoryRouter>
        </TooltipProvider>
      </DirectionProvider>
    </I18nProvider>
  );
}

const composedAtomStories = Object.entries(composeStories(atomStories));
const composedLayoutStories = Object.entries(composeStories(layoutStories));
const composedPortalStories = Object.entries(composeStories(platformGalleryStories));
const composedSurfaceStories = Object.entries(composeStories(surfaceStories));
const composedWorkbenchStories = Object.entries(composeStories(workbenchStories));
const composedChromeStories = Object.entries(composeStories(chromeStories));
const composedDomainStories = Object.entries(composeStories(domainStories));
const composedViewerElementStories = Object.entries(composeStories(viewerElementStories));
const composedBrowseStories = Object.entries(composeStories(browseStories));
const composedPlayerStories = Object.entries(composeStories(playerStories));
const composedPluginStories = Object.entries(composeStories(pluginStories));
const composedConsoleStories = Object.entries(composeStories(consoleStories));
const composedManageStories = Object.entries(composeStories(manageStories));
const composedInteractiveStateStories = Object.entries(composeStories(interactiveStateStories));

async function assertStoryAccessible(Story: () => ReactNode, silenceConsoleError = false) {
  if (silenceConsoleError) {
    vi.spyOn(console, "error").mockImplementation(() => {});
  }
  const { container } = render(
    <StoryProviders>
      <Story />
    </StoryProviders>,
  );
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
  expectNoPositiveTabindex(container);
  await expectNoAxeViolations(container);
}

describe("Storybook accessibility (axe-core)", () => {
  describe("Tier 1 / Primitives (atoms.stories.tsx)", () => {
    it.each(composedAtomStories)("%s passes axe-core and tabindex checks", async (_name, Story) => {
      await assertStoryAccessible(Story);
    });
  });

  describe("Tier 2 / Layout (layout.stories.tsx)", () => {
    it.each(composedLayoutStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Portal / Platform Gallery (PlatformGallery.stories.tsx)", () => {
    it.each(composedPortalStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 3 / Surface (surface.stories.tsx)", () => {
    it.each(composedSurfaceStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 3 / Workbench (workbench.stories.tsx)", () => {
    it.each(composedWorkbenchStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 3 / Chrome (chrome.stories.tsx)", () => {
    it.each(composedChromeStories)(
      "%s passes axe-core and tabindex checks",
      async (name, Story) => {
        await assertStoryAccessible(Story, name === "ErrorBoundaryFallback");
      },
    );
  });

  describe("Tier 3 / Domain (domain.stories.tsx)", () => {
    it.each(composedDomainStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 4 / Viewer Elements (viewer-elements.stories.tsx)", () => {
    it.each(composedViewerElementStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 4 / Browse & Discovery (browse.stories.tsx)", () => {
    it.each(composedBrowseStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 4 / Player & Audio (player.stories.tsx)", () => {
    it.each(composedPlayerStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Plugins / Plugin Surfaces (plugins.stories.tsx)", () => {
    it.each(composedPluginStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Console / Admin Views (console.stories.tsx)", () => {
    it.each(composedConsoleStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Manage / Library Manager Views (manage.stories.tsx)", () => {
    it.each(composedManageStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });

  describe("Tier 5 / Interactive States (interactive-states.stories.tsx)", () => {
    it.each(composedInteractiveStateStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        await assertStoryAccessible(Story);
      },
    );
  });
});

const sourceRoot = resolve(import.meta.dirname, "../..");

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
