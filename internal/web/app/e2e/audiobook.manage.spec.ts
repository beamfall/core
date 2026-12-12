import type { Page } from "@playwright/test";
import { ADMIN_PASSWORD, CSRF_HEADER } from "./lib/harness";
import { harnessState } from "./lib/spec";
import { expect, test } from "./lib/test";

// CORE-3138 smoke: the audiobook assign tools on the item metadata page against
// mocked GraphQL. Assertions only (no screenshot goldens): series sequence and
// credits, and combining two folders from the Parts tab through the UI.

const BOOK = "media-alpha";
const OTHER = "media-beta";

interface Mocks {
  credits: unknown[];
  writes: { operation: string; variables: Record<string, unknown> }[];
  files: () => unknown[];
}

async function mockAudiobook(page: Page, mocks: Mocks) {
  // Series matches are filtered to the book's own library.
  let libraryID = "";
  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as {
      query: string;
      variables?: Record<string, unknown>;
    };
    const operation = /^(?:query|mutation) (\w+)/.exec(body.query)?.[1] ?? "";
    if (operation === "Libraries" || operation === "Media") {
      // Keep the seeded item and library, relabelled as an audiobook.
      const response = await route.fetch();
      const json = (await response.json()) as { data?: Record<string, any> };
      if (operation === "Libraries") {
        for (const library of json.data?.libraries ?? []) library.pluginID = "audiobook";
      } else if (json.data?.media) {
        json.data.media.credits = mocks.credits;
        libraryID = String(json.data.media.libraryID ?? "");
      }
      await route.fulfill({ json });
      return;
    }
    const responses: Record<string, object> = {
      EntitySearch: {
        entitySearch: [{ id: "series-1", title: "The Long Saga", kind: "series", libraryID }],
      },
      MediaFiles: { mediaFiles: mocks.files() },
      SearchResult: {
        searchResult: {
          mode: "keyword",
          hasMore: false,
          restrictedResultsPresent: false,
          items: [{ id: OTHER, kind: "media", title: "Book Two", locked: false }],
        },
      },
      SetMediaRelation: {
        setMediaRelation: { relation: "contains-book", sourceID: "", targetID: "" },
      },
      CombineMedia: { combineMedia: { batchID: "batch-1", kind: "combine", affected: 2 } },
    };
    if (!responses[operation]) {
      await route.fallback();
      return;
    }
    if (body.query.startsWith("mutation")) {
      mocks.writes.push({ operation, variables: body.variables ?? {} });
    }
    await route.fulfill({ json: { data: responses[operation] } });
  });
}

// The item page needs an Admin Session. Open one for this browser's cookies and
// end it afterward so later specs start as a manager without one.
test.beforeEach(async ({ page }) => {
  test.skip(!harnessState().adminAvailable, "needs the harness admin password");
  await page.request.post("/api/graphql", {
    headers: { [CSRF_HEADER]: "1" },
    data: {
      query:
        "mutation V($password: String!) { verifyAdminSession(password: $password) { active } }",
      variables: { password: ADMIN_PASSWORD },
    },
  });
});

test.afterEach(async ({ page }) => {
  await page.request.post("/api/graphql", {
    headers: { [CSRF_HEADER]: "1" },
    data: { query: "mutation { endAdminSession { active } }" },
  });
});

const part = (mediaID: string, name: string, ordinal: number) => ({
  mediaID,
  path: `/audiobooks/${name}/part.m4b`,
  contentFingerprint: `fp-${mediaID}-${ordinal}`,
  versionLabel: "",
  partOrdinal: ordinal,
});

test("sets a book's series number through the Series tab", async ({ page }) => {
  const mocks: Mocks = { credits: [], writes: [], files: () => [] };
  await mockAudiobook(page, mocks);
  await page.goto(`/web/manage/items/${BOOK}`);

  const tools = page.getByRole("tablist", { name: "Book details" });
  await expect(tools).toBeVisible();
  await expect(page.getByText("Not in a series.")).toBeVisible();

  await page.getByRole("combobox", { name: "Series" }).fill("The Long");
  await page.getByRole("option", { name: "The Long Saga" }).click();
  await page.getByRole("textbox", { name: "Number in series" }).fill("04.50");
  await page.getByRole("button", { name: "Add to series" }).click();

  await expect.poll(() => mocks.writes.length).toBe(1);
  expect(mocks.writes[0]).toMatchObject({
    operation: "SetMediaRelation",
    variables: {
      mediaID: BOOK,
      relation: "contains-book",
      entityID: "series-1",
      attributes: { sequence: "4.5" },
      sortOrder: 4500,
    },
  });
});

test("shows the series position and credits already on a book", async ({ page }) => {
  const mocks: Mocks = {
    credits: [
      {
        entityID: "series-1",
        title: "The Long Saga",
        kind: "series",
        kindDisplayName: "Series",
        kindPluralDisplayName: "Series",
        archetype: "",
        relation: "contains-book",
        attributes: { sequence: "4.5" },
        artworkSlots: [],
      },
      {
        entityID: "person-1",
        title: "Ada Narrator",
        kind: "person",
        kindDisplayName: "Person",
        kindPluralDisplayName: "People",
        archetype: "",
        relation: "credited-on",
        attributes: { role: "author,narrator" },
        artworkSlots: [],
      },
    ],
    writes: [],
    files: () => [],
  };
  await mockAudiobook(page, mocks);
  await page.goto(`/web/manage/items/${BOOK}`);

  await expect(page.getByText("Book 4.5")).toBeVisible();
  await page.getByRole("tab", { name: "Credits" }).click();
  await expect(page.getByText("Ada Narrator")).toBeVisible();
  await expect(page.getByRole("button", { name: /Remove Ada Narrator as/ })).toHaveCount(2);
});

test("combines two folders from the Parts tab", async ({ page }) => {
  let combined = false;
  const mocks: Mocks = {
    credits: [],
    writes: [],
    files: () =>
      combined
        ? [part(BOOK, "Book One", 1), part(OTHER, "Book Two", 2)]
        : [part(BOOK, "Book One", 1)],
  };
  await mockAudiobook(page, mocks);
  await page.goto(`/web/manage/items/${BOOK}`);

  await page.getByRole("tab", { name: "Parts" }).click();
  await expect(page.getByTestId("assign-part-row")).toHaveCount(1);

  const picker = page.getByRole("combobox", { name: "Books to combine" });
  await picker.fill("Book Two");
  await page.getByRole("option", { name: /Book Two/ }).click();
  combined = true;
  await page.getByRole("button", { name: "Combine into this book" }).click();

  await expect.poll(() => mocks.writes.length).toBe(1);
  expect(mocks.writes[0]).toMatchObject({
    operation: "CombineMedia",
    variables: { targetMediaID: BOOK, sourceMediaIDs: [OTHER] },
  });
  await expect(page.getByText("Books combined.")).toBeVisible();
  await expect(page.getByTestId("assign-part-row")).toHaveCount(2);
});
