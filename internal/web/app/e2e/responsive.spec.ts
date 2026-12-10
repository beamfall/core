// Responsive sweep: every screen of the UI state inventory, plus the player, Now Playing and the
// mini player, at phone, tablet, laptop and wide widths, on short screens, and through a live
// resize from 1440 down to 390 and back (the owner's reports were about resizing, not first
// loads). At each size the page must not scroll sideways, keep its actions on screen and
// clickable, keep fixed bars apart, fit open dialogs, keep navigation reachable, and log no
// errors. The view list and sizes are in docs/web/responsive-matrix.md.
//
// BEAMFALL_WEB_E2E_RESPONSIVE=full runs every size; =smoke runs a reduced set (one phone, one
// tablet, one desktop and the live resize). Unset, the responsive project does not exist. BEAMFALL_WEB_E2E_RESPONSIVE_SHOTS=<dir> saves a
// screenshot per view and size, and a findings.jsonl, for review (script/web-responsive-sheet.mjs
// turns them into a contact sheet).

import { appendFileSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import { mediaPath } from "../src/areas/viewer/lib/mediaAddress";
import { ADMIN_PASSWORD, CSRF_HEADER } from "./lib/harness";
import { auditLayout, auditNavigation, type ResponsiveFinding } from "./lib/responsive-audit";
import { gotoScreen } from "./lib/screens";
import { collectFatalErrors } from "./lib/spec";
import { blockAutoplay, routeSyntheticAlbum, TEST_TRACKS } from "./lib/synthetic-audio";
import { expect, type Page, test } from "./lib/test";
import { SCREENS } from "./lib/ui-states.mjs";

interface Size {
  width: number;
  height: number;
}

const FULL = process.env.BEAMFALL_WEB_E2E_RESPONSIVE === "full";
const SHOTS = process.env.BEAMFALL_WEB_E2E_RESPONSIVE_SHOTS;

const FULL_SIZES: Size[] = [
  ...[320, 360, 390, 768, 1024, 1280, 1440, 1920].map((width) => ({ width, height: 900 })),
  { width: 1280, height: 600 },
  { width: 844, height: 390 },
];
const SMOKE_SIZES: Size[] = [
  { width: 390, height: 844 },
  { width: 768, height: 1024 },
  { width: 1440, height: 900 },
];
const SIZES = FULL ? FULL_SIZES : SMOKE_SIZES;
// The live resize steps down through each layout breakpoint and back up on one page.
const LIVE_STEPS = [1440, 1280, 1024, 768, 390, 768, 1024, 1440];

interface View {
  id: string;
  go: (page: Page) => Promise<void>;
}

async function startAudio(page: Page): Promise<void> {
  await page.addInitScript(blockAutoplay);
  await routeSyntheticAlbum(page);
  await page.goto(`/web/watch/${TEST_TRACKS[0].id}`);
  await expect(page.getByRole("heading", { name: "Track One", level: 2 })).toBeVisible({
    timeout: 20_000,
  });
}

// Screens the inventory reaches with a placeholder path, given a real Media here, and the player
// surfaces it has no row for.
const EXTRA_VIEWS: View[] = [
  {
    id: "/media/* (video)",
    go: async (page) => {
      await page.goto(`/web${mediaPath("media", "media-alpha")}`);
      await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    },
  },
  {
    id: "/watch/* (audio Now Playing)",
    go: startAudio,
  },
  {
    id: "mini player",
    go: async (page) => {
      await startAudio(page);
      await page.getByRole("button", { name: "Play", exact: true }).click();
      const back = page.getByRole("button", { name: "Back", exact: true });
      await back.focus();
      await back.click();
      await expect(page.getByRole("region", { name: "Now playing" })).toBeVisible({
        timeout: 15_000,
      });
    },
  },
];

const VIEWS: View[] = [
  ...SCREENS.filter((screen) => screen !== "/media/*").map((screen) => ({
    id: screen,
    go: (page: Page) => gotoScreen(page, screen),
  })),
  ...EXTRA_VIEWS,
];

const slug = (id: string) =>
  id
    .replace(/[^a-z0-9]+/gi, "-")
    .replace(/^-|-$/g, "")
    .toLowerCase() || "root";

async function settle(page: Page): Promise<void> {
  await page.evaluate(
    () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
  );
  // Let width-driven transitions (the sidebar, the header actions) finish before measuring.
  await page.waitForTimeout(300);
  await page.evaluate(() => window.scrollTo(0, 0));
}

// Measure at the top (and save the screenshot there), again with every scroller at its end, then
// drive the navigation, which leaves focus and a tooltip on the menu button.
async function audit(
  page: Page,
  view: View,
  label: string,
): Promise<{ findings: ResponsiveFinding[]; shot?: string }> {
  const findings = await auditLayout(page, "top");
  const shot = await capture(page, view, label);
  findings.push(...(await auditLayout(page, "bottom")));
  await page.evaluate(() => window.scrollTo(0, 0));
  // Full-screen surfaces (the player, the stage, setup) have no shell and no navigation.
  if ((await page.locator("header.bf-header").count()) > 0) {
    findings.push(...(await auditNavigation(page)));
  }
  return { findings, shot };
}

interface Record {
  view: string;
  size: string;
  phase: "load" | "live";
  findings: ResponsiveFinding[];
  shot?: string;
}

async function capture(page: Page, view: View, label: string): Promise<string | undefined> {
  if (!SHOTS) return undefined;
  const dir = join(SHOTS, slug(view.id));
  mkdirSync(dir, { recursive: true });
  const file = join(dir, `${label}.png`);
  await page.screenshot({ path: file, animations: "disabled" });
  return file;
}

function report(record: Record): void {
  if (!SHOTS) return;
  mkdirSync(SHOTS, { recursive: true });
  appendFileSync(join(SHOTS, "findings.jsonl"), `${JSON.stringify(record)}\n`);
}

// Known breakage, keyed "<view>:<check>" (any size) or "*:<check>", each naming the ticket that
// fixes it. Delete an entry in the change that fixes it.
export const RESPONSIVE_GAPS: { [key: string]: string } = {};

const known = (view: string, finding: ResponsiveFinding) =>
  Object.hasOwn(RESPONSIVE_GAPS, `${view}:${finding.check}`) ||
  Object.hasOwn(RESPONSIVE_GAPS, `*:${finding.check}`);

test.describe("responsive sweep", () => {
  test.use({ serviceWorkers: "block" });
  // The sweep outlasts the Admin Session global-setup opens, so later Console views would show the
  // lock screen. Re-open it on this context before each view.
  test.beforeEach(async ({ page }) => {
    await page.request.post("/api/graphql", {
      headers: { [CSRF_HEADER]: "1" },
      data: {
        query:
          "mutation V($password: String!) { verifyAdminSession(password: $password) { active } }",
        variables: { password: ADMIN_PASSWORD },
      },
    });
  });

  for (const view of VIEWS) {
    test(`${view.id} fits every viewport and survives a live resize`, async ({ page }) => {
      test.setTimeout(FULL ? 240_000 : 120_000);
      const errors = collectFatalErrors(page);
      const records: Record[] = [];

      for (const size of SIZES) {
        const label = `${size.width}x${size.height}`;
        await page.setViewportSize(size);
        let result: { findings: ResponsiveFinding[]; shot?: string };
        try {
          await view.go(page);
          await settle(page);
          result = await audit(page, view, label);
        } catch (err) {
          result = {
            findings: [{ check: "load-failed", detail: String(err).split("\n")[0] }],
            shot: await capture(page, view, label),
          };
        }
        const record: Record = { view: view.id, size: label, phase: "load", ...result };
        records.push(record);
        report(record);
      }

      await page.setViewportSize({ width: LIVE_STEPS[0], height: 900 });
      await view.go(page);
      for (const [step, width] of LIVE_STEPS.entries()) {
        await page.setViewportSize({ width, height: 900 });
        await settle(page);
        const label = `live-${step}-${width}`;
        const record: Record = {
          view: view.id,
          size: label,
          phase: "live",
          ...(await audit(page, view, label)),
        };
        records.push(record);
        report(record);
      }

      if (errors.length > 0) {
        const record: Record = {
          view: view.id,
          size: "any",
          phase: "load",
          findings: errors.map((detail) => ({ check: "console-error", detail })),
        };
        records.push(record);
        report(record);
      }

      const unknown = records.flatMap((record) =>
        record.findings
          .filter((finding) => !known(view.id, finding))
          .map((finding) => `${record.size} ${finding.check}: ${finding.detail}`),
      );
      expect(unknown, unknown.join("\n")).toEqual([]);
    });
  }
});
