// UIFIX-COREWEB-RENDER-CATALOG-1 (CORE-0057): record every Core Web catalog
// state that used to sit in ui-catalog/manifest.json as `listed` with no
// render. Each state drives the production router against the harness
// server (development seed plus the routed fixture its row names) and
// records one golden per governed viewport. A missing route, a blank root or
// an absent readiness marker fails the state; script/ui-catalog.sh verify
// then binds the goldens to the manifest. Player states stay with CORE-0045.
import { join } from "node:path";
import { expect, type Locator, type Page } from "@playwright/test";
import { hideBuildLabel } from "./lib/archived-visual-parity";
import { RENDER_STATES, RENDER_VIEWPORTS } from "./lib/render-catalog.mjs";
import { harnessAuthDir } from "./lib/spec";
import { test } from "./lib/test";
import { settleFrames, waitForSplashHandoff } from "./lib/visual-parity";

type Row = { state: string; auth: string; path: string };
// A driver brings the page to its state and returns the regions to mask.
type Driver = (page: Page, row: Row) => Promise<Locator[] | undefined>;

const REVEAL_PIN = "1234";
const UNENROLLED = { cookies: [], origins: [] };

async function routeOperation(page: Page, operation: string, reply: unknown): Promise<void> {
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
    if (new RegExp(`\\b(query|mutation) ${operation}\\b`).test(query)) {
      await route.fulfill({ contentType: "application/json", body: JSON.stringify(reply) });
      return;
    }
    await route.fallback();
  });
}

async function heading(page: Page, name: string | RegExp): Promise<void> {
  await expect(page.getByRole("heading", { name, level: 1 }).first()).toBeVisible();
}

// The seeded library's "all" grid: the leak-proof locked view and its revealed twin.
async function libraryAll(page: Page): Promise<void> {
  await page.goto("/web/");
  if ((page.viewportSize()?.width ?? Infinity) <= 760) {
    await page.getByRole("button", { name: "Navigation" }).click();
  }
  const link = page.locator('a[href*="/n/library-local"]').first();
  await link.waitFor({ state: "attached" });
  const href = (await link.getAttribute("href")) ?? "";
  expect(href, "the seeded library node link").toContain("/n/library-local");
  await page.goto(`${href.replace(/\/$/, "")}/all`);
  await expect(page.getByText("Sample Media").first()).toBeVisible();
}

async function openReveal(page: Page, pin: string): Promise<void> {
  await page.getByRole("button", { name: "Restrictions" }).first().click();
  const dialog = page.getByRole("dialog", { name: "Restrictions" });
  await dialog.getByLabel("PIN").fill(pin);
  await dialog.getByRole("button", { name: "Reveal" }).click();
}

const ENTITY = {
  id: "render-entity",
  kind: "series",
  kindDisplayName: "Series",
  title: "Render Catalog Series",
  archetype: "container",
  audioForm: null,
  subscriptionID: null,
  artworkSlots: [],
  fields: [{ name: "year", type: "int", value: "2026", label: "Year" }],
  relatedEntities: [],
};

const visit: Driver = async (page, row) => {
  await page.goto(`/web${row.path}`);
  await expect(page.locator("h1").first()).toBeVisible();
  await expect(page.getByText("Not available", { exact: true })).toHaveCount(0);
  return undefined;
};

async function expandCard(page: Page, row: Row, title: string): Promise<void> {
  await visit(page, row);
  await page.getByRole("heading", { name: title, level: 2 }).click();
}

const enroll: Driver = async (page) => {
  await page.goto("/web/");
  await expect(page.getByRole("button", { name: "Connect" })).toBeVisible();
  return undefined;
};

const search =
  (query: string, ready: (page: Page) => Locator): Driver =>
  async (page, row) => {
    await visit(page, row);
    const box = page.getByRole("searchbox").first();
    await box.fill(query);
    await box.press("Enter");
    await expect(ready(page)).toBeVisible();
    return undefined;
  };

// Mint a code; the code, its link, countdown and QR change every run, so they are masked.
const mint =
  (label: string): Driver =>
  async (page, row) => {
    await visit(page, row);
    await page.getByRole("button", { name: label, exact: true }).click();
    const confirm = page.getByRole("alertdialog");
    if (await confirm.isVisible().catch(() => false)) {
      await confirm.getByRole("button").last().click();
    }
    const panel = page.locator(".console-secret");
    await expect(panel.locator(".console-secret-code")).toBeVisible();
    return [
      panel.locator("code"),
      panel.locator("[role=timer]"),
      panel.locator("input"),
      panel.locator(".size-40"),
    ];
  };

const DRIVERS: Record<string, Driver> = {
  "enroll.signed-out": enroll,
  "enroll.invalid-code": async (page) => {
    await enroll(page, { state: "", auth: "", path: "" });
    await page.getByRole("textbox", { name: "Pairing code" }).fill("ZZZZ-ZZZZ");
    await page.getByRole("button", { name: "Connect" }).click();
    await expect(page.getByText("That pairing code is not valid.")).toBeVisible();
    return undefined;
  },
  "browse.reveal-locked": async (page) => {
    await libraryAll(page);
    await expect(page.getByText("Archive Media")).toHaveCount(0);
    return undefined;
  },
  "browse.revealed": async (page, row) => {
    await visit(page, row);
    await openReveal(page, REVEAL_PIN);
    await expect(page.getByRole("button", { name: "Relock" }).first()).toBeVisible();
    await expect(page.getByText("Archive Media").first()).toBeVisible();
    return undefined;
  },
  "browse.connection-lost": async (page, row) => {
    await page.route("**/api/graphql", async (route) => {
      const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
      if (/\bquery HomeLibraries\b/.test(query)) return route.abort("internetdisconnected");
      return route.fallback();
    });
    await page.goto(`/web${row.path}`);
    await expect(page.getByText(/^Connection lost\./)).toBeVisible();
    return undefined;
  },
  "reveal.pin-entry": async (page, row) => {
    await visit(page, row);
    await page.getByRole("button", { name: "Restrictions" }).first().click();
    await expect(
      page.getByRole("dialog", { name: "Restrictions" }).getByLabel("PIN"),
    ).toBeVisible();
    return undefined;
  },
  "reveal.pin-denied": async (page, row) => {
    await visit(page, row);
    await openReveal(page, "0000");
    const dialog = page.getByRole("dialog", { name: "Restrictions" });
    await expect(dialog.getByText("That PIN is not right.")).toBeVisible();
    await expect(page.getByRole("button", { name: "Relock" })).toHaveCount(0);
    return undefined;
  },
  "entity-detail.populated": async (page, row) => {
    await routeOperation(page, "Entity", { data: { entity: ENTITY } });
    await page.goto(`/web${row.path}`);
    await heading(page, ENTITY.title);
    return undefined;
  },
  "see-all.populated": async (page) => {
    await page.goto("/web/");
    await page.getByText("See all", { exact: true }).first().click();
    await expect(page).toHaveURL(/\/seeall\//);
    await expect(page.getByText("Sample Media").first()).toBeVisible();
    return undefined;
  },
  "search.results": search("Sample", (page) =>
    page.getByRole("main").getByText("Sample Media").first(),
  ),
  "search.empty": search("zzqx-no-match", (page) =>
    page.getByRole("main").getByRole("status").first(),
  ),
  "manage.tags": async (page, row) => {
    await routeOperation(page, "Tags", { data: { tags: FIXTURE_TAGS } });
    return visit(page, row);
  },
  "player.terminal-hidden": async (page, row) => {
    await page.goto(`/web${row.path}`);
    await expect(page.getByText(/back to browse/i).first()).toBeVisible();
    await expect(page.getByText("Archive Media")).toHaveCount(0);
    return undefined;
  },
  "console.onboarding-wizard": async (page, row) => {
    await page.route("**/api/setup", (route) =>
      route.fulfill({ contentType: "application/json", body: JSON.stringify({ required: true }) }),
    );
    return visit(page, row);
  },
  "console.admin-login": async (page, row) => {
    // The re-auth form mid-entry (masked characters), so it records apart
    // from console.locked's empty gate; nothing is submitted.
    await page.goto(`/web${row.path}`);
    const field = page.getByLabel(/admin password/i).first();
    await field.fill("render-catalog");
    await expect(field).toHaveValue("render-catalog");
    return undefined;
  },
  "mydata.delete-confirm": async (page, row) => {
    // The first confirm is the browser's native dialog (no DOM to record); the
    // rendered confirm is the PIN gate the server's refusal opens. The mutation
    // is answered here, so nothing is deleted.
    await routeOperation(page, "DeleteMyEngagement", {
      errors: [{ message: "reveal pin required" }],
    });
    page.once("dialog", (dialog) => void dialog.accept());
    await expandCard(page, row, "Delete my engagement");
    await page.getByRole("button", { name: "Delete all my engagement" }).click();
    await expect(
      page.getByRole("dialog", { name: "Delete my engagement" }).getByLabel("PIN"),
    ).toBeVisible();
    return undefined;
  },
  "migration-wizard.run-confirm": async (page, row) => {
    await routeOperation(page, "Importers", { data: { importers: [FIXTURE_IMPORTER] } });
    await visit(page, row);
    await page.getByRole("button", { name: "Configure" }).first().click();
    await expect(page.getByRole("button", { name: "Run import" })).toBeVisible();
    return undefined;
  },
  "mydata.export": async (page, row) => {
    await expandCard(page, row, "Export my engagement");
    await expect(page.getByRole("button", { name: "Download my data" })).toBeVisible();
    return undefined;
  },
  "pairing-mint.viewer-code": mint("Viewer code"),
  "pairing-mint.manager-code": mint("Manager code"),
  "pairing-mint.error": async (page, row) => {
    await page.route("**/api/pairing-codes", (route) =>
      route.fulfill({ status: 500, contentType: "application/json", body: "{}" }),
    );
    await visit(page, row);
    const failed = page.waitForResponse("**/api/pairing-codes");
    await page.getByRole("button", { name: "Viewer code", exact: true }).click();
    expect((await failed).status()).toBe(500);
    await expect(page.getByRole("button", { name: "Viewer code", exact: true })).toBeEnabled();
    await expect(page.locator(".console-secret")).toHaveCount(0);
    return undefined;
  },
};

const FIXTURE_TAGS = [
  { id: "tag-fav", name: "Favorites", assignmentCount: 42 },
  { id: "tag-week", name: "This week", parentTagID: "tag-fav", assignmentCount: 5 },
  { id: "tag-arc", name: "Archive", assignmentCount: 96 },
].map((tag) => ({
  parentTagID: null,
  trashedAt: null,
  createdAt: "2026-10-01T00:00:00Z",
  updatedAt: "2026-10-01T00:00:00Z",
  ...tag,
}));

const FIXTURE_IMPORTER = {
  pluginID: "render-catalog-plugin",
  id: "render-catalog-importer",
  displayName: "Render Catalog Importer",
  categories: ["watch-history"],
  input: "export-file",
  conflict: "additive",
  credentialRef: "",
  credentialRequired: false,
  credentialConfigured: false,
  credentialStatus: null,
};

// The normalized seams: every <time>, live host load, and the rows that carry
// per-run random IDs or session expiries (enrolled devices, active sessions),
// plus the per-driver masks (minted codes). Nothing else may vary per run.
const volatile = (page: Page): Locator[] => [
  page.locator("time"),
  page.locator(".console-chart-now"),
  page.locator("tbody").filter({ hasText: /ID …/ }),
  page.locator("ul, ol").filter({ hasText: /· Expires / }),
];
async function shoot(page: Page, state: string, masks: Locator[]): Promise<void> {
  await waitForSplashHandoff(page);
  await hideBuildLabel(page);
  await page.evaluate(() => document.fonts.ready);
  await settleFrames(page);
  const text = await page.evaluate(() => document.getElementById("root")?.innerText.trim() ?? "");
  expect(text.length, `${state}: the app root rendered content`).toBeGreaterThan(0);

  await expect(page).toHaveScreenshot(`${state}.png`, {
    animations: "disabled",
    caret: "hide",
    scale: "css",
    maxDiffPixels: 0,
    mask: [...volatile(page), ...masks],
  });
}

const storageFor = (auth: string) =>
  auth === "unenrolled" ? UNENROLLED : join(harnessAuthDir(), `${auth}.json`);

for (const row of RENDER_STATES as readonly Row[]) {
  test.describe(`render catalog ${row.state}`, () => {
    test.use({ storageState: storageFor(row.auth) });
    test(`render catalog records ${row.state}`, async ({ page }, testInfo) => {
      const viewport = (RENDER_VIEWPORTS as Record<string, { width: number; height: number }>)[
        testInfo.project.name
      ];
      expect(viewport, "a render-catalog project").toBeTruthy();
      expect(page.viewportSize()).toEqual({ width: viewport.width, height: viewport.height });
      try {
        const masks = (await (DRIVERS[row.state] ?? visit)(page, row)) ?? [];
        await shoot(page, row.state, masks);
      } finally {
        // A reveal lives on the shared seeded session: relock it for every later state.
        const relock = page.getByRole("button", { name: "Relock" }).first();
        if (await relock.isVisible().catch(() => false)) {
          await relock.click();
          await expect(page.getByRole("button", { name: "Restrictions" }).first()).toBeVisible();
        }
      }
    });
  });
}
