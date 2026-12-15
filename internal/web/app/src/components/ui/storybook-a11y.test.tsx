import "@testing-library/jest-dom/vitest";
import { composeStories } from "@storybook/react-vite";
import { cleanup, render } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, describe, it } from "vitest";
import * as layoutStories from "@/components/layout/layout.stories";
import * as platformGalleryStories from "@/components/storybook/PlatformGallery.stories";
import { DirectionProvider } from "@/components/ui/astryx-primitives";
import * as atomStories from "@/components/ui/atoms.stories";
import { TooltipProvider } from "@/components/ui/tooltip";
import { I18nProvider } from "@/lib/i18n";
import { expectNoAxeViolations, expectNoPositiveTabindex } from "@/test/axe";

afterEach(cleanup);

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

describe("Storybook accessibility (axe-core)", () => {
  describe("Tier 1 / Primitives (atoms.stories.tsx)", () => {
    it.each(composedAtomStories)("%s passes axe-core and tabindex checks", async (_name, Story) => {
      const { container } = render(
        <StoryProviders>
          <Story />
        </StoryProviders>,
      );
      expectNoPositiveTabindex(container);
      await expectNoAxeViolations(container);
    });
  });

  describe("Tier 2 / Layout (layout.stories.tsx)", () => {
    it.each(composedLayoutStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        const { container } = render(
          <StoryProviders>
            <Story />
          </StoryProviders>,
        );
        expectNoPositiveTabindex(container);
        await expectNoAxeViolations(container);
      },
    );
  });

  describe("Portal / Platform Gallery (PlatformGallery.stories.tsx)", () => {
    it.each(composedPortalStories)(
      "%s passes axe-core and tabindex checks",
      async (_name, Story) => {
        const { container } = render(
          <StoryProviders>
            <Story />
          </StoryProviders>,
        );
        expectNoPositiveTabindex(container);
        await expectNoAxeViolations(container);
      },
    );
  });
});
