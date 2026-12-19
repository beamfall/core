import { mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { type BrowserContext, expect, type Page, sharedViewerStatePath, test } from "./lib/test";

// CORE-4643: a device holds one session, and each Playwright context is a
// separate cookie jar. Contexts on the shared viewer device in workers running
// at once renew over each other's sessions, so a save in flight in one test is
// aborted when another test's context starts. The viewer projects' default
// context therefore enrolls a viewer device per worker (e2e/lib/test.ts).

type Cookie = { name: string; value: string };
const deviceOf = (cookies: Cookie[]) =>
  cookies.find((cookie) => cookie.name === "beamfall_device")?.value;

function sharedDevice(): string | undefined {
  const state = JSON.parse(readFileSync(sharedViewerStatePath(), "utf8")) as { cookies: Cookie[] };
  return deviceOf(state.cookies);
}

async function ownDevice(page: Page, context: BrowserContext): Promise<string> {
  await page.goto("/web/");
  await expect(page.getByRole("button", { name: /^Profile menu for / })).toBeVisible();
  const own = deviceOf(await context.cookies());
  expect(own, "this context holds an enrolled device").toBeTruthy();
  return own as string;
}

test("the default viewer context does not share the global viewer device", async ({
  page,
  context,
}) => {
  const own = await ownDevice(page, context);
  expect(own, "this context's device is its worker's own").not.toBe(sharedDevice());
});

// A single replacement device handed to every worker would pass the check above
// and still race. Two tests run in parallel, so each lands in a different
// worker: each records its worker's device under this run (keyed by the run's
// global viewer device) and waits for the other's record, then they must differ.
// The pair needs two workers and both tests selected. "smoke" in the title puts
// them in the gate's parallel functional phase (script/web-ui-e2e-smoke.sh); the
// one-worker phases skip them.
test.describe("smoke: two workers", () => {
  test.describe.configure({ mode: "parallel" });

  for (const name of ["first", "second"]) {
    test(`the ${name} worker's viewer device is its own`, async ({ page, context }, testInfo) => {
      test.skip(testInfo.config.workers < 2, "needs two workers running at once");
      const own = await ownDevice(page, context);
      const dir = join(testInfo.project.outputDir, `viewer-devices-${sharedDevice()}`);
      mkdirSync(dir, { recursive: true });
      writeFileSync(join(dir, `worker-${testInfo.workerIndex}`), own);

      const others = () =>
        readdirSync(dir)
          .filter((file) => file !== `worker-${testInfo.workerIndex}`)
          .map((file) => readFileSync(join(dir, file), "utf8"));
      await expect
        .poll(() => others().length, {
          message:
            "the companion test records its worker's device (run both tests of this pair, with two workers)",
          timeout: 90_000,
        })
        .toBeGreaterThan(0);
      expect(others(), "no other worker shares this worker's device").not.toContain(own);
    });
  }
});
