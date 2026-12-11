// feature:browser-enrollment feature:managed-folder-browser
import { collectFatalErrors, harnessState } from "./lib/spec";
import { expect, type Page, test } from "./lib/test";

// AUTH / enrollment (ADR-0012 §5), all from an UNENROLLED browser (the "unauth"
// project ships no storageState). Covers the enroll surface, a real invalid-code
// rejection against the live server, and a full faithful enroll round trip: mint
// a code through the manager lane, redeem it in the browser form, and land in an
// authenticated session.

test.describe("enrollment", () => {
  test("unenrolled browser lands on the enroll surface with a pairing form", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await page.goto("/web/");
    // The session spine 401s without cookies and routes to /enroll.
    await expect(page).toHaveURL(/\/enroll$/);
    await expect(page.getByRole("heading", { name: "Connect this browser" })).toBeVisible();
    await expect(page.getByLabel("Pairing code", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Connect" })).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("an invalid pairing code is rejected with the generic message", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await page.goto("/web/enroll");
    await page.getByLabel("Pairing code", { exact: true }).fill("NOTACODE");
    await page.getByRole("button", { name: "Connect" }).click();
    // The server returns 401 for an invalid code; the app surfaces the single
    // generic credential-safe message (never echoing why).
    await expect(page.getByRole("alert")).toHaveText("That pairing code is not valid.");
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("a freshly minted code enrolls the browser into an authenticated session", async ({
    page,
  }) => {
    const errors = collectFatalErrors(page);
    const { baseURL } = harnessState();
    // Mint a real one-time viewer code through the manager lane, then redeem it
    // in the BROWSER enroll form to exercise the whole UI enroll path.
    const code = await mintViewerCode(baseURL);

    await page.goto("/web/enroll");
    await page.getByLabel("Pairing code", { exact: true }).fill(code);
    await page.getByRole("button", { name: "Connect" }).click();

    // On success the app reloads to BASE_URL and the session spine re-bootstraps
    // into the authenticated viewer (no longer routed to /enroll).
    await expect(page).toHaveURL(/\/web\/?$/, { timeout: 10_000 });
    await expect(page).not.toHaveURL(/\/enroll$/);
    await expect(page.getByRole("link", { name: "Beamfall", exact: true })).toBeVisible();
    expect(errors, errors.join("\n")).toEqual([]);
  });
});

test.describe("first-run setup folder picker", () => {
  test("uses a browsed folder as the first Library root", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await mockSetupAtLibraryStep(page, {
      "/": { name: "/", path: "/", children: [{ name: "media", path: "/media" }] },
      "/media": {
        name: "media",
        path: "/media",
        children: [{ name: "films", path: "/media/films" }],
      },
      "/media/films": { name: "films", path: "/media/films", children: [] },
    });

    await page.goto("/web/setup");
    await expect(page.getByRole("heading", { name: "Create your first Library" })).toBeVisible();
    await page.getByRole("button", { name: /Browse/ }).click();

    await page.getByRole("button", { name: /media/ }).click();
    await page.getByRole("button", { name: /films/ }).click();
    await page.getByRole("button", { name: "Use this folder" }).click();

    await expect(page.getByLabel("Root folder")).toHaveValue("/media/films");
    await expect(page.getByRole("button", { name: "Close folder picker" })).toHaveCount(0);
    expect(errors, errors.join("\n")).toEqual([]);
  });

  test("keeps the picker open and shows an error when folder read fails", async ({ page }) => {
    const errors = collectFatalErrors(page);
    await mockSetupAtLibraryStep(page, {
      "/": {
        name: "/",
        path: "/",
        children: [{ name: "denied", path: "/denied" }],
      },
    });

    await page.goto("/web/setup");
    await page.getByRole("button", { name: /Browse/ }).click();
    await page.getByRole("button", { name: /denied/ }).click();

    await expect(page.getByText("Couldn't read that folder.")).toBeVisible();
    await expect(page.getByRole("button", { name: "Use this folder" })).toBeVisible();
    await expect(page.getByLabel("Root folder")).toHaveValue("");
    expect(errors, errors.join("\n")).toEqual([]);
  });
});

// CORE-0256: the wizard stays usable at phone width. The Library step carries the type choice the
// design audit measured at 20x102px; at phone width it must not overflow and each type row must be a
// 44x44 target, and the desktop layout keeps its two columns.
test.describe("first-run setup at phone width", () => {
  const plugins = [
    { id: "filmtv", displayName: { en: "Film & TV" } },
    { id: "music", displayName: { en: "Music" } },
    { id: "audiobooks", displayName: { en: "Audiobooks" } },
  ];
  for (const { width, height, minTarget } of [
    { width: 320, height: 700, minTarget: 44 },
    { width: 390, height: 844, minTarget: 44 },
    { width: 1440, height: 900, minTarget: 24 },
  ]) {
    test(`Library step fits ${width}px with full-size type targets`, async ({ page }) => {
      const errors = collectFatalErrors(page);
      await page.setViewportSize({ width, height });
      await mockSetupAtLibraryStep(page, { "/": { name: "/", path: "/", children: [] } }, plugins);
      await page.goto("/web/setup");
      await expect(page.getByRole("heading", { name: "Create your first Library" })).toBeVisible();
      // The plugin list loads after the heading: measure only once every type row is laid out.
      const rows = page.locator('label:has(input[name="setup-library-type"])');
      await expect(rows).toHaveCount(4);

      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      );
      expect(overflow, "horizontal document overflow").toBeLessThanOrEqual(0);

      const count = await rows.count();
      const boxes = [];
      for (let i = 0; i < count; i++) {
        const box = await rows.nth(i).boundingBox();
        expect(box, `type row ${i} is laid out`).not.toBeNull();
        if (!box) continue;
        expect(box.width, `type row ${i} width`).toBeGreaterThanOrEqual(minTarget);
        expect(box.height, `type row ${i} height`).toBeGreaterThanOrEqual(minTarget);
        expect(box.x, `type row ${i} inside the viewport`).toBeGreaterThanOrEqual(0);
        expect(box.x + box.width, `type row ${i} inside the viewport`).toBeLessThanOrEqual(width);
        boxes.push(box);
      }
      // One column at phone width (rows share a left edge); two side by side on desktop.
      const columns = new Set(boxes.map((box) => Math.round(box.x))).size;
      expect(columns).toBe(width < 640 ? 1 : 2);
      expect(errors, errors.join("\n")).toEqual([]);
    });
  }

  // CORE-1605: the last screen names the scan's state, and its primary button needs no scrolling.
  for (const { width, height } of [
    { width: 1024, height: 768 },
    { width: 390, height: 844 },
  ]) {
    test(`scan step at ${width}x${height} shows the ready heading and Browse without scrolling`, async ({
      page,
    }, testInfo) => {
      const errors = collectFatalErrors(page);
      await page.setViewportSize({ width, height });
      await mockSetupAtLibraryStep(page, { "/": { name: "/", path: "/", children: [] } });
      await page.goto("/web/setup");
      await expect(page.getByRole("heading", { name: "Create your first Library" })).toBeVisible();
      await page.getByLabel("Root folder").fill("/media/films");
      await page.getByRole("button", { name: "Continue" }).click();

      await expect(page.getByRole("heading", { name: "Your library is ready" })).toBeVisible();
      await expect(page.getByText("Step 3 of 3")).toBeVisible();
      const browse = page.getByRole("button", { name: "Browse what's ready" });
      await expect(browse).toBeInViewport({ ratio: 1 });
      expect(await page.evaluate(() => window.scrollY), "page is not scrolled").toBe(0);
      await page.screenshot({ path: testInfo.outputPath(`setup-scan-${width}x${height}.png`) });
      expect(errors, errors.join("\n")).toEqual([]);
    });
  }
});

type MockFolder = {
  name: string;
  path: string;
  children: { name: string; path: string }[];
};

async function mockSetupAtLibraryStep(
  page: Page,
  folders: Record<string, MockFolder>,
  plugins: { id: string; displayName: Record<string, string> }[] = [
    { id: "filmtv", displayName: { en: "Film & TV" } },
  ],
): Promise<void> {
  // A bootstrapped server resumes at the Library step (CORE-1605).
  await page.route("**/api/setup", async (route) => {
    await route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({ required: false }),
    });
  });
  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as {
      query?: string;
      variables?: { path?: string | null };
    };
    const query = body.query ?? "";

    if (query.includes("SetupState")) {
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          data: {
            setupState: {
              adminPasswordSet: true,
              hasLibrary: false,
              hasOwnerProfile: true,
              pluginsActivated: true,
              complete: false,
            },
          },
        }),
      });
      return;
    }

    if (query.includes("Plugins")) {
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          data: { plugins },
        }),
      });
      return;
    }

    if (query.includes("BrowseServerFolders")) {
      const path = body.variables?.path || "/";
      const node = folders[path];
      if (!node) {
        await route.fulfill({
          contentType: "application/json",
          body: JSON.stringify({ errors: [{ message: "not found" }] }),
        });
        return;
      }
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          data: {
            browseServerFolders: {
              name: node.name,
              path: node.path,
              kind: "folder",
              children: node.children.map((child) => ({
                name: child.name,
                path: child.path,
                kind: "folder",
              })),
            },
          },
        }),
      });
      return;
    }

    if (query.includes("mutation CreateLibrary")) {
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          data: { createLibrary: { id: "library-first", title: "Films", pluginID: "filmtv" } },
        }),
      });
      return;
    }

    if (query.includes("mutation ScanLibrary")) {
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({ data: { scanLibrary: { id: "job-first-scan", status: "queued" } } }),
      });
      return;
    }

    if (query.includes("query Jobs")) {
      await route.fulfill({
        contentType: "application/json",
        body: JSON.stringify({
          data: {
            jobs: [
              {
                id: "job-first-scan",
                kind: "scan",
                status: "completed",
                error: null,
                progress: { current: 12, total: 12, unit: "files", message: null },
                target: {
                  libraryID: "library-first",
                  libraryTitle: "Films",
                  root: "/media/films",
                  backfill: false,
                },
              },
            ],
          },
        }),
      });
      return;
    }

    await route.continue();
  });
}

// Mint a one-time viewer pairing code through the seeded manager header lane —
// the same path the harness uses, exposed here so the UI enroll test can redeem
// a real code in the browser form.
async function mintViewerCode(baseURL: string): Promise<string> {
  const res = await fetch(`${baseURL}/api/pairing-codes`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "X-Beamfall-Csrf": "1",
      "X-Beamfall-Session": "session-manager",
      "X-Beamfall-Device": "device-mac",
      "X-Beamfall-Device-Secret": "dev-manager-secret",
    },
    body: JSON.stringify({ deviceRole: "viewer" }),
  });
  if (res.status !== 201) {
    throw new Error(`mint viewer code failed: ${res.status} ${await res.text()}`);
  }
  return (await res.json()).code as string;
}
