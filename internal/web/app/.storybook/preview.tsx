import "@fontsource-variable/instrument-sans/wght.css";
import "../src/styles/tokens.css";
import "../src/styles/tokens-preset.css";
import "../src/styles/theme.css";
import "../src/styles/global.css";
import "../src/components/chrome/chrome.css";

import type { Preview } from "@storybook/react-vite";
import { type ReactNode, useEffect } from "react";
import { MemoryRouter } from "react-router";
import { DirectionProvider } from "@/components/ui/astryx-primitives";
import { TooltipProvider } from "@/components/ui/tooltip";
import { I18nProvider } from "@/lib/i18n";

type RegisterMode = "viewer" | "manage" | "console" | "cinema";
type ThemeMode = "dark" | "light";
type DirectionMode = "ltr" | "rtl";

function StorybookShell({
  register,
  theme,
  direction,
  children,
}: {
  register: RegisterMode;
  theme: ThemeMode;
  direction: DirectionMode;
  children: ReactNode;
}) {
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.register = register;
    root.dataset.theme = theme;
    root.dir = direction;
  }, [register, theme, direction]);

  return (
    <I18nProvider initialLocale="en">
      <DirectionProvider direction={direction}>
        <TooltipProvider>
          <MemoryRouter>
            <div className="bg-[var(--bg-root)] p-6 text-[var(--text-primary)]">{children}</div>
          </MemoryRouter>
        </TooltipProvider>
      </DirectionProvider>
    </I18nProvider>
  );
}

const preview: Preview = {
  globalTypes: {
    register: {
      description: "Visual register (data-register)",
      toolbar: {
        title: "Register",
        icon: "browser",
        items: [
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
  },
  initialGlobals: {
    register: "viewer",
    theme: "dark",
    direction: "ltr",
  },
  parameters: {
    layout: "fullscreen",
  },
  decorators: [
    (Story, context) => {
      const register = (context.globals.register as RegisterMode | undefined) ?? "viewer";
      const theme = (context.globals.theme as ThemeMode | undefined) ?? "dark";
      const direction = (context.globals.direction as DirectionMode | undefined) ?? "ltr";

      return (
        <StorybookShell register={register} theme={theme} direction={direction}>
          <Story />
        </StorybookShell>
      );
    },
  ],
};

export default preview;
