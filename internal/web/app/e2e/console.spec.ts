import { mkdtempSync, rmSync, unlinkSync, utimesSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { graphqlWithSeedManager } from "./lib/harness";
import {
  collectFatalErrors,
  expectBodyTextContrastsBackground,
  expectForcedColorsActive,
  harnessState,
} from "./lib/spec";
import { expect, type Page, test } from "./lib/test";
import { coverUiStates } from "./lib/ui-state-coverage";
import {
  expectLocatorVisualParity,
  expectVisualParity,
  openSelectState,
} from "./lib/visual-parity";

// CONSOLE area (ADR-0007 §4): the operator surface, gated by both the MANAGER
// role AND an Admin Session. The "console" project ships the manager browser's
// storageState with an Admin Session already opened server-side (global-setup
// verifyAdminSession), so the AdminGate renders unlocked and each section's data
// loads. Every section asserts its <h2> heading renders and no fatal error fires.
//
// The whole describe skips when the server has no admin password (an external
// BEAMFALL_E2E_URL started without BEAMFALL_ADMIN_PASSWORD — e.g. the
// orchestrator's 8810). The self-booted gate server always has it.
const { adminAvailable } = harnessState();

const HEALTH_LIBRARY_TITLE = "Health Library";

async function seedLibraryHealthDrilldownData(): Promise<() => Promise<void>> {
  const { baseURL } = harnessState();
  // The scan job may be claimed by the server's own background worker before
  // this helper gets to drain it, in which case `runJob` reports "no runnable
  // job". Either path is fine as long as the job reaches a terminal state, so
  // poll the queue instead of assuming the manual drain always wins the race.
  const jobIsSettled = async (expectedID: string): Promise<boolean> => {
    const data = (await graphqlWithSeedManager(
      baseURL,
      "query Jobs { jobs { id status } }",
      {},
    )) as { jobs?: { id?: string; status?: string }[] };
    const job = data.jobs?.find((row) => row.id === expectedID);
    return job !== undefined && !["queued", "running", "yielded"].includes(job.status ?? "");
  };
  const runQueuedJob = async (expectedID: string) => {
    for (let attempt = 0; attempt < 40; attempt += 1) {
      try {
        const data = (await graphqlWithSeedManager(
          baseURL,
          "mutation RunJob { runJob { id status } }",
          {},
        )) as { runJob?: { id?: string; status?: string } };
        if (data.runJob?.id === expectedID) return;
      } catch (err) {
        if (!/no runnable job/.test(String(err))) throw err;
      }
      if (await jobIsSettled(expectedID)) return;
      await new Promise((resolve) => setTimeout(resolve, 250));
    }
    const final = (await graphqlWithSeedManager(
      baseURL,
      "query Job($id: String!) { job(id: $id) { id status error } }",
      { id: expectedID },
    )) as { job?: { status?: string; error?: string } };
    throw new Error(
      `scan job ${expectedID} did not complete: ${final.job?.status ?? "missing"} ${final.job?.error ?? ""}`,
    );
  };
  const root = mkdtempSync(join(tmpdir(), "beamfall-health-e2e-"));
  const old = new Date(Date.now() - 10_000);
  const writeMedia = (name: string, content: string | Buffer) => {
    const path = join(root, name);
    writeFileSync(path, content);
    utimesSync(path, old, old);
    return path;
  };
  const duplicateA = Buffer.alloc(16);
  duplicateA.writeBigUInt64LE(1n, 0);
  duplicateA.writeBigUInt64LE(2n, 8);
  const duplicateB = Buffer.alloc(16);
  duplicateB.writeBigUInt64LE(0n, 0);
  duplicateB.writeBigUInt64LE(3n, 8);
  const broken = writeMedia("broken-health.mp4", "broken fixture");
  writeMedia("alpha-health.mp4", duplicateA);
  writeMedia("omega-health.mp4", duplicateB);
  writeMedia("unmatched-health.mp4", "unmatched fixture");

  // A Library of its own: the drilldown merges duplicates and trashes broken
  // files, which on the seeded Local Library would move media-alpha to Trash
  // and break every later spec that opens it.
  const created = (await graphqlWithSeedManager(
    baseURL,
    "mutation C($title: String!, $roots: [String!]) { createLibrary(title: $title, roots: $roots) { id } }",
    { title: HEALTH_LIBRARY_TITLE, roots: [root] },
  )) as { createLibrary?: { id?: string } };
  const libraryID = created.createLibrary?.id;
  if (!libraryID) throw new Error(`createLibrary returned ${JSON.stringify(created)}`);
  const firstScan = (await graphqlWithSeedManager(
    baseURL,
    "mutation Scan($libraryID: String!, $root: String!) { scanLibrary(libraryID: $libraryID, root: $root) { id status } }",
    { libraryID, root },
  )) as { scanLibrary?: { id?: string } };
  await runQueuedJob(firstScan.scanLibrary?.id ?? "");

  unlinkSync(broken);
  const secondScan = (await graphqlWithSeedManager(
    baseURL,
    "mutation Rescan($libraryID: String!, $root: String!) { scanLibrary(libraryID: $libraryID, root: $root) { id status } }",
    { libraryID, root },
  )) as { scanLibrary?: { id?: string } };
  await runQueuedJob(secondScan.scanLibrary?.id ?? "");

  // Keep the watched root alive until the assertions finish. Removing it here
  // makes the watcher mark every seeded file missing, hiding duplicate groups.
  return async () => {
    try {
      await graphqlWithSeedManager(
        baseURL,
        "mutation D($libraryID: String!) { deleteLibrary(libraryID: $libraryID) }",
        { libraryID },
      );
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  };
}

test.describe("console", () => {
  test.skip(
    !adminAvailable,
    "no admin password on this server — Admin Session cannot be opened; " +
      "boot the gate server (no BEAMFALL_E2E_URL) for Console coverage.",
  );

  async function gotoConsole(page: Page, route: string): Promise<void> {
    await page.goto(`/web/console${route ? `/${route}` : ""}`);
    // The Console section nav is only present once the AdminGate is unlocked;
    // its presence proves the Admin Session resolved.
    await expect(page.getByRole("navigation", { name: "Server" })).toBeVisible();
  }

  test("the library folder browser opens, shows where it is and closes on Escape", async ({
    page,
  }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "libraries");
    const browse = page.getByRole("button", { name: "Browse" }).first();
    await browse.click();

    const browser = page.getByRole("group", { name: "Folder browser" });
    await expect(browser).toBeVisible();
    await expect(browser.getByRole("navigation", { name: "Current location" })).toContainText(
      "Locations",
    );
    await expect(browser.getByRole("button", { name: "Add this folder" })).toBeDisabled();
    await page.keyboard.press("Escape");

    await expect(browser).toHaveCount(0);
    await expect(browse).toBeFocused();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("admin gate is unlocked and the section nav renders", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "");
    // The unlock form must NOT be present (we are past the gate).
    await expect(page.getByRole("button", { name: "Unlock server settings" })).toHaveCount(0);
    // The index route titles itself Overview (its sr-only h1).
    await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("on a phone the session controls fold to one row above the section title", async ({
    page,
  }) => {
    // CORE-4060: at 390x844 each section title starts in the top quarter of the
    // screen, and the advanced switch and Lock Console stay one tap away.
    await page.setViewportSize({ width: 390, height: 844 });
    for (const route of ["libraries", "health", "activity"]) {
      await gotoConsole(page, route);
      await expect(page.getByRole("switch", { name: "Show advanced settings" })).toBeVisible();
      await expect(page.getByRole("button", { name: "Lock server settings" })).toBeVisible();
      // Keep the workspace title available to heading navigation without a second visible banner.
      const heading = page.locator(".console-content").getByRole("heading", { level: 1 });
      await expect(heading).toHaveAccessibleName(/\S/);
      const title = page.locator(".console-content").getByRole("heading", { level: 2 }).first();
      await expect(title).toBeVisible();
      const box = await title.boundingBox();
      expect(box?.y ?? Number.POSITIVE_INFINITY).toBeLessThan(844 / 4);
    }
  });

  test("a failed admin-session read shows a retryable error, not the lock form", async ({
    page,
  }) => {
    // CORE-0258: the first AdminSession read answers 500; Retry reads the real session.
    let failed = false;
    await page.route("**/api/graphql", async (route) => {
      const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
      if (!failed && /\bquery AdminSession\b/.test(query)) {
        failed = true;
        await route.fulfill({ status: 500, contentType: "application/json", body: "{}" });
        return;
      }
      await route.fallback();
    });
    await page.goto("/web/console");
    await expect(page.getByRole("alert")).toContainText("Could not reach the server.");
    await expect(page.getByLabel("Admin password")).toHaveCount(0);
    await page.getByRole("button", { name: "Retry" }).click();
    await expect(page.getByRole("navigation", { name: "Server" })).toBeVisible();
  });

  test("accessibility variant: Console supports high contrast", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await page.emulateMedia({ forcedColors: "active", contrast: "more" });
    await gotoConsole(page, "");

    await expectForcedColorsActive(page);
    await expect(page.getByRole("heading", { level: 1, name: "Overview" })).toBeVisible();
    await expectBodyTextContrastsBackground(page);
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("Beamfall Console exposes local Core management sections", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "");
    const nav = page.getByRole("navigation", { name: "Server" });
    // The Normal rail (CORE-1117): every first-run and recovery destination, no expert ones.
    const normal = [
      "Overview",
      "Operations",
      "Live sessions",
      "Library health",
      "Libraries",
      "Sources",
      "Plugins",
      "Profiles & access",
      "Parental controls",
      "Remote access",
      "Backups",
      "Update notifications",
      "Playback",
    ];
    const advanced = [
      "Activity",
      "API keys & tokens",
      "Webhooks",
      "Leaving soon rules",
      "Optional features",
    ];
    for (const label of normal) {
      await expect(nav.getByRole("link", { name: label, exact: true })).toBeVisible();
    }
    for (const label of advanced) {
      await expect(nav.getByRole("link", { name: label, exact: true })).toHaveCount(0);
    }
    // The one "Show advanced settings" switch reveals the expert destinations and persists.
    await page.getByRole("switch", { name: "Show advanced settings" }).click();
    for (const label of advanced) {
      await expect(nav.getByRole("link", { name: label, exact: true })).toBeVisible();
    }
    await page.reload();
    await expect(nav.getByRole("link", { name: "API keys & tokens", exact: true })).toBeVisible();
    await expect(page.getByText("beamfall-web")).toHaveCount(0);
    await expect(page.getByText(/checkout|pricing|entitlement/i)).toHaveCount(0);
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("visual parity covers shared Console Select and alert dialog states", async ({
    page,
  }, testInfo) => {
    await gotoConsole(page, "access");
    await expect(page.getByRole("heading", { level: 2, name: "Profiles" })).toBeVisible();

    const kind = page.getByRole("combobox", { name: "Profile type" }).first();
    await openSelectState(page, kind, "Adult");
    await expectLocatorVisualParity(
      page.locator('[data-slot="select-content"]'),
      testInfo,
      "console-kind-select-open-focused-selected",
    );
    await page.keyboard.press("Escape");

    await page.getByRole("button", { name: "Disable" }).first().click();
    const alertDialog = page.getByRole("alertdialog", { name: "Disable this profile?" });
    await expect(alertDialog).toBeVisible();
    const cancel = alertDialog.getByRole("button", { name: "Cancel" });
    await cancel.focus();
    await expect(cancel).toBeFocused();
    // The Devices table's "current device" flag oscillates across refreshes
    // (the first E2E manager row's "This device" chip and Demote/Revoke
    // actions swap — see CONSOLE-DEVICE-CURRENT-FLAP-1). Masking only the
    // name/chip and action cells is not enough: the optional chip changes that
    // cell's intrinsic width, and a table's column widths are shared, so the
    // Role/State cells shift horizontally and their pixels differ even though
    // their text is identical. Mask the whole row; every cell's text stays
    // asserted below, so the mask drops pixels, not coverage.
    // (Role queries can't find it here: the open alert dialog marks the app
    // root aria-hidden, so match by element + text instead.)
    const devicesSection = page
      .locator(".console-section")
      .filter({ has: page.locator("h2", { hasText: /^Devices$/ }) });
    await expect(devicesSection).toHaveCount(1);
    const deviceRows = devicesSection.locator('[data-slot="table-body"] > [data-slot="table-row"]');
    await expect.poll(() => deviceRows.count()).toBeGreaterThanOrEqual(3);
    const deviceRow = (name: string) =>
      devicesSection
        .locator('[data-slot="table-cell"]:first-child')
        .filter({ hasText: new RegExp(`^${name}`) })
        .locator("..");
    // Rows are ordered by device name, so a browser enrolled by an earlier test
    // ("Chrome on Windows") can sort above the seeded manager: select it by name.
    const currentDeviceRow = deviceRow("E2E manager").first();
    const tvRow = deviceRow("TV");
    const revokedRow = deviceRow("Revoked");
    await expect(tvRow).toHaveCount(1);
    await expect(revokedRow).toHaveCount(1);

    const currentDeviceCells = currentDeviceRow.locator(':scope > [data-slot="table-cell"]');
    const tvCells = tvRow.locator(':scope > [data-slot="table-cell"]');
    const revokedCells = revokedRow.locator(':scope > [data-slot="table-cell"]');
    await expect(currentDeviceCells).toHaveCount(4);
    await expect(tvCells).toHaveCount(4);
    await expect(revokedCells).toHaveCount(4);
    await expect(currentDeviceCells.nth(0)).toContainText("E2E manager");
    await expect(currentDeviceCells.nth(1)).toHaveText("Manager");
    await expect(currentDeviceCells.nth(2)).toHaveText("Active");
    await expect(tvCells.nth(0)).toContainText("TV");
    await expect(tvCells.nth(1)).toHaveText("Viewer");
    await expect(tvCells.nth(2)).toHaveText("Active");
    await expect(tvCells.nth(3).locator("button")).toHaveText([
      "Use as a player display",
      "Promote",
      "Revoke",
    ]);
    await expect(revokedCells.nth(0)).toContainText("Revoked");
    await expect(revokedCells.nth(1)).toHaveText("Viewer");
    await expect(revokedCells.nth(2)).toHaveText("Revoked");
    await expect(revokedCells.nth(3).locator("button")).toHaveCount(0);

    const currentDeviceChip = currentDeviceCells.nth(0).locator(".status-chip", {
      hasText: "This device",
    });
    const managerActions = currentDeviceCells.nth(3).locator("button");
    if ((await currentDeviceChip.count()) === 1) {
      await expect(currentDeviceChip).toHaveText("This device");
      await expect(managerActions).toHaveCount(0);
    } else {
      await expect(managerActions).toHaveText(["Use as a player display", "Demote", "Revoke"]);
    }
    await expect(alertDialog).toContainText("This can’t be undone from the web app yet.");
    await expect(page.locator("h2", { hasText: "Profiles" })).toBeVisible();
    await expect(devicesSection).toContainText("Devices");
    await expectVisualParity(page, testInfo, "console-alert-dialog-open-focused", {
      archivedSubject: alertDialog,
      // Every row, not just the first: with the compact shell the table sits in
      // the viewport, and the number of E2E manager rows above the fold depends
      // on which earlier tests enrolled a device. Each row's text is asserted above.
      // The top-bar Admin Session badge counts down, so its pixels follow the clock; the
      // route-identity test asserts it.
      mask: [
        devicesSection.locator('[data-slot="table-body"]'),
        page.locator(".bf-header .console-admin-badge"),
      ],
    });
  });

  // Each Console section: route → expected <h2> heading text.
  const SECTIONS: { route: string; heading: string }[] = [
    { route: "libraries", heading: "File libraries" },
    { route: "sources", heading: "Playlists and feeds" },
    { route: "plugins", heading: "Plugins" },
    { route: "config", heading: "Playback" },
    { route: "access", heading: "Profiles" },
    { route: "schedules", heading: "Rating limits" },
    { route: "operations", heading: "Job queue" },
    { route: "sessions", heading: "Live sessions" },
    { route: "updates", heading: "New versions" },
    { route: "migrate", heading: "Migration wizard" },
    { route: "health", heading: "Library health" },
    { route: "remote", heading: "Remote access" },
    { route: "api", heading: "API tokens" },
    { route: "activity", heading: "Activity" },
  ];

  for (const { route, heading } of SECTIONS) {
    test(`console/${route} renders its data without error`, async ({ page }) => {
      const errors = collectFatalErrors(page);
      await gotoConsole(page, route);
      await expect(page.getByRole("heading", { level: 2, name: heading }).first()).toBeVisible();
      expect(errors, errors.join("\n")).toEqual([]);
    });
  }

  // CORE-0059: each route keeps its own surface across direct links, refresh and history, and the
  // Admin Session shows in the top bar with its expiry.
  test("direct links, refresh and back/forward keep each route's identity", async ({ page }) => {
    const errors = collectFatalErrors(page);
    const h2 = (name: string) => page.getByRole("heading", { level: 2, name }).first();
    const badge = page.locator(".bf-header .console-admin-badge");

    await gotoConsole(page, "sessions");
    await expect(h2("Live sessions")).toBeVisible();
    await expect(badge).toBeVisible();
    await expect(badge).toContainText("Admin session");

    await gotoConsole(page, "updates");
    await expect(h2("New versions")).toBeVisible();
    await gotoConsole(page, "migrate");
    await expect(h2("Migration wizard")).toBeVisible();

    await page.reload();
    await expect(h2("Migration wizard")).toBeVisible();
    await page.goBack();
    await expect(page).toHaveURL(/\/console\/updates$/);
    await expect(h2("New versions")).toBeVisible();
    await expect(h2("Live sessions")).toHaveCount(0);
    await page.goBack();
    await expect(page).toHaveURL(/\/console\/sessions$/);
    await expect(h2("Live sessions")).toBeVisible();
    await page.goForward();
    await expect(h2("New versions")).toBeVisible();
    await expect(badge).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("console/config exposes hardware transcoding controls", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "config");

    await expect(page.getByRole("heading", { level: 2, name: "Playback" })).toBeVisible();
    // The on/off switch is the Normal control; codec, quality and device are Advanced unless the
    // server already has a value for them (CORE-1117).
    await expect(page.getByText("Hardware transcoding").first()).toBeVisible();
    await expect(page.getByRole("switch", { name: "Hardware acceleration" })).toBeVisible();
    await page.getByRole("switch", { name: "Show advanced settings" }).click();
    // Codec and quality are dropdowns (CORE-2445); the device path stays free text.
    for (const label of ["Codec", "Quality"]) {
      await expect(page.getByRole("combobox", { name: label })).toBeVisible();
    }
    await expect(page.getByRole("textbox", { name: "Device" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Save", exact: true })).toHaveCount(1);
    expect(errors, errors.join("\n")).toEqual([]);
  });

  // One destination per surface (console IA §3): live sessions, update
  // awareness (Maintain › Updates) and the job queue (Monitor › Operations).
  test("console/sessions exposes live session rows", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "sessions");

    await expect(page.getByRole("heading", { level: 2, name: "Live sessions" })).toBeVisible();
    await expect(page.getByText(/No active sessions|Terminate|Restricted/i).first()).toBeVisible();
    await expect(page.getByRole("heading", { level: 2, name: "New versions" })).toHaveCount(0);
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("console/updates exposes update awareness", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "updates");

    await expect(page.getByRole("heading", { level: 2, name: "New versions" })).toBeVisible();
    await expect(page.getByText(/only downloads a public list of versions/)).toBeVisible();
    await expect(page.getByText(/backup and review migration notes/i)).toHaveCount(0);
    await expect(page.getByRole("switch", { name: "Check for updates" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Save update settings" })).toBeVisible();
    await expect(page.getByText("Current").first()).toBeVisible();
    await expect(page.getByText("Latest").first()).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("console/operations keeps governor tuning behind Advanced", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "operations");

    await expect(page.getByRole("heading", { level: 2, name: "Job queue" })).toBeVisible();
    const governor = page.getByRole("heading", { level: 2, name: "Resource governor" });
    const compact = page.getByRole("button", { name: "Compact events now" });
    await expect(governor).toHaveCount(0);
    await expect(compact).toHaveCount(0);
    await page.getByRole("switch", { name: "Show advanced settings" }).click();
    await expect(governor).toBeVisible();
    // The control sits in the folded background work card (CORE-5036).
    await page.getByRole("heading", { level: 2, name: "Background work" }).click();
    await expect(compact).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("console/health exposes launch health dimensions and bulk remediation surface", async ({
    page,
  }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "health");

    await expect(page.getByRole("heading", { level: 2, name: "Library health" })).toBeVisible();
    for (const label of [
      "Unmatched",
      "Broken",
      "Scrape failures",
      "Missing artwork",
      "Duplicates",
    ]) {
      await expect(page.getByText(label).first()).toBeVisible();
    }
    await expect(page.getByText("All libraries").first()).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("console/health opens drilldowns and runs selected remediation", async ({ page }) => {
    const errors = collectFatalErrors(page);

    async function exerciseSelectedDimension({
      buttonLabel,
      title,
      action,
      confirm,
      expectedText,
    }: {
      buttonLabel: string;
      title: RegExp;
      action: string;
      confirm?: string | RegExp;
      expectedText?: string | RegExp;
    }) {
      await gotoConsole(page, "health");
      await page
        .getByRole("row", { name: /Health Library/ })
        .getByRole("button", { name: new RegExp(`^${buttonLabel}: \\d+$`) })
        .click();
      await expect(page.getByText(title)).toBeVisible();
      if (expectedText) {
        await expect(page.getByText(expectedText)).toBeVisible();
      }
      await expect(page.getByRole("checkbox").first()).toBeVisible();
      await page.getByRole("button", { name: "Select all" }).click();
      await expect(page.getByRole("button", { name: action })).toBeEnabled();
      await page.getByRole("button", { name: "Clear selection" }).click();
      await expect(page.getByRole("button", { name: action })).toBeDisabled();
      await page.getByRole("checkbox").first().check();
      await page.getByRole("button", { name: action }).click();
      if (confirm) {
        // Scope to the alert dialog: the confirm copy is carried by both the
        // visible title and the sr-only description, so a bare text match is
        // ambiguous.
        await expect(page.getByRole("alertdialog")).toContainText(confirm);
        await page.getByRole("button", { name: action }).last().click();
      }
      await expect(page.getByText(title)).toHaveCount(0);
    }

    const cleanup = await seedLibraryHealthDrilldownData();
    try {
      await exerciseSelectedDimension({
        buttonLabel: "Duplicates",
        title: /Health Library - Duplicates/,
        action: "Merge duplicates",
        confirm: /Merged-away items move to Trash/,
        expectedText: "Survivor",
      });
      // The seeded Library is bound to no plugin, so the identify-backed
      // dimensions do not apply and the unidentified file counts as having no
      // scraper (CORE-2383), so one note spans their columns (CORE-4061). Their
      // drilldowns are covered by the Health unit tests against a plugin-bound Library.
      await gotoConsole(page, "health");
      const healthRow = page.getByRole("row", { name: /Health Library/ });
      await expect(healthRow).toContainText(
        "No plugin identifies this library, so these checks do not apply",
      );
      await expect(healthRow.getByText("Not applicable")).toHaveCount(0);
      for (const label of ["Unmatched", "Scrape failures", "Missing artwork"]) {
        await expect(
          healthRow.getByRole("button", { name: new RegExp(`^${label}: \\d+$`) }),
        ).toHaveCount(0);
      }
      await exerciseSelectedDimension({
        buttonLabel: "Broken",
        title: /Health Library - Broken/,
        action: "Trash broken",
        confirm: "Move every broken file in this library to Trash?",
      });
      expect(errors, errors.join("\n")).toEqual([]);
    } finally {
      await cleanup();
    }
  });

  test("console/migrate exposes local migration wizard", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await gotoConsole(page, "migrate");

    await expect(page.getByRole("heading", { level: 2, name: "Migration wizard" })).toBeVisible();
    await expect(page.getByText(/No importers available|Configure/i).first()).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });
});

test.describe("console locale", () => {
  test.skip(
    !adminAvailable,
    "no admin password on this server — Admin Session cannot be opened; " +
      "boot the gate server (no BEAMFALL_E2E_URL) for Console coverage.",
  );
  test.use({ locale: "fr-FR" });

  test("non-English browser locale renders Console catalog strings", async ({ page }, testInfo) => {
    const errors = collectFatalErrors(page);
    await page.goto("/web/console");
    const nav = page.getByRole("navigation", { name: "Serveur" });
    await expect(nav).toBeVisible();
    await expect(nav.getByRole("link", { name: "Bibliothèques", exact: true })).toBeVisible();
    await nav.getByRole("link", { name: "Bibliothèques", exact: true }).click();
    await expect(
      page.getByRole("heading", { level: 2, name: "Bibliothèques de fichiers", exact: true }),
    ).toBeVisible();

    await page.goto("/web/console/api");
    await expect(page.getByText("Portées", { exact: true })).toBeVisible();
    await expect(page.getByText("Lire le catalogue", { exact: true })).toBeVisible();
    await expect(page.getByText("Contrôler la lecture", { exact: true })).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
    coverUiStates(testInfo, "area:console@locale:fr-FR");
  });
});
