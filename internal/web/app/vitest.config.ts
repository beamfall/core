import { fileURLToPath, URL } from "node:url";
import { defineConfig } from "vitest/config";

// Vitest config kept separate from vite.config.ts so the unit-test runner does
// NOT inherit the production `build`/`server` blocks. Crucially it scopes the
// test `include` to `src/` — the `e2e/` directory holds Playwright specs (run
// via `npm run e2e`), and Playwright's `test.describe()` throws if collected by
// vitest. `passWithNoTests` keeps the gate green until the first
// `src/**/*.test.tsx` unit test lands; new unit tests under src/ are picked up
// automatically. The `@/` alias mirrors vite.config.ts so test imports resolve
// the same way as app code.
export default defineConfig({
  resolve: {
    alias: { "@": fileURLToPath(new URL("./src", import.meta.url)) },
  },
  test: {
    environment: "jsdom",
    globals: true,
    include: [
      "src/**/*.{test,spec}.{ts,tsx}",
      "sw-plugin.test.ts",
      "brand-splash-plugin.test.ts",
      "dev-signin-plugin.test.ts",
    ],
    passWithNoTests: true,
    // Half the CPUs, not Vitest's default of all but one: the gate and other
    // sessions often run a second suite at the same time, and two default-sized
    // pools oversubscribe the machine until 5s test timeouts fire (CORE-2890).
    // `--maxWorkers` on the command line still overrides this.
    maxWorkers: "50%",
    // Node 25+ shadows jsdom's localStorage/sessionStorage (CORE-2185).
    setupFiles: ["src/test/jsdomStorage.ts", "src/test/jsdomPointerEvent.ts"],
  },
});
