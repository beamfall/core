import { collectFatalErrors, harnessState } from "./lib/spec";
import {
  type Browser,
  expect,
  type HarnessDevice,
  markProfilePicked,
  type Page,
  type StorageState,
  test,
} from "./lib/test";
import { coverUiStates } from "./lib/ui-state-coverage";

// Each role is a device of the worker's own (e2e/lib/test.ts, CORE-4643): a
// device shared across workers running at once loses its session to theirs.
async function rolePage(
  browser: Browser,
  workerDeviceState: (device: HarnessDevice) => Promise<StorageState>,
  device: HarnessDevice,
): Promise<{ page: Page; close: () => Promise<void> }> {
  const context = await browser.newContext({ storageState: await workerDeviceState(device) });
  await markProfilePicked(context);
  const page = await context.newPage();
  return { page, close: () => context.close() };
}

test.describe("auth matrix", () => {
  const { baseURL } = harnessState();

  test("managed viewer is denied access to Manage and Console", async ({
    browser,
    workerDeviceState,
  }, testInfo) => {
    const { page, close } = await rolePage(browser, workerDeviceState, "managed-viewer");
    try {
      const errors = collectFatalErrors(page);

      await page.goto(`${baseURL}/web/manage/folders`);
      await expect(page).toHaveURL(/\/web\/?$/);
      await expect(page.getByRole("navigation", { name: "Content" })).toHaveCount(0);

      // ADR-0085 §30: a managed (non-adult) Profile is NOT silently bounced off
      // /web/console — it falls through to the AdminGate, which states the
      // locked reason. Authority is still denied: no unlock form, no nav.
      await page.goto(`${baseURL}/web/console`);
      await expect(page).toHaveURL(/\/web\/console$/);
      await expect(page.getByText("Server settings unavailable", { exact: true })).toBeVisible();
      await expect(page.getByRole("button", { name: "Unlock server settings" })).toHaveCount(0);
      await expect(page.getByRole("navigation", { name: "Server" })).toHaveCount(0);

      expect(errors, errors.join("\n")).toEqual([]);
      coverUiStates(testInfo, "area:manage@role:managed", "area:console@role:managed");
    } finally {
      await close();
    }
  });

  test("managed manager is denied access to Manage and Console", async ({
    browser,
    workerDeviceState,
  }, testInfo) => {
    const { page, close } = await rolePage(browser, workerDeviceState, "managed-manager");
    try {
      const errors = collectFatalErrors(page);

      await page.goto(`${baseURL}/web/manage/folders`);
      await expect(page).toHaveURL(/\/web\/?$/);
      await expect(page.getByRole("navigation", { name: "Content" })).toHaveCount(0);

      // ADR-0085 §30: a managed (non-adult) Profile is NOT silently bounced off
      // /web/console — it falls through to the AdminGate, which states the
      // locked reason. Authority is still denied: no unlock form, no nav.
      await page.goto(`${baseURL}/web/console`);
      await expect(page).toHaveURL(/\/web\/console$/);
      await expect(page.getByText("Server settings unavailable", { exact: true })).toBeVisible();
      await expect(page.getByRole("button", { name: "Unlock server settings" })).toHaveCount(0);
      await expect(page.getByRole("navigation", { name: "Server" })).toHaveCount(0);

      expect(errors, errors.join("\n")).toEqual([]);
      coverUiStates(testInfo, "area:manage@role:managed", "area:console@role:managed");
    } finally {
      await close();
    }
  });

  test("adult non-owner reaches Console gate but cannot unlock Admin Session", async ({
    browser,
    workerDeviceState,
  }, testInfo) => {
    const { page, close } = await rolePage(browser, workerDeviceState, "non-owner-viewer");
    try {
      const errors = collectFatalErrors(page);

      await page.goto(`${baseURL}/web/console`);
      await expect(page).toHaveURL(/\/web\/console$/);
      await expect(page.getByRole("button", { name: "Unlock server settings" })).toBeVisible();

      await page.getByLabel("Admin password").fill("e2e-admin-pw");
      await page.getByRole("button", { name: "Unlock server settings" }).click();
      await expect(page.getByRole("alert")).toContainText("The admin password was not accepted.");
      await expect(page.getByRole("navigation", { name: "Server" })).toHaveCount(0);

      expect(errors, errors.join("\n")).toEqual([]);
      coverUiStates(testInfo, "area:console@role:adult-non-owner");
    } finally {
      await close();
    }
  });
});
