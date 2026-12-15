import "@fontsource-variable/instrument-sans/wght.css";
import "../src/styles/tokens.css";
import "../src/styles/tokens-preset.css";
import "../src/styles/theme.css";
import "../src/styles/global.css";
import "../src/styles/brand-splash.css";
import "../src/components/ui/segmented.css";
import "../src/components/chrome/chrome.css";
import "../src/components/chrome/skip-link.css";
import "../src/components/beamfall/workbench/workbench.css";
import "../src/components/beamfall/profile/profile.css";
import "../src/areas/viewer/components/listening.css";
import "../src/areas/viewer/components/library-places.css";
import "../src/areas/viewer/components/karaoke-library.css";
import "../src/areas/viewer/components/ThemePreview.css";
import "../src/areas/viewer/pages/media-detail.css";
import "../src/areas/viewer/pages/entity-detail.css";
import "../src/areas/viewer/pages/collection-grid.css";
import "../src/areas/viewer/pages/library-categories.css";
import "../src/areas/viewer/pages/image-viewer.css";
import "../src/areas/viewer/actions/hidden.css";
import "../src/areas/viewer/live/live-tv.css";
import "../src/areas/viewer/party/party.css";
import "../src/areas/viewer/player/player-deferred.css";
import "../src/areas/viewer/player/mini-player.css";
import "../src/areas/viewer/player/cast/cast.css";
import "../src/areas/viewer/remote/remote.css";
import "../src/areas/console/console.css";
import "../src/areas/console/AdminSessionBadge.css";
import "../src/areas/manage/manage.css";

import type { Preview } from "@storybook/react-vite";
import { type ReactNode, useEffect } from "react";
import { MemoryRouter } from "react-router";
import type { ViewportMap } from "storybook/viewport";
import { DirectionProvider } from "@/components/ui/astryx-primitives";
import { TooltipProvider } from "@/components/ui/tooltip";
import { I18nProvider } from "@/lib/i18n";
import type { StoryDataState, StoryMockHandler } from "@/storybook/mockApi";
import { StoryDataDecorator, StorySessionProvider } from "@/storybook/StoryDataDecorator";

type RegisterMode = "viewer" | "manage" | "console" | "cinema";
type ThemeMode = "dark" | "light";
type DirectionMode = "ltr" | "rtl";

const SURFACE_VIEWPORTS = {
  phone: {
    name: "Phone (390×844)",
    styles: { width: "390px", height: "844px" },
    type: "mobile",
  },
  tablet: {
    name: "Tablet (820×1180)",
    styles: { width: "820px", height: "1180px" },
    type: "tablet",
  },
  desktop: {
    name: "Desktop (1440×900)",
    styles: { width: "1440px", height: "900px" },
    type: "desktop",
  },
  tv10ft: {
    name: "10-Foot TV (1920×1080)",
    styles: { width: "1920px", height: "1080px" },
    type: "other",
  },
} satisfies ViewportMap;

function resolveDocumentRegister(register: RegisterMode): "viewer" | "manage" {
  switch (register) {
    case "cinema":
      return "viewer";
    case "console":
      return "manage";
    default:
      return register;
  }
}

function StorybookShell({
  register,
  theme,
  direction,
  initialEntries,
  children,
}: {
  register: RegisterMode;
  theme: ThemeMode;
  direction: DirectionMode;
  initialEntries?: string[];
  children: ReactNode;
}) {
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.register = resolveDocumentRegister(register);
    root.dataset.theme = theme;
    root.dir = direction;
  }, [register, theme, direction]);

  return (
    <I18nProvider initialLocale="en">
      <DirectionProvider direction={direction}>
        <TooltipProvider>
          <MemoryRouter
            key={initialEntries?.join("|") ?? "default"}
            initialEntries={initialEntries}
          >
            <div className="min-h-screen bg-[var(--bg-root)] p-6 text-[var(--text-primary)]">
              {children}
            </div>
          </MemoryRouter>
        </TooltipProvider>
      </DirectionProvider>
    </I18nProvider>
  );
}

const preview: Preview = {
  tags: ["autodocs"],
  globalTypes: {
    register: {
      description: "Visual register (data-register)",
      toolbar: {
        title: "Register",
        icon: "browser",
        items: [
          { value: "auto", title: "Story Default" },
          { value: "viewer", title: "Viewer" },
          { value: "manage", title: "Manage" },
          { value: "console", title: "Console" },
          { value: "cinema", title: "Cinema" },
        ],
        dynamicTitle: true,
      },
    },
    theme: {
      description: "Color scheme (data-theme)",
      toolbar: {
        title: "Theme",
        icon: "mirror",
        items: [
          { value: "dark", title: "Dark" },
          { value: "light", title: "Light" },
        ],
        dynamicTitle: true,
      },
    },
    direction: {
      description: "Writing direction (dir)",
      toolbar: {
        title: "Direction",
        icon: "transfer",
        items: [
          { value: "ltr", title: "LTR" },
          { value: "rtl", title: "RTL" },
        ],
        dynamicTitle: true,
      },
    },
    dataState: {
      description: "Mock API data state (StoryDataDecorator)",
      toolbar: {
        title: "Data State",
        icon: "database",
        items: [
          { value: "populated", title: "Populated" },
          { value: "loading", title: "Loading" },
          { value: "empty", title: "Empty" },
          { value: "error", title: "Error" },
          { value: "degraded", title: "Degraded" },
        ],
        dynamicTitle: true,
      },
    },
  },
  initialGlobals: {
    register: "auto",
    theme: "dark",
    direction: "ltr",
  },
  parameters: {
    layout: "fullscreen",
    controls: {
      expanded: true,
    },
    options: {
      storySort: {
        method: "configure",
        order: [
          "Overview",
          ["Design System", "Design Tokens"],
          "Portal",
          ["Platform Gallery"],
          "Tier 1",
          ["Primitives"],
          "Tier 2",
          ["Layout", "Page Matrix"],
          "Tier 3",
          ["Surface", "Workbench", "Chrome"],
          "Domain",
          ["Shared Components", "Assign & Metadata"],
          "Tier 4",
          ["Viewer Elements"],
          "Viewer",
          ["Browse & Discovery", "Player & Audio"],
          "Features",
          ["Karaoke", "Watch Party & Party Stage", "Live TV", "Remote, Cast & Slideshow"],
          "Plugins",
          ["Plugin Surfaces"],
          "Console",
          ["Admin Views", "System & Operations", "Access, Security & Integrations"],
          "Manage",
          ["Library Manager Views", "Content & Metadata", "Operations & Tools"],
          "Interactive States",
          ["Beamfall App"],
          "*",
        ],
      },
    },
    viewport: {
      options: SURFACE_VIEWPORTS,
    },
  },
  decorators: [
    (Story, context) => {
      const globalRegister = context.globals.register as RegisterMode | "auto" | undefined;
      const paramRegister = context.parameters.register as RegisterMode | undefined;
      const register: RegisterMode =
        globalRegister && globalRegister !== "auto" ? globalRegister : (paramRegister ?? "viewer");
      const theme = (context.globals.theme as ThemeMode | undefined) ?? "dark";
      const direction = (context.globals.direction as DirectionMode | undefined) ?? "ltr";
      const mockEnabled = context.parameters.mockApi !== false;
      const dataState =
        (context.globals.dataState as StoryDataState | undefined) ??
        (context.parameters.dataState as StoryDataState | undefined) ??
        "populated";
      const mockHandlers = context.parameters.mockHandlers as
        | Record<string, StoryMockHandler>
        | undefined;
      const initialEntries = context.parameters.initialEntries as string[] | undefined;

      const content = (
        <StorybookShell
          register={register}
          theme={theme}
          direction={direction}
          initialEntries={initialEntries}
        >
          <StorySessionProvider>
            <Story />
          </StorySessionProvider>
        </StorybookShell>
      );

      if (!mockEnabled) {
        return content;
      }

      return (
        <StoryDataDecorator dataState={dataState} mockHandlers={mockHandlers}>
          {content}
        </StoryDataDecorator>
      );
    },
  ],
};

export default preview;
