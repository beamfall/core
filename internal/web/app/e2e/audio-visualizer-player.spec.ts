import {
  routeSyntheticAlbum,
  type SyntheticTrack,
  syntheticStreamURL,
} from "./lib/synthetic-audio";
import { expect, test } from "./lib/test";

// The audio stage's Oscillux visualizer (CORE-1309), in a real browser behind
// the real server's CSP: the wasm core compiles, the visual draws through the
// present pass and the flash limiter, and the picture moves while the track
// plays. The analysis hears the playing element (CORE-2209), so the track is
// fetched once, by the element, and never again for analysis. Headless Chromium draws WebGL on SwiftShader unless it is given the
// GPU, and the visualizer refuses a software context (see
// audio-visualizer-software-player.spec.ts), so this file runs on the GPU.
// The player projects' testMatch (/player\.spec\.ts/) picks this file up.
// Focused run:
//
//   npx playwright test e2e/audio-visualizer-player.spec.ts --project=player-desktop

const TRACK: SyntheticTrack = {
  id: "media-visualizer-one",
  title: "Visualizer One",
  poster: "/web/manifest-icon-192.png",
  frequency: 220,
  seconds: 20,
};

test.use({ serviceWorkers: "block", launchOptions: { args: ["--enable-gpu", "--mute-audio"] } });

test("an audio item plays with an Oscillux visual in the stage", async ({ page }) => {
  test.setTimeout(60_000);
  const problems: string[] = [];
  page.on("console", (message) => {
    if (message.text().startsWith("visualizer:")) problems.push(message.text());
  });
  page.on("pageerror", (error) => problems.push(error.message));
  // Every read of the track: the element's own, as media, and any other. A
  // media read that resumes past byte 0 continues the element's one fetch.
  const reads: string[] = [];
  page.on("request", (request) => {
    if (new URL(request.url()).pathname !== syntheticStreamURL(TRACK)) return;
    const range = request.headers().range ?? "";
    if (request.resourceType() !== "media" || !range || range.startsWith("bytes=0-")) {
      reads.push(`${request.resourceType()} ${range}`);
    }
  });
  await routeSyntheticAlbum(page, [TRACK]);
  await page.goto(`/web/watch/${TRACK.id}`);
  await expect(page.getByRole("heading", { name: TRACK.title, level: 2 })).toBeVisible();
  const video = page.locator("video");
  await expect.poll(() => video.evaluate((v: HTMLVideoElement) => v.duration)).toBeGreaterThan(0);
  // Start it the way a listener does, whether or not the browser autoplayed it.
  if (await video.evaluate((v: HTMLVideoElement) => v.paused)) {
    await page.getByRole("button", { name: "Play", exact: true }).click();
  }
  await expect
    .poll(() => video.evaluate((v: HTMLVideoElement) => v.currentTime), { timeout: 15_000 })
    .toBeGreaterThan(1);

  const canvas = page.locator("[data-visualizer-slot] canvas");
  const modes = page.getByRole("group", { name: "Listening mode" });
  await expect(modes.getByRole("button", { name: "Artwork" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  await expect(canvas).toHaveCount(0);
  const metadata = page.locator(".bf-audio-stage .bf-audio-meta");
  await expect(metadata).toBeVisible();
  await page.evaluate(() => document.fonts.ready);
  const artworkBounds = await metadata.boundingBox();
  await modes.getByRole("button", { name: "Ambient" }).click();
  await expect(canvas).toBeVisible();
  expect(await metadata.boundingBox()).toEqual(artworkBounds);
  await modes.getByRole("button", { name: "Artwork" }).click();
  await expect(canvas).toHaveCount(0);
  expect(await metadata.boundingBox()).toEqual(artworkBounds);
  await modes.getByRole("button", { name: "Visualizer" }).click();
  await expect(canvas).toBeVisible();
  expect(await metadata.boundingBox()).toEqual(artworkBounds);
  // A new canvas already has a 300 x 150 backing store. Wait for fitCanvas
  // to size a displayed frame instead of capturing the empty startup state.
  await expect
    .poll(() =>
      canvas.evaluate(
        (c: HTMLCanvasElement) =>
          Number.parseFloat(c.style.width) > 0 &&
          Number.parseFloat(c.style.height) > 0 &&
          c.clientWidth > 0 &&
          c.clientHeight > 0 &&
          c.width >= 64 &&
          c.height >= 36,
      ),
    )
    .toBe(true);
  // Two frames half a second apart differ: the visual is drawing and moving.
  const first = await canvas.screenshot();
  await page.waitForTimeout(500);
  const second = await canvas.screenshot();
  expect(first.equals(second)).toBe(false);
  await test.info().attach("visual", { body: second, contentType: "image/png" });
  expect(problems).toEqual([]);
  expect(reads).toHaveLength(1);
  expect(reads[0]).toMatch(/^media /);
});
