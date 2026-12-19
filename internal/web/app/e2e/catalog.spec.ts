// feature:web-render-catalog (CORE-0057): the Core Web render catalog.
//
// Every state in ui-catalog/manifest.json is driven through the production router and
// component tree with stubbed transport, a fixed clock and animations off, then compared
// with its golden at both governed viewports. Goldens are macOS-rendered (CORE-1112), so
// the pixel comparison runs on darwin only; every other host keeps the functional checks.

import { hideBuildLabel } from "./lib/archived-visual-parity";
import { authStatePath, CATALOG_DRIVERS, readManifest } from "./lib/catalog-states";
import { expect, type Page, test } from "./lib/test";
import { routeVolatileData } from "./lib/ui-fixtures";
import { onVisualParityHost } from "./lib/visual-parity";

const FIXED_NOW = new Date("2026-12-01T12:00:00Z");
const PLACEHOLDER = /lorem ipsum|todo:|placeholder|not implemented|coming soon/i;

const viewportName = (project: string) => (project === "catalog-mobile" ? "mobile" : "desktop");

// Let fades, fonts and pending frames finish so two recordings of one state match, and
// pin the one wall-clock seam the server leaks into the page (seeded activity dates).
async function settle(page: Page): Promise<void> {
  await page.evaluate(async () => {
    await document.fonts.ready;
    await Promise.all(document.getAnimations().map((a) => a.finished.catch(() => undefined)));
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    const slash = /\b\d{1,2}\/\d{1,2}\/\d{4}\b/g;
    const long = /\b[A-Z][a-z]{2} \d{1,2}, \d{4}\b/g;
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const text = node.nodeValue ?? "";
      const next = text.replace(slash, "12/1/2026").replace(long, "Dec 1, 2026");
      if (next !== text) node.nodeValue = next;
    }
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
  });
  await hideBuildLabel(page);
}

test("manifest lists exactly the driven states at both viewports", async ({}, testInfo) => {
  const want = Object.keys(CATALOG_DRIVERS)
    .flatMap((key) => [`web.${key}.desktop`, `web.${key}.mobile`])
    .sort();
  const manifest = readManifest();
  expect(manifest.map((e) => e.id).sort()).toEqual(want);
  expect(new Set(manifest.map((e) => e.id)).size).toBe(manifest.length);
  for (const entry of manifest) {
    expect(entry.status, `${entry.id}: no listed/device-only escape`).toBe("captured");
  }
  expect(testInfo.project.name).toMatch(/^catalog-/);
});

for (const [key, driver] of Object.entries(CATALOG_DRIVERS)) {
  test.describe(key, () => {
    // A value given to test.use replaces the storageState fixture, so a viewer state
    // asks for its worker's own viewer device here (CORE-4643).
    if (driver.auth === "viewer") {
      test.use({
        storageState: async ({ workerDeviceState }, use) => use(await workerDeviceState()),
      });
    } else {
      test.use({
        storageState:
          driver.auth === "none" ? { cookies: [], origins: [] } : authStatePath(driver.auth),
      });
    }
    test(key, async ({ page }, testInfo) => {
      await page.clock.setFixedTime(FIXED_NOW);
      await routeVolatileData(page);
      await driver.drive(page);
      await settle(page);

      const root = page.locator("#root");
      await expect(root).not.toBeEmpty();
      const text = (await root.innerText()).trim();
      expect(text.length, `${key}: blank root`).toBeGreaterThan(0);
      expect(text, `${key}: placeholder copy`).not.toMatch(PLACEHOLDER);

      const name = `${key}.${viewportName(testInfo.project.name)}.png`;
      if (!onVisualParityHost(testInfo, name)) return;
      await expect(page).toHaveScreenshot(name, {
        animations: "disabled",
        caret: "hide",
        mask: driver.mask?.(page),
        maxDiffPixels: 0,
        threshold: 0.2,
      });
    });
  });
}
