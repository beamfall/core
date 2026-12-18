import { readFileSync } from "node:fs";
import { expect, sharedViewerStatePath, test } from "./lib/test";

// CORE-4643: a device holds one session, and each Playwright context is a
// separate cookie jar. Contexts on the shared viewer device in workers running
// at once renew over each other's sessions, so a save in flight in one test is
// aborted when another test's context starts. The viewer projects' default
// context therefore enrolls a viewer device per worker (e2e/lib/test.ts).
test("the default viewer context does not share the global viewer device", async ({
  page,
  context,
}) => {
  await page.goto("/web/");
  await expect(page.getByRole("button", { name: /^Profile menu for / })).toBeVisible();

  const device = (cookies: { name: string; value: string }[]) =>
    cookies.find((cookie) => cookie.name === "beamfall_device")?.value;
  const shared = JSON.parse(readFileSync(sharedViewerStatePath(), "utf8")) as {
    cookies: { name: string; value: string }[];
  };
  const own = device(await context.cookies());
  expect(own, "this context holds an enrolled device").toBeTruthy();
  expect(own, "this context's device is its worker's own").not.toBe(device(shared.cookies));
});
