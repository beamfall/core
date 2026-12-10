// Unmatched records goldens (CORE-4051): the redesigned page against a seeded queue shaped like
// a real one, at desktop and phone width. Exact comparison: the config's defaults, no tolerance.
// Titles say "visual parity" so the gate smoke runs them in its render phase and the re-record
// script finds them: `make web-e2e-rerecord-goldens ARGS='--project=console e2e/unmatched-records.console.spec.ts'`.
import { expect, type Page, test } from "@playwright/test";
import { hideBuildLabel } from "./lib/archived-visual-parity";
import { seedGraphQL } from "./lib/unmatched-seed";
import { onVisualParityHost, waitForSplashHandoff } from "./lib/visual-parity";

const shot = { animations: "disabled", caret: "hide", scale: "css" } as const;

async function openSeededQueue(page: Page): Promise<void> {
  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as {
      query?: string;
      variables?: Record<string, unknown>;
    } | null;
    const data = body?.query ? seedGraphQL(body.query, body.variables ?? {}) : null;
    if (data) return route.fulfill({ json: { data } });
    return route.fallback();
  });
  await page.goto("/web/manage/unmatched");
  await waitForSplashHandoff(page);
  await expect(page.getByText("213 files in 10 groups")).toBeVisible({ timeout: 20_000 });
  await expect(page.getByRole("button", { name: "Match all 118" }).first()).toBeVisible();
  await hideBuildLabel(page);
}

for (const [name, viewport] of [
  ["desktop", { width: 1440, height: 900 }],
  ["mobile", { width: 390, height: 844 }],
] as const) {
  test.describe(`Unmatched records visual parity at ${name} width`, () => {
    test.use({ viewport });

    test(`seeded queue golden (${name})`, async ({ page }, testInfo) => {
      await openSeededQueue(page);
      const file = `unmatched-records-${name}.png`;
      if (onVisualParityHost(testInfo, file)) {
        await expect(page).toHaveScreenshot(file, shot);
      }
    });
  });
}
