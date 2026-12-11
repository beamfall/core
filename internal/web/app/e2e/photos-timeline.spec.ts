import type { Page } from "@playwright/test";
import {
  removePhotoLibrary,
  type SeededPhotoLibrary,
  seedPhotoLibrary,
  TEST_TIMELINE,
} from "./lib/photo-library";
import { collectFatalErrors, harnessState } from "./lib/spec";
import { expect, test } from "./lib/test";

// PHOTOS TIMELINE (CORE-2985, photos design §3.1 W1): a real Photos-plugin
// Library of pictures dated across three and a half years, scanned into the
// self-booted server. The Library opens on its Timeline, and the date rail
// scrubs it: a drag shows the month bubble and lands the grid on that month
// inside the 300 ms the ticket allows, and the keyboard walks months and years.

test.describe.configure({ mode: "serial" });

const SCRUB_BUDGET_MS = 300;

let library: SeededPhotoLibrary;

test.beforeAll(async () => {
  test.setTimeout(150_000);
  library = await seedPhotoLibrary(harnessState().baseURL, TEST_TIMELINE, 120_000);
});

test.afterAll(async () => {
  if (library) await removePhotoLibrary(harnessState().baseURL, library);
});

/** The rail's vertical position for `month` (an index into the newest-first months). */
async function railY(page: Page, month: number): Promise<{ x: number; y: number }> {
  const track = await page.locator(".bf-date-rail-track").boundingBox();
  if (!track) throw new Error("date rail track has no box");
  const offset = month * TEST_TIMELINE.perMonth + TEST_TIMELINE.perMonth / 2;
  return {
    x: track.x + track.width / 2,
    y: track.y + (offset / library.total) * track.height,
  };
}

/** Resolves once the grid card at `offset` has loaded and sits in the viewport. */
async function waitForCardInView(page: Page, offset: number): Promise<void> {
  await page.waitForFunction(
    (posinset) => {
      const cell = document.querySelector<HTMLElement>(`[aria-posinset="${posinset}"]`);
      const card = cell?.querySelector<HTMLElement>(":scope > .bf-card");
      if (!cell || !card || !card.textContent?.trim()) return false;
      const box = cell.getBoundingClientRect();
      return box.bottom > 0 && box.top < window.innerHeight;
    },
    offset + 1,
    { polling: "raf", timeout: 5_000 },
  );
}

async function openTimeline(page: Page): Promise<void> {
  // The Library opens from its sidebar link, as a person would reach it.
  await page.goto("/web");
  await page
    .getByRole("navigation", { name: "Navigation" })
    .getByRole("link", { name: TEST_TIMELINE.title })
    .click();
  // Timeline is the Library's first view, and the one it opens on.
  const pivot = page.getByRole("navigation", { name: "Library views" }).getByRole("link").first();
  await expect(pivot).toHaveText("Timeline");
  await expect(pivot).toHaveAttribute("aria-current", "page");
  const switcher = page.getByRole("group", { name: "Browse by" });
  await expect(switcher.getByRole("button").first()).toHaveText("Timeline");
  await expect(switcher.getByRole("button", { name: "Timeline" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(page.getByRole("slider", { name: "Jump to date" })).toBeVisible();
  await waitForCardInView(page, 0);
}

test("opens on the Timeline and scrubs to a month within the budget", async ({ page }) => {
  const fatal = collectFatalErrors(page);
  await openTimeline(page);
  await page.screenshot({ path: test.info().outputPath("timeline-open.png") });

  const rail = page.getByRole("slider", { name: "Jump to date" });
  await expect(rail).toHaveAttribute("aria-valuemax", String(library.months.length - 1));
  await expect(rail).toHaveAttribute("aria-valuenow", "0");

  // Drag from the top of the rail to a month two years back.
  const target = 26;
  const start = await railY(page, 0);
  const end = await railY(page, target);
  await page.mouse.move(start.x, start.y);
  await page.mouse.down();
  await page.mouse.move(end.x, end.y, { steps: 8 });
  const bubble = page.locator(".bf-date-bubble");
  await expect(bubble).toBeVisible();
  const [year, month] = library.months[target].split("-").map(Number);
  const label = new Date(Date.UTC(year, month - 1, 1)).toLocaleDateString("en", {
    month: "long",
    year: "numeric",
    timeZone: "UTC",
  });
  await expect(bubble).toContainText(label);
  await page.screenshot({ path: test.info().outputPath("timeline-bubble.png") });

  const released = Date.now();
  await page.mouse.up();
  await waitForCardInView(page, target * TEST_TIMELINE.perMonth);
  const elapsed = Date.now() - released;
  test.info().annotations.push({ type: "scrub-ms", description: String(elapsed) });
  expect(elapsed).toBeLessThan(SCRUB_BUDGET_MS);
  await expect(bubble).toBeHidden();
  await expect(rail).toHaveAttribute("aria-valuenow", String(target));
  await page.screenshot({ path: test.info().outputPath("timeline-landed.png") });

  expect(fatal).toEqual([]);
});

test("walks months and years from the keyboard", async ({ page }) => {
  const fatal = collectFatalErrors(page);
  await openTimeline(page);
  const rail = page.getByRole("slider", { name: "Jump to date" });
  await rail.focus();

  // The newest month is June, so the next year begins six months down.
  await rail.press("PageDown");
  await expect(rail).toHaveAttribute("aria-valuenow", "6");
  await waitForCardInView(page, 6 * TEST_TIMELINE.perMonth);

  await rail.press("ArrowDown");
  await expect(rail).toHaveAttribute("aria-valuenow", "7");

  const last = library.months.length - 1;
  await rail.press("End");
  await expect(rail).toHaveAttribute("aria-valuenow", String(last));
  await waitForCardInView(page, last * TEST_TIMELINE.perMonth);

  await rail.press("Home");
  await expect(rail).toHaveAttribute("aria-valuenow", "0");
  await waitForCardInView(page, 0);

  expect(fatal).toEqual([]);
});
