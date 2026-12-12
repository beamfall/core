import type { Page } from "@playwright/test";
import { expect, test } from "./lib/test";

// CORE-3136 smoke: the karaoke Songbook editor against mocked GraphQL. Assertions
// only (no screenshot goldens): pattern fill, artist/title swap, the missing-.cdg
// flag and the disc-then-track order.

interface Song {
  id: string;
  title: string;
  file: string;
  fields: Record<string, string>;
}

function field(name: string, value: string) {
  return { name, type: "text", value, label: name };
}

async function mockSongbook(page: Page, songs: Song[], writes: unknown[] = []) {
  const byID = new Map(songs.map((song) => [song.id, song]));
  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as {
      query: string;
      variables?: Record<string, unknown>;
    };
    const operation = /^(?:query|mutation) (\w+)/.exec(body.query)?.[1];
    const song = byID.get(String(body.variables?.mediaID ?? ""));
    const data: Record<string, unknown> | undefined = {
      Libraries: {
        libraries: [
          {
            id: "lib-karaoke",
            title: "Karaoke",
            pluginID: "karaoke",
            previewClips: false,
            showOnHome: true,
            restricted: false,
            roots: [],
            icon: "",
            iconChoice: "",
            defaultIcon: "",
          },
        ],
      },
      LibraryItems: {
        libraryItems: {
          total: songs.length,
          items: songs.map(({ id, title }) => ({ id, kind: "media", title })),
          facets: null,
          letters: [],
          dates: [],
        },
      },
      MediaFields: {
        mediaFields: Object.entries(song?.fields ?? {}).map(([name, value]) => field(name, value)),
      },
      MediaFiles: {
        mediaFiles: song
          ? [{ mediaID: song.id, path: `/karaoke/${song.file}`, contentFingerprint: song.id }]
          : [],
      },
      BatchEditPreview: {
        batchEditPreview: [],
      },
      BatchEditApply: { batchEditApply: [] },
    }[operation ?? ""];
    if (!data) {
      await route.fallback();
      return;
    }
    if (operation === "BatchEditPreview" || operation === "BatchEditApply") {
      writes.push({ operation, items: body.variables?.items });
    }
    await route.fulfill({ json: { data } });
  });
}

const songCells = (page: Page) => page.getByRole("textbox", { name: /^Song for / });
const songValues = (page: Page) =>
  songCells(page).evaluateAll((inputs) => inputs.map((input) => (input as HTMLInputElement).value));

test("fills artist, song, disc and track from the filename pattern", async ({ page }) => {
  const writes: unknown[] = [];
  await mockSongbook(
    page,
    [
      {
        id: "song-a",
        title: "Untitled",
        file: "SC1-03 - Queen - Bohemian Rhapsody.cdg",
        fields: { class: "cdg" },
      },
    ],
    writes,
  );
  await page.goto("/web/manage/songbook");
  await expect(page.getByRole("heading", { name: "Karaoke songbook", level: 1 })).toBeVisible();
  await page.getByRole("checkbox", { name: "Select Untitled" }).check();
  await expect(page.getByRole("list", { name: "Pattern preview" })).toContainText("Queen");
  await page.getByRole("button", { name: "Use pattern on selected" }).click();

  await expect(page.getByRole("textbox", { name: "Artist for Untitled" })).toHaveValue("Queen");
  await expect(page.getByRole("textbox", { name: "Song for Untitled" })).toHaveValue(
    "Bohemian Rhapsody",
  );
  await expect(page.getByRole("textbox", { name: "Disc for Untitled" })).toHaveValue("SC1");
  await expect(page.getByRole("textbox", { name: "Track for Untitled" })).toHaveValue("03");
  await expect(page.getByText("1 song selected")).toBeVisible();

  await page.getByRole("button", { name: "Preview edits" }).click();
  await expect.poll(() => writes.length).toBe(1);
  expect(JSON.stringify(writes[0])).toContain("Queen");
});

test("swaps artist and title on the selected songs", async ({ page }) => {
  await mockSongbook(page, [
    {
      id: "song-a",
      title: "Freddie Mercury",
      file: "x.cdg",
      fields: { artist: "Somebody To Love", class: "cdg" },
    },
    {
      id: "song-b",
      title: "Unselected Song",
      file: "y.cdg",
      fields: { artist: "Unselected Artist", class: "cdg" },
    },
  ]);
  await page.goto("/web/manage/songbook");
  await page.getByRole("checkbox", { name: "Select Freddie Mercury" }).check();
  await page.getByRole("button", { name: "Swap artist and title" }).click();

  await expect(page.getByRole("textbox", { name: "Artist for Freddie Mercury" })).toHaveValue(
    "Freddie Mercury",
  );
  await expect(page.getByRole("textbox", { name: "Song for Freddie Mercury" })).toHaveValue(
    "Somebody To Love",
  );
  await expect(page.getByRole("textbox", { name: "Song for Unselected Song" })).toHaveValue(
    "Unselected Song",
  );
  await expect(page.getByText("2 edits pending")).toBeVisible();
});

test("flags songs that have no .cdg and filters to them", async ({ page }) => {
  await mockSongbook(page, [
    { id: "with-cdg", title: "Has Graphics", file: "a.cdg", fields: { class: "cdg" } },
    { id: "no-cdg", title: "Audio Only", file: "b.mp3", fields: { class: "audio" } },
  ]);
  await page.goto("/web/manage/songbook");
  await expect(songCells(page)).toHaveCount(2);
  await expect(page.getByRole("row", { name: /Audio Only/ })).toContainText("No .cdg");
  await expect(page.getByRole("row", { name: /Has Graphics/ })).not.toContainText("No .cdg");

  await page.getByRole("checkbox", { name: "Only songs missing a .cdg" }).check();
  await expect(songCells(page)).toHaveCount(1);
  await expect(page.getByRole("textbox", { name: "Song for Audio Only" })).toBeVisible();
});

test("orders songs by disc and then by track", async ({ page }) => {
  const song = (id: string, disc: string, track: string): Song => ({
    id,
    title: `${disc} track ${track}`,
    file: `${id}.cdg`,
    fields: { brand: "SC", "disc-id": disc, track, class: "cdg" },
  });
  await mockSongbook(page, [song("c", "SC2", "1"), song("b", "SC1", "10"), song("a", "SC1", "2")]);
  await page.goto("/web/manage/songbook");
  await expect(songCells(page)).toHaveCount(3);
  await page.getByRole("button", { name: "Disc order" }).click();
  await expect.poll(() => songValues(page)).toEqual(["SC1 track 2", "SC1 track 10", "SC2 track 1"]);
});
