import { fileURLToPath, URL } from "node:url";
import type { StorybookConfig } from "@storybook/react-vite";

const EXCLUDED_VITE_PLUGINS = new Set([
  "beamfall-brand-splash",
  "beamfall-pack-locale-catalogs",
  "beamfall-sw",
  "beamfall-dev-signin",
]);

function flattenPlugins(plugins: unknown[]): unknown[] {
  const result: unknown[] = [];
  for (const plugin of plugins) {
    if (Array.isArray(plugin)) {
      result.push(...flattenPlugins(plugin));
    } else if (plugin) {
      result.push(plugin);
    }
  }
  return result;
}

const config: StorybookConfig = {
  framework: "@storybook/react-vite",
  addons: ["@storybook/addon-docs", "@storybook/addon-a11y"],
  staticDirs: ["../public", { from: "../public", to: "/web" }],
  stories: ["../src/components/**/*.mdx", "../src/**/*.stories.@(ts|tsx)"],
  storySorts: [
    {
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
  ],
  async viteFinal(viteConfig, { configType }) {
    const filteredPlugins = flattenPlugins(viteConfig.plugins ?? []).filter((plugin) => {
      if (typeof plugin === "object" && plugin !== null && "name" in plugin) {
        return !EXCLUDED_VITE_PLUGINS.has(String((plugin as { name: unknown }).name));
      }
      return true;
    });

    const existingAlias =
      viteConfig.resolve?.alias && !Array.isArray(viteConfig.resolve.alias)
        ? viteConfig.resolve.alias
        : {};

    return {
      ...viteConfig,
      base: configType === "DEVELOPMENT" ? "/" : "./",
      plugins: filteredPlugins as typeof viteConfig.plugins,
      resolve: {
        ...viteConfig.resolve,
        alias: {
          ...existingAlias,
          "@": fileURLToPath(new URL("../src", import.meta.url)),
        },
      },
    };
  },
};

export default config;
