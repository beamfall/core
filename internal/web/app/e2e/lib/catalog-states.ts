// The drivers of the Core Web render catalog (CORE-0057): one per state of
// ui-catalog/manifest.json. A driver reaches its state through the production router with
// stubbed data and returns once the state is on screen; catalog.spec.ts captures it at both
// governed viewports. Auth varies per state, so each driver names the storage state it needs.

import { readFileSync } from "node:fs";
import { join } from "node:path";
import { openPlayer } from "./player-fixture";
import { expect, type Locator, type Page } from "./test";
import { FIXTURE_ENTITY, routeFreshSetup, routeOperation } from "./ui-fixtures";

export type CatalogAuth = "none" | "viewer" | "manager" | "console";

export interface CatalogDriver {
  auth: CatalogAuth;
  drive: (page: Page) => Promise<void>;
  // Regions that carry the harness origin (its port differs per run); masked in the capture.
  mask?: (page: Page) => Locator[];
}

// The pairing banner prints the enrol address and an enrolment QR of the e2e origin.
const pairingOriginMask = (page: Page): Locator[] => [
  page.locator(".console-secret-row").filter({ hasText: "/enroll" }),
  page.locator("figure").filter({ hasText: "scan this" }),
];

// Patch fields of the current session read, so a seeded device shows as locked, revealed or
// managed without a second enrolled device.
async function patchSession(page: Page, patch: Record<string, unknown>): Promise<void> {
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
    if (!query.includes("currentSession")) return route.fallback();
    const response = await route.fetch();
    const json = await response.json();
    if (json?.data?.currentSession) Object.assign(json.data.currentSession, patch);
    return route.fulfill({ response, json });
  });
}

// The Devices table fills after the page paints; clicking before it does scrolls the page to a
// layout that then shifts, so the shot depends on timing.
async function openAccess(page: Page): Promise<void> {
  await page.goto("/web/console/access");
  // The device list starts folded.
  await page.getByRole("heading", { name: "Devices", exact: true }).click();
  await expect(page.getByText("Phone").first()).toBeVisible();
}

async function home(page: Page): Promise<void> {
  await page.goto("/web/");
  await expect(page.getByRole("banner")).toBeVisible();
  await expect(page.getByRole("heading", { level: 2 }).first()).toBeVisible();
}

// A routed page paints its h1 before its data: the Console and Manage shells render the heading
// outside the section's Suspense boundary, and a section shows "Loading..." or a skeleton until
// its first read settles. Ready means the h1 is up and no visible loading placeholder remains
// (a page held behind the admin unlock card keeps its own skeleton mounted but hidden).
async function pageDataReady(page: Page): Promise<void> {
  await expect(page.getByRole("heading", { level: 1 }).first()).toBeVisible();
  await expect(page.getByText(/^Loading\b/).filter({ visible: true })).toHaveCount(0);
  await expect(
    page.locator('[aria-busy="true"], [data-slot="skeleton"]').filter({ visible: true }),
  ).toHaveCount(0);
}

// A routed page: goto, then wait for the page's data (pageDataReady), and for `ready` where the
// page answers without any loading placeholder pageDataReady could wait out.
function routed(
  auth: CatalogAuth,
  path: string,
  setup?: (page: Page) => Promise<void>,
  ready?: (page: Page) => Promise<void>,
): CatalogDriver {
  return {
    auth,
    drive: async (page) => {
      await setup?.(page);
      await page.goto(path);
      await pageDataReady(page);
      await ready?.(page);
    },
  };
}

// A phone hides the page navigation behind the header's Navigation button.
async function openProfileSwitcher(page: Page): Promise<void> {
  await home(page);
  await page.getByRole("button", { name: /^Profile menu for/ }).click();
  await expect(page.getByRole("link", { name: "Switch profile" })).toBeVisible();
}

// The empty watch history routeVolatileData pins (MyPlayStats, MyPlayHistory) has rendered.
async function playsSettled(page: Page): Promise<void> {
  await expect(page.getByText("You have not played anything in this period.")).toBeVisible();
}

async function mockGraphqlDown(page: Page): Promise<void> {
  await page.route("**/api/graphql", (route) => route.abort("connectionrefused"));
}

// The demo clip, paused on a fixed frame with the transport chrome showing.
async function playing(page: Page): Promise<void> {
  const { video } = await openPlayer(page);
  await expect(page.locator(".bf-slider-buffered")).toHaveAttribute("style", "width: 100%;");
  await video.evaluate(async (el: HTMLVideoElement) => {
    el.pause();
    el.currentTime = 1;
    await new Promise((resolve) => el.addEventListener("seeked", resolve, { once: true }));
  });
  await page.mouse.move(10, 10);
}

async function openSettings(page: Page): Promise<void> {
  const gear = page.getByRole("button", { name: "Settings", exact: true });
  if ((await gear.getAttribute("aria-expanded")) !== "true") await gear.click();
  await expect(page.locator(".bf-settings")).toBeVisible();
}

function menuDriver(menu: string): CatalogDriver["drive"] {
  return async (page) => {
    await playing(page);
    await openSettings(page);
    const trigger = page
      .getByRole("combobox", { name: menu, exact: true })
      .or(page.getByRole("button", { name: menu, exact: true }))
      .first();
    await trigger.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("listbox", { name: menu })).toBeVisible();
  };
}

export const CATALOG_DRIVERS: Record<string, CatalogDriver> = {
  "enroll.signed-out": routed("none", "/web/enroll"),
  "enroll.invalid-code": {
    auth: "none",
    drive: async (page) => {
      await page.route("**/api/web/enroll", (route) => route.fulfill({ status: 401, json: {} }));
      await page.goto("/web/enroll");
      await page.getByRole("textbox", { name: "Pairing code" }).fill("ABCD-EFGH");
      await page
        .getByRole("button", { name: /connect/i })
        .first()
        .click();
      await expect(page.getByRole("alert")).toBeVisible();
    },
  },
  "browse.populated": {
    auth: "viewer",
    drive: async (page) => {
      await patchSession(page, { revealPinSet: false });
      await home(page);
      await expect(page.getByRole("button", { name: "Restrictions", exact: true })).toHaveCount(0);
    },
  },
  "browse.reveal-locked": {
    auth: "viewer",
    drive: async (page) => {
      await patchSession(page, { revealed: false, revealPinSet: true });
      await home(page);
      await expect(page.getByRole("button", { name: "Restrictions", exact: true })).toBeVisible();
    },
  },
  "browse.revealed": {
    auth: "viewer",
    drive: async (page) => {
      await patchSession(page, { revealed: true, revealPinSet: true });
      await home(page);
      await expect(page.getByText("Unlocked", { exact: true })).toBeVisible();
    },
  },
  "browse.managed": {
    auth: "manager",
    drive: async (page) => {
      await patchSession(page, { deviceRole: "MANAGER", profile: "Junior", revealPinSet: false });
      await home(page);
      await expect(page.getByRole("button", { name: "Restrictions", exact: true })).toHaveCount(0);
      await page.getByRole("button", { name: /^Profile menu for/ }).click();
      await expect(page.getByRole("link", { name: "Switch profile" })).toBeVisible();
      await expect(page.getByRole("button", { name: /Restrictions|Reveal/ })).toHaveCount(0);
    },
  },
  "browse.connection-lost": {
    auth: "viewer",
    drive: async (page) => {
      await home(page);
      await mockGraphqlDown(page);
      await page.evaluate(() => window.dispatchEvent(new Event("offline")));
      await page.reload().catch(() => undefined);
    },
  },
  "profile.switcher-open": { auth: "viewer", drive: openProfileSwitcher },
  "reveal.pin-entry": {
    auth: "viewer",
    drive: async (page) => {
      await patchSession(page, { revealed: false, revealPinSet: true });
      await home(page);
      await page.getByRole("button", { name: "Restrictions", exact: true }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
    },
  },
  "reveal.pin-denied": {
    auth: "viewer",
    drive: async (page) => {
      await patchSession(page, { revealed: false, revealPinSet: true });
      await routeOperation(page, "Reveal", { errors: [{ message: "incorrect pin" }] });
      await home(page);
      await page.getByRole("button", { name: "Restrictions", exact: true }).click();
      await page.getByLabel("PIN", { exact: true }).fill("0000");
      await page.getByRole("dialog").getByRole("button", { name: "Unlock" }).click();
      await expect(page.getByRole("dialog").getByText("That PIN is not right.")).toBeVisible();
    },
  },
  "entity-detail.populated": routed("viewer", `/web/entity/${FIXTURE_ENTITY.id}`, async (page) => {
    await routeOperation(page, "Entity", { data: { entity: FIXTURE_ENTITY } });
    await routeOperation(page, "MediaForEntity", { data: { mediaForEntity: [] } });
  }),
  "media-detail.populated": routed("viewer", "/web/media/media-alpha"),
  "see-all.populated": {
    auth: "viewer",
    drive: async (page) => {
      await home(page);
      await page.getByRole("link", { name: "See all" }).first().click();
      await expect(page).toHaveURL(/\/seeall\//);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    },
  },
  // Live search debounces, then asks the server, with no loading placeholder in between.
  "search.results": routed("viewer", "/web/search?q=sample", undefined, async (page) => {
    await expect(page.getByRole("heading", { name: "Search results" })).toBeAttached();
  }),
  "search.empty": routed("viewer", "/web/search?q=zzzznomatch", undefined, async (page) => {
    await expect(page.getByText(/^No results for/)).toBeVisible();
  }),
  "manage.libraries": routed("manager", "/web/manage/folders"),
  "manage.tags": routed("manager", "/web/manage/tags"),
  "promote.code-entry": routed("viewer", "/web/promote"),
  "console.locked": {
    auth: "manager",
    drive: async (page) => {
      await page.goto("/web/console");
      await expect(page.getByRole("button", { name: "Unlock server settings" })).toBeVisible();
    },
  },
  "console.unlocked": routed("console", "/web/console"),
  "player.transport-overlay": { auth: "viewer", drive: playing },
  "player.audio-menu": { auth: "viewer", drive: menuDriver("Audio") },
  "player.subtitle-menu": { auth: "viewer", drive: menuDriver("Subtitles") },
  "player.quality-menu": { auth: "viewer", drive: menuDriver("Quality") },
  "player.info-overlay": {
    auth: "viewer",
    drive: async (page) => {
      await playing(page);
      await openSettings(page);
      await page.getByRole("button", { name: "Playback details" }).click();
      await expect(page.getByRole("dialog", { name: "Acceptance review demo" })).toBeVisible();
    },
  },
  "player.terminal-hidden": {
    auth: "viewer",
    drive: async (page) => {
      await routeOperation(page, "Media", { data: { media: null } });
      await page.goto("/web/watch/media-restricted");
      await expect(page.getByRole("button", { name: "Back" }).first()).toBeVisible();
      await expect(page.locator("video")).toHaveCount(0);
    },
  },
  "player.decoded-frame": {
    auth: "viewer",
    drive: async (page) => {
      await playing(page);
      await page.locator("video").evaluate(async (el: HTMLVideoElement) => {
        el.currentTime = 1.6;
        await new Promise((resolve) => el.addEventListener("seeked", resolve, { once: true }));
      });
    },
  },
  "console.onboarding-wizard": routed("none", "/web/setup", routeFreshSetup),
  "console.admin-login": {
    auth: "manager",
    drive: async (page) => {
      await page.goto("/web/console");
      await page.getByLabel("Admin password").fill("not-the-admin-password");
      await page.getByRole("button", { name: "Unlock server settings" }).click();
      await expect(page.getByRole("alert")).toContainText("The admin password was not accepted.");
    },
  },
  "console.libraries": routed("console", "/web/console/libraries"),
  "console.plugins": routed("console", "/web/console/plugins"),
  "console.identification": routed("console", "/web/console/identification"),
  "console.profiles-access": routed("console", "/web/console/access"),
  "console.layout-editor": routed("console", "/web/console/navigation"),
  "console.restrictions": routed("console", "/web/console/restrictions"),
  "console.operations-jobs": routed("console", "/web/console/operations"),
  "console.operations-live-sessions": routed("console", "/web/console/sessions"),
  "console.operations-transcode": routed("console", "/web/console/config"),
  "console.operations-trash": routed("console", "/web/manage/trash"),
  "console.activity": routed("console", "/web/console/activity"),
  // The watch-history card stays blank until both play reads answer, with no placeholder.
  "mydata.export": routed("viewer", "/web/mydata", undefined, playsSettled),
  "mydata.delete-confirm": {
    auth: "viewer",
    drive: async (page) => {
      // The native confirm() is browser chrome and never in a page screenshot, so
      // the shot is the PIN confirmation the server asks for next.
      page.on("dialog", (dialog) => void dialog.accept());
      await routeOperation(page, "DeleteMyEngagement", {
        errors: [{ message: "reveal PIN required" }],
      });
      await page.goto("/web/mydata");
      await expect(page.getByText("This browser")).toBeVisible();
      await playsSettled(page);
      await page.getByText("Delete my engagement", { exact: true }).click();
      await page.getByRole("button", { name: "Delete all my engagement" }).click();
      await expect(page.getByRole("dialog")).toBeVisible();
    },
  },
  "migration-wizard.empty": routed("console", "/web/console/migrate", async (page) => {
    await routeOperation(page, "Importers", { data: { importers: [] } });
  }),
  "migration-wizard.run-confirm": {
    auth: "console",
    drive: async (page) => {
      await page.goto("/web/console/migrate");
      await page.getByRole("button", { name: "Configure" }).first().click();
      await page.getByRole("textbox", { name: "File to import" }).fill("/exports/plex/library.db");
      await expect(page.getByRole("button", { name: "Run import" })).toBeEnabled();
    },
  },
  "pairing-mint.viewer-code": {
    auth: "console",
    mask: pairingOriginMask,
    drive: async (page) => {
      await page.route("**/api/pairing-codes", (route) =>
        route.fulfill({ json: { code: "K7QM-4TXD", expiresAt: "2026-12-01T12:10:00Z" } }),
      );
      await openAccess(page);
      await page.getByRole("button", { name: "Viewer code" }).click();
      await expect(page.getByText("K7QM-4TXD")).toBeVisible();
    },
  },
  "pairing-mint.manager-code": {
    auth: "console",
    mask: pairingOriginMask,
    drive: async (page) => {
      await page.route("**/api/pairing-codes", (route) =>
        route.fulfill({ json: { code: "R2NB-9WLP", expiresAt: "2026-12-01T12:10:00Z" } }),
      );
      await openAccess(page);
      await page.getByRole("button", { name: "Manager code", exact: true }).click();
      await page.getByRole("alertdialog").getByRole("button", { name: "Manager code" }).click();
      await expect(page.getByText("R2NB-9WLP")).toBeVisible();
    },
  },
  "pairing-mint.error": {
    auth: "console",
    drive: async (page) => {
      await page.route("**/api/pairing-codes", (route) =>
        route.fulfill({ status: 500, json: { error: "mint failed" } }),
      );
      await openAccess(page);
      await page.getByRole("button", { name: "Viewer code", exact: true }).click();
      // The mint has no error surface (Devices.tsx has no catch): a failed mint
      // leaves the card without a code.
      await expect(page.getByRole("button", { name: "Viewer code", exact: true })).toBeEnabled();
    },
  },
};

export const manifestPath = join(
  import.meta.dirname,
  "..",
  "..",
  "..",
  "..",
  "..",
  "ui-catalog",
  "manifest.json",
);
export const readManifest = (): { id: string; status: string }[] =>
  JSON.parse(readFileSync(manifestPath, "utf8"));
