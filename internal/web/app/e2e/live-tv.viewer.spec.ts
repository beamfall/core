// feature:live-tv (ADR-0244 D5, CORE-3778: lineup, time-grid guide, tune and live edge)
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Page, test } from "./lib/test";

// The harness server seeds no live Library, so this spec stands one up over
// the real server: it marks the first seeded Library as bound to a plugin
// declaring the `live-source` capability, then answers the live graph reads,
// Playback Info and the HLS window from fixtures. Everything else (session,
// enrollment, manifest, navigation) is the real server's.
const LIVE_PLUGIN = "e2e-live";
const SOURCE_NEWS = "live-source-news";
const SOURCE_FAMILY = "live-source-family";

// The browser-compat fMP4 HLS fixture (2s, H.264/AAC): what core's live
// playlist looks like to a player, minus the sliding window.
const fixtures = join(import.meta.dirname, "fixtures");
const playlist = readFileSync(join(fixtures, "browser-compat.m3u8"), "utf8");
const initSegment = readFileSync(join(fixtures, "browser-compat-init.mp4"));
const mediaSegment = readFileSync(join(fixtures, "browser-compat0.m4s"));

// Tests run muted (owner rule): nothing here is about audio output.
test.use({ launchOptions: { args: ["--mute-audio"] } });

function iso(ms: number): string {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");
}

interface Slot {
  liveSourceID: string;
  start: string;
  end: string;
  title?: string;
  artworkURL?: string;
  rating?: string;
  withheld?: boolean;
}

function scheduleAround(now: number): Slot[] {
  const min = 60_000;
  return [
    {
      liveSourceID: SOURCE_NEWS,
      start: iso(now - 30 * min),
      end: iso(now + 30 * min),
      title: "Evening Bulletin",
      artworkURL: "/api/e2e/live-art.png",
    },
    {
      liveSourceID: SOURCE_NEWS,
      start: iso(now + 30 * min),
      end: iso(now + 90 * min),
      title: "Weather Hour",
    },
    // What core sends a managed Profile whose ceiling refuses this airing:
    // timing and rating only (graph.ScheduleSlotInfo.withheld).
    {
      liveSourceID: SOURCE_FAMILY,
      start: iso(now - 15 * min),
      end: iso(now + 45 * min),
      rating: "TV-MA",
      withheld: true,
    },
  ];
}

async function installLiveRoutes(page: Page): Promise<{ libraryID: string; nodeID: string }> {
  // The real manifest decides which Library becomes the live one.
  const found = { libraryID: "", nodeID: "" };
  await page.route("**/api/manifest*", async (route) => {
    const response = await route.fetch();
    const manifest = await response.json();
    const node = manifest.navigation.find((entry: { libraryID?: string }) => entry.libraryID);
    if (node) {
      found.libraryID = node.libraryID;
      found.nodeID = node.id;
      for (const library of manifest.libraries) {
        if (library.id === node.libraryID) library.pluginID = LIVE_PLUGIN;
      }
    }
    await route.fulfill({ response, json: manifest });
  });

  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as {
      query: string;
      variables?: Record<string, unknown>;
    };
    const operation = /^query (\w+)/.exec(body.query)?.[1];
    if (operation === "ViewerPlugins") {
      const response = await route.fetch();
      const json = await response.json();
      json.data.plugins = [
        ...(json.data.plugins ?? []),
        {
          id: LIVE_PLUGIN,
          displayName: "Live",
          mediaClasses: [],
          presentation: null,
          capabilities: ["live-source"],
        },
      ];
      await route.fulfill({ response, json });
      return;
    }
    if (operation === "LiveSources") {
      const now = Date.now();
      const slots = scheduleAround(now);
      const nowOf = (id: string) =>
        slots.find((s) => s.liveSourceID === id && Date.parse(s.start) <= now) ?? null;
      const nextOf = (id: string) =>
        slots.find((s) => s.liveSourceID === id && Date.parse(s.start) > now) ?? null;
      await route.fulfill({
        json: {
          data: {
            liveSources: [
              {
                id: SOURCE_NEWS,
                libraryID: found.libraryID,
                number: "1",
                title: "City News",
                now: nowOf(SOURCE_NEWS),
                next: nextOf(SOURCE_NEWS),
              },
              {
                id: SOURCE_FAMILY,
                libraryID: found.libraryID,
                number: "2",
                title: "Late Movies",
                now: nowOf(SOURCE_FAMILY),
                next: nextOf(SOURCE_FAMILY),
              },
            ],
          },
        },
      });
      return;
    }
    if (operation === "LiveSchedule") {
      const variables = body.variables ?? {};
      await route.fulfill({
        json: {
          data: {
            liveSchedule: {
              from: variables.from,
              to: variables.to,
              truncated: false,
              slots: scheduleAround(Date.now()),
            },
          },
        },
      });
      return;
    }
    await route.fallback();
  });

  await page.route("**/api/playback-info", async (route) => {
    const { mediaID } = route.request().postDataJSON() as { mediaID: string };
    expect(mediaID).toBe(SOURCE_NEWS);
    await route.fulfill({
      json: { decision: "direct", streams: [{ kind: "hls", url: "/api/e2e/live.m3u8" }] },
    });
  });
  await page.route("**/api/e2e/live.m3u8", (route) =>
    route.fulfill({ contentType: "application/vnd.apple.mpegurl", body: playlist }),
  );
  await page.route("**/api/e2e/browser-compat-init.mp4", (route) =>
    route.fulfill({ contentType: "video/mp4", body: initSegment }),
  );
  await page.route("**/api/e2e/browser-compat0.m4s", (route) =>
    route.fulfill({ contentType: "video/iso.segment", body: mediaSegment }),
  );
  return found;
}

test("live TV: guide grid, withheld slots, tune and live edge", async ({ page }) => {
  const live = await installLiveRoutes(page);
  await page.goto("/web/");
  await expect.poll(() => live.nodeID, { message: "a seeded Library node" }).not.toBe("");
  await page.goto(`/web/n/${live.nodeID}`);

  // The lineup: now/next per Live Source.
  await expect(page.getByRole("button", { name: "On now" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(page.getByText("Evening Bulletin")).toBeVisible();

  // The guide: a time grid over the window read.
  await page.getByRole("button", { name: "Guide", exact: true }).click();
  const guide = page.getByRole("region", { name: "Programme guide" });
  const news = guide.getByRole("group", { name: "City News" });
  const family = guide.getByRole("group", { name: "Late Movies" });
  const airing = news.getByRole("button", { name: /^Evening Bulletin, / });
  await expect(airing).toHaveAttribute("aria-current", "time");

  // A withheld slot keeps its time and shows no title or artwork.
  const withheld = family.getByRole("button", { name: /^Not available, / });
  await expect(withheld).toBeVisible();
  await expect(withheld).not.toContainText("TV-MA");
  await expect(withheld.locator("img")).toHaveCount(0);

  // Keyboard: one tab stop, arrows move between slots and rows.
  await airing.focus();
  await page.keyboard.press("ArrowRight");
  await expect(news.getByRole("button", { name: /^Weather Hour, / })).toBeFocused();
  await page.keyboard.press("ArrowLeft");
  await expect(airing).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(withheld).toBeFocused();

  // Pointer: the withheld slot's detail has no title, text or artwork.
  await withheld.click();
  const detail = page.getByRole("region", { name: "Programme details" });
  await expect(detail.getByRole("heading", { name: "Not available" })).toBeVisible();
  await expect(detail.locator("img")).toHaveCount(0);

  // Tune from the airing slot and reach the live edge.
  await airing.click();
  await expect(detail.getByRole("heading", { name: "Evening Bulletin" })).toBeVisible();
  await detail.getByRole("button", { name: "Watch live" }).click();
  await expect(page).toHaveURL(new RegExp(`/web/live/${live.libraryID}/${SOURCE_NEWS}$`));
  await expect(page.getByRole("heading", { name: "City News" })).toBeVisible();
  await expect
    .poll(() => page.locator("video").evaluate((video: HTMLVideoElement) => video.currentTime))
    .toBeGreaterThan(0);
  await expect(page.getByText("Live", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Go to live" })).toHaveCount(0);
  // No seek bar: the only slider is the volume.
  await expect(page.getByRole("slider")).toHaveCount(1);
  await expect(page.getByRole("slider", { name: "Volume" })).toBeVisible();
});
