import {
  collectFatalErrors,
  expectReducedMotionActive,
  expectReducedMotionDurations,
} from "./lib/spec";
import { expect, type Locator, type Page, test } from "./lib/test";

// CORE-0058 (UIFIX-COREWEB-SHELL-RESPONSIVE-1): the header's Viewer / Manage /
// Console switch and the Manage rail stay whole and operable from desktop down
// to a 320px phone. Runs in the "manage" project, whose manager browser is on
// the adult owner Profile, so all three areas are offered.

const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
  { width: 320, height: 700 },
] as const;

const AREAS = ["Viewer", "Content", "Server"] as const;

async function expectNoHorizontalOverflow(page: Page): Promise<void> {
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
  );
  expect(overflow).toBeLessThanOrEqual(0);
}

// A visible control that fits the viewport across and is at least 44×44.
async function expectTouchTarget(page: Page, control: Locator): Promise<void> {
  await expect(control).toBeVisible();
  const box = await control.boundingBox();
  const width = page.viewportSize()?.width ?? 0;
  expect(box).not.toBeNull();
  if (!box) return;
  expect(box.width).toBeGreaterThanOrEqual(44);
  expect(box.height).toBeGreaterThanOrEqual(44);
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(width);
}

function areaSwitch(page: Page): Locator {
  return page.getByRole("banner").getByRole("navigation", { name: "Areas" });
}

for (const viewport of VIEWPORTS) {
  const phone = viewport.width <= 760;

  test.describe(`shell at ${viewport.width}×${viewport.height}`, () => {
    test.beforeEach(async ({ page }) => {
      await page.setViewportSize(viewport);
    });

    test("offers every area from Manage with the current one marked", async ({ page }) => {
      const errors = collectFatalErrors(page);
      await page.goto("/web/manage/tags");
      const areas = areaSwitch(page);
      await expect(areas).toBeVisible();
      await expectNoHorizontalOverflow(page);

      if (phone) {
        const toggle = areas.getByRole("button", { name: "Content" });
        await expectTouchTarget(page, toggle);
        await expect(toggle).toHaveAttribute("aria-expanded", "false");
        await toggle.click();
        await expect(toggle).toHaveAttribute("aria-expanded", "true");
      }
      for (const name of AREAS) {
        await expectTouchTarget(page, areas.getByRole("link", { name, exact: true }));
      }
      await expect(areas.getByRole("link", { name: "Content", exact: true })).toHaveAttribute(
        "aria-current",
        "true",
      );
      await expectNoHorizontalOverflow(page);

      if (phone) {
        await page.keyboard.press("Escape");
        const toggle = areas.getByRole("button", { name: "Content" });
        await expect(toggle).toHaveAttribute("aria-expanded", "false");
        await expect(toggle).toBeFocused();
      }
      expect(errors, errors.join("\n")).toEqual([]);
    });

    test("travels Manage → Console → Viewer → Manage through the switch", async ({ page }) => {
      const errors = collectFatalErrors(page);
      await page.goto("/web/manage/tags");
      const steps = [
        ["Content", "Server", /\/web\/console(\/|$)/],
        ["Server", "Viewer", /\/web\/?$/],
        ["Viewer", "Content", /\/web\/manage\/folders$/],
      ] as const;
      for (const [from, to, url] of steps) {
        const areas = areaSwitch(page);
        if (phone) await areas.getByRole("button", { name: from }).click();
        await areas.getByRole("link", { name: to, exact: true }).click();
        await expect(page).toHaveURL(url);
        await expectNoHorizontalOverflow(page);
      }
      expect(errors, errors.join("\n")).toEqual([]);
    });

    test("shows the whole Manage rail, folded behind one button on phones", async ({ page }) => {
      await page.goto("/web/manage/tags");
      const rail = page.getByRole("navigation", { name: "Content" });
      await expect(rail).toBeVisible();
      if (phone) {
        const toggle = rail.getByRole("button", { name: "Tags" });
        await expectTouchTarget(page, toggle);
        await toggle.click();
        await expect(toggle).toHaveAttribute("aria-expanded", "true");
      }
      const links = rail.locator(".manage-nav-link");
      expect(await links.count()).toBeGreaterThan(8);
      await expect(rail.getByRole("link", { name: "Tags", exact: true })).toHaveAttribute(
        "aria-current",
        "page",
      );
      for (const link of await links.all()) {
        await link.scrollIntoViewIfNeeded();
        if (phone) await expectTouchTarget(page, link);
        else await expect(link).toBeVisible();
      }
      await expectNoHorizontalOverflow(page);
      if (phone) {
        await page.keyboard.press("Escape");
        await expect(rail.getByRole("button", { name: "Tags" })).toBeFocused();
      }
    });

    test("keeps the switch still under reduced motion", async ({ page }) => {
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.goto("/web/manage/tags");
      await expectReducedMotionActive(page);
      if (phone) await areaSwitch(page).getByRole("button", { name: "Content" }).click();
      await expect(
        areaSwitch(page).getByRole("link", { name: "Server", exact: true }),
      ).toBeVisible();
      await expectReducedMotionDurations(page);
    });
  });
}
