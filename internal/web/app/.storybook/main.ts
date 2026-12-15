import { fileURLToPath, URL } from "node:url";
import type { StorybookConfig } from "@storybook/react-vite";

const EXCLUDED_VITE_PLUGINS = new Set([
  "beamfall-brand-splash",
  "beamfall-pack-locale-catalogs",
  "beamfall-sw",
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
  addons: ["@storybook/addon-docs"],
  stories: [
    "../src/components/**/*.mdx",
    "../src/components/**/*.stories.@(ts|tsx)",
    "../src/areas/viewer/components/**/*.stories.@(ts|tsx)",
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
