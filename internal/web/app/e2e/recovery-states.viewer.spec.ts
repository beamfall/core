// CORE-0060: the viewer's session and setup-probe failures reach distinct, actionable states
// (a plain-words cause, a recovery action) instead of a blank page or an endless spinner.
// Runs in the viewer project; each state is checked at desktop and at phone width.
// Set RECOVERY_EVIDENCE_DIR to also write the screenshots there.

import { join } from "node:path";
import { collectFatalErrors } from "./lib/spec";
import { expect, type Page, type TestInfo, test } from "./lib/test";

const WIDTHS = [
  { name: "desktop", viewport: { width: 1280, height: 800 } },
  { name: "narrow", viewport: { width: 390, height: 844 } },
] as const;

const PAUSED_AT = Date.parse("2026-01-01T00:00:00Z");

// Answer CurrentSession with `reply` and pass every other request through.
async function routeSession(page: Page, reply: "abort" | "hang"): Promise<void> {
  await page.route("**/api/graphql", async (route) => {
    const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
    if (!/\bquery CurrentSession\b/.test(query)) return route.fallback();
    if (reply === "abort") return route.abort("connectionrefused");
    // "hang": never answer, so the session load can only end by the bounded timeout.
  });
}

async function capture(page: Page, testInfo: TestInfo, name: string): Promise<void> {
  const file = `${name}-${testInfo.title.split(" ").pop()}.png`;
  const dir = process.env.RECOVERY_EVIDENCE_DIR;
  // Let entrance transitions finish so the evidence shows the settled state.
  await page.evaluate(() =>
    Promise.all(
      document
        .getAnimations()
        // A skeleton's pulse loops forever and scroll-driven animations never
        // settle without scrolling; only finite document-timeline transitions settle.
        .filter(
          (a) =>
            a.timeline === document.timeline &&
            a.effect?.getTiming().iterations !== Number.POSITIVE_INFINITY,
        )
        .map((a) => a.finished.catch(() => undefined)),
    ),
  );
  await page.screenshot({ path: dir ? join(dir, file) : testInfo.outputPath(file) });
}

for (const width of WIDTHS) {
  test.describe(`viewer recovery states ${width.name}`, () => {
    test.use({ viewport: width.viewport });

    test(`an unreachable server explains itself and offers Try again ${width.name}`, async ({
      page,
    }, testInfo) => {
      const errors = collectFatalErrors(page);
      // The page also retries a failed connection by itself on a backoff timer
      // (ViewerSessionError). On a loaded machine that retry could recover the
      // page between the unroute and the click below, unmounting the button
      // mid-click. Pause the page's timers before it loads, while none is
      // pending, so only Try again can recover it. The page is still blank, so
      // the minute the pause skips fires nothing; it only has to land in the
      // future however slowly this line is reached.
      await page.clock.install({ time: PAUSED_AT });
      await page.clock.pauseAt(PAUSED_AT + 60_000);
      await routeSession(page, "abort");
      await page.goto("/web/");
      const alert = page.getByRole("alert");
      await expect(alert).toContainText("Could not reach the server.");
      await expect(page.getByRole("button", { name: "Try again" })).toBeVisible();
      await expect(page.getByText("Failed to fetch")).toHaveCount(0);
      // The paused clock also holds the frames and fade that lift the splash
      // (handOffSplash). Run it far enough to clear the splash but well short of
      // the 2 s retry.
      await page.clock.runFor(1_000);
      await expect(page.locator("#bf-splash")).toHaveCount(0);
      await capture(page, testInfo, "unreachable");
      // Recovery works once the server answers again.
      await page.unroute("**/api/graphql");
      await page.getByRole("button", { name: "Try again" }).click();
      await expect(page.getByRole("alert")).toHaveCount(0);
      // The alert also clears while the retry is still loading; the profile menu
      // shows only once the session has loaded.
      await expect(page.getByRole("button", { name: /^Profile menu for / })).toBeVisible();
      // The browser logs the request this test aborts; anything else is a crash.
      const unexpected = errors.filter((e) => !/Failed to load resource: net::ERR_/.test(e));
      expect(unexpected, unexpected.join("\n")).toEqual([]);
    });

    test(`an offline browser says so instead of a raw error ${width.name}`, async ({
      page,
    }, testInfo) => {
      await page.addInitScript(() => {
        Object.defineProperty(Navigator.prototype, "onLine", { get: () => false });
      });
      await routeSession(page, "abort");
      await page.goto("/web/");
      await expect(page.getByRole("alert")).toContainText("You're offline.");
      await capture(page, testInfo, "offline");
    });

    test(`a session load that never answers times out to an actionable state ${width.name}`, async ({
      page,
    }, testInfo) => {
      test.setTimeout(60_000);
      await routeSession(page, "hang");
      await page.goto("/web/");
      await expect(page.locator("[aria-busy=true]").first()).toBeVisible();
      await capture(page, testInfo, "loading");
      const alert = page.getByRole("alert");
      await expect(alert).toContainText("The server is taking too long to respond.", {
        timeout: 30_000,
      });
      await expect(page.getByRole("button", { name: "Try again" })).toBeVisible();
      await capture(page, testInfo, "timeout");
    });

    test(`a server-side refusal reaches the generic needs-attention state ${width.name}`, async ({
      page,
    }, testInfo) => {
      await page.route("**/api/graphql", async (route) => {
        const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
        if (!/\bquery CurrentSession\b/.test(query)) return route.fallback();
        return route.fulfill({
          status: 403,
          contentType: "application/json",
          body: JSON.stringify({ messageClass: "compat-server-too-old" }),
        });
      });
      await page.goto("/web/");
      await expect(page.getByRole("alert")).toContainText(
        "This server needs attention before Beamfall can connect.",
      );
      await capture(page, testInfo, "generic");
    });

    test(`a rejected session converges on sign-in, not a blank root ${width.name}`, async ({
      page,
    }, testInfo) => {
      await page.route("**/api/graphql", async (route) => {
        const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
        if (!/\bquery CurrentSession\b/.test(query)) return route.fallback();
        return route.fulfill({
          status: 401,
          contentType: "application/json",
          body: JSON.stringify({ error: "unauthorized" }),
        });
      });
      await page.goto("/web/");
      await expect(page).toHaveURL(/\/(enroll|sign-?in|login)/);
      await expect(page.locator("#root")).not.toBeEmpty();
      await capture(page, testInfo, "auth-rejection");
    });

    test.describe("console", () => {
      // A value given to test.use replaces the storageState fixture, so this
      // asks for its worker's own Console browser (CORE-4643).
      test.use({
        storageState: async ({ workerDeviceState }, use) => use(await workerDeviceState("console")),
      });

      test(`the Admin Session read shows the unlock card's skeleton ${width.name}`, async ({
        page,
      }, testInfo) => {
        await page.route("**/api/graphql", async (route) => {
          const query = (route.request().postDataJSON() as { query?: string } | null)?.query ?? "";
          if (!/\bquery AdminSession\b/.test(query)) return route.fallback();
          // Never answered: the gate stays in its pending state.
        });
        await page.goto("/web/console");
        const pending = page.locator("[data-state=admin-session-pending]");
        await expect(pending).toBeVisible();
        await expect(pending).toHaveAttribute("aria-busy", "true");
        await expect(page.getByText("Loading", { exact: true })).toBeHidden();
        await capture(page, testInfo, "admin-session-pending");
      });
    });

    test.describe("unenrolled", () => {
      test.use({ storageState: { cookies: [], origins: [] } });

      test(`a setup probe that never answers offers retry and sign-in ${width.name}`, async ({
        page,
      }, testInfo) => {
        test.setTimeout(60_000);
        await page.route("**/api/setup", () => {
          // Never answered: the probe ends only by its bounded timeout.
        });
        await page.goto("/web/");
        const alert = page.getByRole("alert");
        await expect(alert).toContainText("Could not check whether this server is set up.", {
          timeout: 20_000,
        });
        await expect(page.getByRole("link", { name: "Continue to sign in" })).toBeVisible();
        await capture(page, testInfo, "setup-probe-timeout");
        await page.getByRole("link", { name: "Continue to sign in" }).click();
        await expect(page).toHaveURL(/\/enroll/);
      });
    });
  });
}
