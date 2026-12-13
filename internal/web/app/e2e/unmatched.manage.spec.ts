import { ADMIN_PASSWORD } from "./lib/harness";
import { harnessState } from "./lib/spec";
import { expect, test } from "./lib/test";

// CORE-4051: the Unmatched records list filters, moves with j/k, previews a
// bulk match and reports progress and a summary. The queue is stubbed so the
// test does not depend on what the development seed left unmatched.
const source = { pluginID: "filmtv", scraperID: "tmdb", queuedAt: "2026-12-01T00:00:00Z" };
const queue = [
  ...[1, 2].map((n) => ({
    ...source,
    mediaID: `heat-${n}`,
    title: `Heat part ${n}`,
    confidence: 0.75,
    threshold: 0.8,
    candidateID: "heat-1995",
    candidateTitle: "Heat",
    failureReason: "below-threshold",
  })),
  {
    ...source,
    mediaID: "outsider",
    title: "The Outsider",
    confidence: 0.9,
    threshold: 0.75,
    candidateID: "",
    candidateTitle: "The Outsider",
    failureReason: "ambiguous",
  },
  {
    ...source,
    mediaID: "home",
    title: "Birthday 2019",
    confidence: 0,
    threshold: 0.8,
    candidateID: "",
    candidateTitle: "",
    failureReason: "no-candidates",
  },
];
const paths: Record<string, string> = {
  "heat-1": "/media/movies/Heat (1995)/Heat part 1.mkv",
  "heat-2": "/media/movies/Heat (1995)/Heat part 2.mkv",
  outsider: "/media/movies/The Outsider (2020)/The Outsider.mkv",
  home: "/media/movies/Home videos/Birthday 2019.mkv",
};

test("filters, navigates and bulk-matches unmatched groups", async ({ page }) => {
  const matched: string[] = [];
  await page.route("**/api/graphql", async (route) => {
    const { query, variables } = route.request().postDataJSON() as {
      query: string;
      variables?: Record<string, unknown>;
    };
    const operation = /^(?:query|mutation) (\w+)/.exec(query)?.[1];
    const mediaID = String(variables?.mediaID ?? "");
    switch (operation) {
      case "UnmatchedQueue":
        return route.fulfill({
          json: {
            data: {
              unmatchedQueue:
                variables?.offset === 0
                  ? queue.filter((item) => !matched.includes(item.mediaID))
                  : [],
            },
          },
        });
      case "MediaFiles":
        return route.fulfill({
          json: {
            data: {
              mediaFiles: [
                {
                  mediaID,
                  path: paths[mediaID] ?? "",
                  contentFingerprint: "",
                  versionLabel: "",
                  partOrdinal: 0,
                  osHash: "",
                  pHash: "",
                },
              ],
            },
          },
        });
      case "FixMatchCandidates":
        return route.fulfill({ json: { data: { fixMatchCandidates: [] } } });
      case "FixMatch":
        matched.push(mediaID);
        return route.fulfill({
          json: {
            data: {
              fixMatch: { id: mediaID, title: "Heat", summary: "", year: 1995, favorited: false },
            },
          },
        });
      default:
        return route.fallback();
    }
  });

  await page.goto("/web/manage/unmatched");
  // The queue is an admin read: this browser has no Admin Session, so unlock in place first.
  await expect(page.getByText("Admin password needed")).toBeVisible();
  test.skip(!harnessState().adminAvailable, "unlocking needs the harness admin password");
  await page.locator("#admin-password").fill(ADMIN_PASSWORD);
  await page.getByRole("button", { name: "Unlock", exact: true }).click();
  const list = page.locator("ul[class*='overflow-y-auto']").first();
  await expect(list.locator("button[data-group-index]").filter({ hasText: /Heat/ })).toBeVisible();
  await expect(page.getByText("Nothing is deleted").first()).toBeVisible();

  // The reason filter narrows the list to one kind of problem.
  await page.getByRole("combobox", { name: "Reason" }).click();
  await page.getByRole("option", { name: "No result" }).click();
  await expect(list.locator("button[data-group-index]").filter({ hasText: /Home videos/ })).toBeVisible();
  await expect(list.locator("button[data-group-index]").filter({ hasText: /Heat/ })).toHaveCount(0);
  await page.getByRole("combobox", { name: "Reason" }).click();
  await page.getByRole("option", { name: "All reasons" }).click();

  // j moves to the next group and focuses its row.
  // The select keeps focus after a choice and keeps its keys, so leave it first.
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await page.keyboard.press("j");
  await expect(list.locator("button[data-group-index='1']")).toBeFocused();

  // Selecting the Heat group and matching shows a preview, then a summary.
  await page.getByRole("checkbox", { name: /Select Heat/ }).check();
  await page.getByRole("button", { name: "Match selected" }).click();
  const preview = page.getByRole("alertdialog");
  await expect(preview.getByText("Heat", { exact: true })).toBeVisible();
  await preview.getByRole("button", { name: "Match selected" }).click();
  await expect(page.getByText("Matched 2 of 2.")).toBeVisible();
  expect(matched.sort()).toEqual(["heat-1", "heat-2"]);
  await expect(list.locator("button[data-group-index]").filter({ hasText: /Heat/ })).toHaveCount(0);
});

// The Admin Session lives server-side on this browser's session row; end it so later specs start locked.
test.afterEach(async ({ page }) => {
  await page.request.post("/api/graphql", {
    headers: { "X-Beamfall-Csrf": "1" },
    data: { query: "mutation { endAdminSession { active } }" },
  });
});
