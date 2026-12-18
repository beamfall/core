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

// PHOTO CULLING (CORE-4759): the gallery's Cull mode over the same real Library. Flags stay in
// this browser across a reload; keyboard ratings are written to the server; filters, the `?`
// sheet, locked compare zoom and the hold-Alt A/B loupe all run against the real photos.

/** The Profile's server-side rating (0-10) for one photo, read as this browser's session. */
async function serverRating(page: Page, mediaID: string): Promise<number> {
  const response = await page.request.post("/api/graphql", {
    headers: { "X-Beamfall-Csrf": "1" },
    data: {
      query: "query R($mediaID: ID) { itemState(mediaID: $mediaID) { rating } }",
      variables: { mediaID },
    },
  });
  expect(response.ok()).toBe(true);
  const body = (await response.json()) as { data?: { itemState?: { rating?: number | null } } };
  return body.data?.itemState?.rating ?? 0;
}

async function openCulling(page: Page): Promise<void> {
  await openTimeline(page);
  const toggle = page.getByRole("button", { name: "Cull", exact: true });
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByTestId("photo-cull-count")).toHaveText(
    `${library.total} of ${library.total} photos`,
  );
}

test("culls photos from the keyboard and compares them", async ({ page }) => {
  test.setTimeout(90_000);
  const fatal = collectFatalErrors(page);
  await openCulling(page);

  const grid = page.getByRole("list", { name: "Photos to cull" });
  const cards = grid.locator("[data-media-id]");
  const count = page.getByTestId("photo-cull-count");
  const ids = await cards.evaluateAll((els) =>
    els.slice(0, 4).map((el) => (el as HTMLElement).dataset.mediaId ?? ""),
  );
  expect(ids.every(Boolean)).toBe(true);
  const card = (index: number) => grid.locator(`[data-media-id="${ids[index]}"]`);

  // P picks, X rejects, U clears; 3 rates the third photo.
  // feature:keyboard-culling
  await card(0).focus();
  await page.keyboard.press("p");
  await expect(card(0)).toHaveAttribute("data-flag", "pick");
  await page.keyboard.press("ArrowRight");
  await expect(card(1)).toBeFocused();
  await page.keyboard.press("x");
  await expect(card(1)).toHaveAttribute("data-flag", "reject");
  await page.keyboard.press("u");
  await expect(card(1)).toHaveAttribute("data-flag", "");
  await page.keyboard.press("x");
  await expect(card(1)).toHaveAttribute("data-flag", "reject");
  await page.keyboard.press("ArrowRight");
  await expect(card(2)).toBeFocused();
  await page.keyboard.press("3");
  await expect(card(2)).toHaveAccessibleName(/3 of 5 stars/);
  await expect.poll(() => serverRating(page, ids[2])).toBe(6);

  // The flags outlive a reload; the rating comes back from the server.
  await page.reload();
  await page.getByRole("button", { name: "Cull", exact: true }).click();
  await expect(card(0)).toHaveAttribute("data-flag", "pick");
  await expect(card(1)).toHaveAttribute("data-flag", "reject");
  await expect(card(2)).toHaveAccessibleName(/3 of 5 stars/);

  // Filters narrow the grid at once.
  // feature:instant-filter
  const filters = page.getByRole("group", { name: "Show" });
  const filter = (name: string) => filters.getByRole("button", { name, exact: true });
  await filter("Picks").click();
  await expect(count).toHaveText(`1 of ${library.total} photos`);
  await expect(cards).toHaveCount(1);
  await expect(cards.first()).toHaveAttribute("data-media-id", ids[0]);
  await filter("Rejects").click();
  await expect(cards).toHaveCount(1);
  await expect(cards.first()).toHaveAttribute("data-media-id", ids[1]);
  await filter("Rated").click();
  await expect(count).toHaveText(`1 of ${library.total} photos`);
  await expect(cards.first()).toHaveAttribute("data-media-id", ids[2]);
  await filter("Unrated").click();
  await expect(count).toHaveText(`${library.total - 1} of ${library.total} photos`);
  await filter("All").click();
  await expect(cards).toHaveCount(library.total);

  // ? opens the grid's shortcut sheet; Escape closes it.
  // feature:cheat-sheet
  await card(0).focus();
  await page.keyboard.press("?");
  const sheet = page.getByRole("dialog", { name: "Keyboard shortcuts" });
  await expect(sheet).toBeVisible();
  await expect(sheet.getByTestId("photo-cull-sheet")).toContainText("Compare the selected photos");
  await page.keyboard.press("Escape");
  await expect(sheet).toBeHidden();

  // Select the first two photos and compare them. The pointer is parked off the panes, since the
  // loupe prefers a hovered pane over the focused one.
  // feature:synced-compare
  await page.mouse.move(0, 0);
  await card(0).focus();
  await page.keyboard.press("Space");
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("Space");
  await expect(card(0)).toHaveAttribute("aria-pressed", "true");
  await expect(card(1)).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("c");
  const section = page.getByRole("region", { name: "Photo culling" });
  await expect(section).toHaveAttribute("data-cull-context", "compare");
  const paneA = page.getByTestId("photo-cull-transform-A");
  const paneB = page.getByTestId("photo-cull-transform-B");

  // Locked: zoom moves both panes together.
  // feature:lock-zoom-position
  const lock = page.getByRole("button", { name: "Lock zoom and position" });
  await expect(lock).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("+");
  await expect(paneA).toHaveAttribute("data-scale", "1.5");
  await expect(paneB).toHaveAttribute("data-scale", "1.5");
  // Unlocked: zoom moves only the focused pane.
  await page.keyboard.press("l");
  await expect(lock).toHaveAttribute("aria-pressed", "false");
  await page.keyboard.press("+");
  await expect(paneA).toHaveAttribute("data-scale", "2.25");
  await expect(paneB).toHaveAttribute("data-scale", "1.5");

  // Holding Alt on pane B flashes photo A there; releasing restores B, transform unchanged.
  // feature:ab-loupe
  await page.keyboard.press("ArrowRight");
  const figureB = page.locator('figure[data-pane="B"]');
  await expect(figureB).toHaveAttribute("data-shown", ids[1]);
  await page.keyboard.down("Alt");
  await expect(section).toHaveAttribute("data-cull-context", "loupe");
  await expect(figureB).toHaveAttribute("data-shown", ids[0]);
  await expect(figureB.locator("figcaption")).toContainText("B showing A");
  await page.screenshot({ path: test.info().outputPath("cull-loupe.png") });
  await page.keyboard.up("Alt");
  await expect(section).toHaveAttribute("data-cull-context", "compare");
  await expect(figureB).toHaveAttribute("data-shown", ids[1]);
  await expect(paneB).toHaveAttribute("data-scale", "1.5");

  // Escape returns to the grid; 0 clears the rating on the server.
  await page.keyboard.press("Escape");
  await expect(section).toHaveAttribute("data-cull-context", "grid");
  await card(2).focus();
  await page.keyboard.press("0");
  await expect.poll(() => serverRating(page, ids[2])).toBe(0);

  expect(fatal).toEqual([]);
});
