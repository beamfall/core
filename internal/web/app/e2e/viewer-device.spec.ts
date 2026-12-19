import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { harnessState } from "./lib/spec";
import {
  type BrowserContext,
  expect,
  type HarnessDevice,
  markProfilePicked,
  type Page,
  sharedDeviceStatePath,
  sharedViewerStatePath,
  test,
  workerDeviceRecordDir,
} from "./lib/test";

// CORE-4643: a device holds one session, and each Playwright context is a
// separate cookie jar. Contexts on the shared viewer device in workers running
// at once renew over each other's sessions, so a save in flight in one test is
// aborted when another test's context starts. The viewer projects' default
// context therefore enrolls a viewer device per worker (e2e/lib/test.ts).

type Cookie = { name: string; value: string };
const deviceOf = (cookies: Cookie[]) =>
  cookies.find((cookie) => cookie.name === "beamfall_device")?.value;

function sharedDevice(path = sharedViewerStatePath()): string | undefined {
  const state = JSON.parse(readFileSync(path, "utf8")) as { cookies: Cookie[] };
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

// Graph scope of the session a context holds.
async function sessionOf(page: Page): Promise<{ deviceRole: string; adminSession: boolean }> {
  const response = await page.request.post("/api/graphql", {
    headers: { "X-Beamfall-Csrf": "1" },
    data: { query: "query { currentSession { deviceRole } adminSession { active } }" },
  });
  expect(response.ok(), "the session query succeeds").toBe(true);
  const { data } = (await response.json()) as {
    data: { currentSession: { deviceRole: string }; adminSession: { active: boolean } };
  };
  return { deviceRole: data.currentSession.deviceRole, adminSession: data.adminSession.active };
}

// The other browsers specs build their own contexts for (auth-matrix,
// ui-states, catalog, recovery-states) or name by path (the manage and Console
// projects) are per worker too, each with the role, Profile and Admin Session
// global-setup gave the shared one. The Profile browsers exist only where
// global-setup booted its own server.
const DEVICES: readonly {
  device: HarnessDevice;
  role: "viewer" | "manager";
  profile?: string;
  console?: boolean;
}[] = [
  { device: "manager", role: "manager" },
  { device: "console", role: "manager", console: true },
  { device: "managed-viewer", role: "viewer", profile: "Managed" },
  { device: "managed-manager", role: "manager", profile: "Managed" },
  { device: "non-owner-viewer", role: "viewer", profile: "Non Owner" },
];
for (const { device, role, profile, console } of DEVICES) {
  test(`the ${device} browser is a device of the worker's own`, async ({
    browser,
    workerDeviceState,
  }) => {
    const { adminAvailable, nonOwnerProfile } = harnessState();
    if (profile)
      test.skip(!nonOwnerProfile, "global-setup seeds Profile browsers on its own server only");
    const context = await browser.newContext({ storageState: await workerDeviceState(device) });
    try {
      await markProfilePicked(context);
      const page = await context.newPage();
      await page.goto("/web/");
      await expect(
        page.getByRole("button", {
          name: profile ? `Profile menu for ${profile}` : /^Profile menu for /,
        }),
      ).toBeVisible();
      const session = await sessionOf(page);
      expect(session.deviceRole, "this context's device role").toBe(role);
      expect(session.adminSession, "this context's Admin Session").toBe(
        !!console && adminAvailable,
      );
      const own = deviceOf(await context.cookies());
      expect(own, "this context holds an enrolled device").toBeTruthy();
      expect(own, "this context's device is its worker's own").not.toBe(
        sharedDevice(sharedDeviceStatePath(device)),
      );
    } finally {
      await context.close();
    }
  });
}

// A single replacement device handed to every worker would pass the checks
// above and still race. Each worker records the devices it enrolls
// (workerDeviceState); two tests run in parallel, so each lands in a different
// worker and waits for another worker's viewer record, then they must differ.
// Any other worker's record counts, so neither test waits on its companion's
// schedule. The pair needs two workers. "smoke" in the title puts it in the
// gate's parallel functional phase (script/web-ui-e2e-smoke.sh); the one-worker
// phases skip it.
test.describe("smoke: two workers", () => {
  test.describe.configure({ mode: "parallel" });

  for (const name of ["first", "second"]) {
    test(`the ${name} worker's viewer device is its own`, async ({ page, context }, testInfo) => {
      test.skip(testInfo.config.workers < 2, "needs two workers running at once");
      // The companion may queue behind another spec in its worker.
      test.setTimeout(300_000);
      const own = await ownDevice(page, context);
      const dir = workerDeviceRecordDir();
      const others = () =>
        readdirSync(dir)
          .filter((file) => file.startsWith("viewer-") && file !== `viewer-${testInfo.workerIndex}`)
          .map((file) => readFileSync(join(dir, file), "utf8"));
      await expect
        .poll(() => others().length, {
          message:
            "another worker records its viewer device (run with two workers and both tests of this pair)",
          timeout: 280_000,
        })
        .toBeGreaterThan(0);
      expect(others(), "no other worker shares this worker's device").not.toContain(own);
    });
  }
});
