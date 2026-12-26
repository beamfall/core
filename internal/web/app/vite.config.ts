import { fileURLToPath, URL } from "node:url";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { visualizer } from "rollup-plugin-visualizer";
import { defineConfig, type PluginOption } from "vite";
import { brandSplash } from "./brand-splash-plugin";
import { devSignIn } from "./dev-signin-plugin";
import { packLocaleCatalogs } from "./locale-catalog-plugin";
import { beamfallShellSW } from "./sw-plugin";

// Keep the development proxy on the loopback address used by `make dev-run`.
// Vite's string shorthand rewrites Host to the target, and Core then refuses
// every request that carries an Origin, so the browser's Host is kept.
const coreDevProxy = { target: "http://127.0.0.1:8090", changeOrigin: false };

const analyzePlugins: PluginOption[] =
  process.env.ANALYZE === "1"
    ? [
        visualizer({
          filename: "bundle-stats.html",
          gzipSize: true,
          brotliSize: true,
          template: "treemap",
        }),
      ]
    : [];

// The bundle is served by the Go server via go:embed. Post-cutover it is the
// canonical app at /web/. Output lands in the ignored app-dist/production
// subtree; web.go falls back to the tracked placeholder in a standalone clone.
export default defineConfig({
  base: "/web/",
  plugins: [
    react(),
    tailwindcss(),
    brandSplash({ appDir: fileURLToPath(new URL(".", import.meta.url)) }),
    packLocaleCatalogs(),
    beamfallShellSW({ base: "/web/" }),
    // `vite` (serve) only: signs a local browser in to the loopback Core.
    devSignIn(),
    ...analyzePlugins,
  ],
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  build: {
    outDir: "../app-dist/production",
    emptyOutDir: true,
    // The embedded production bundle stays lean (no sourcemap committed into
    // the Go binary); `npm run dev` keeps full sourcemaps for debugging.
    sourcemap: false,
    rollupOptions: {
      output: {
        // Split large, independently-cacheable vendors into their own chunks so
        // a bump to one (e.g. a Radix patch) doesn't bust the others' cache, and
        // so the player-only hls.js never rides in the initial/index chunk — it
        // is reached only through the lazily-loaded Viewer player route.
        manualChunks(id) {
          if (!id.includes("node_modules")) return undefined;
          // hls.js (~150 KB) is player-only; keep it in its own chunk so it
          // loads only when the player route is hit.
          if (id.includes("/hls.js/")) return "hls";
          // The React runtime: shared by every route, cached across deploys.
          if (
            id.includes("/react/") ||
            id.includes("/react-dom/") ||
            id.includes("/react-router/") ||
            id.includes("/scheduler/")
          ) {
            return "react-vendor";
          }
          // Radix primitives + the shadcn/UI vendor that wraps them.
          if (
            id.includes("/@radix-ui/") ||
            id.includes("/lucide-react/") ||
            id.includes("/class-variance-authority/") ||
            id.includes("/clsx/") ||
            id.includes("/tailwind-merge/")
          ) {
            return "ui-vendor";
          }
          return undefined;
        },
      },
    },
  },
  server: {
    // `npm run dev` proxies to the local Core server for API calls and build identity.
    proxy: {
      "/api": coreDevProxy,
      "/health": coreDevProxy,
    },
  },
});
