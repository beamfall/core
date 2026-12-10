import { blockAutoplay, routeSyntheticAlbum, type SyntheticTrack } from "./lib/synthetic-audio";
import { expect, type Page, test } from "./lib/test";

// The music stage reflows when the window shrinks (CORE-4038). During a resize
// fade the visualizer canvas keeps the size of the frame it started
// (Visualizer.tsx fitCanvas) and the stage does not clip it, so a frame held
// from a wider window used to widen the whole document: the page scrolled
// sideways and the transport's last control left the viewport. Headless
// Chromium has only software WebGL, where the visualizer draws nothing
// (audio-visualizer-software-player.spec.ts), so a stand-in canvas holds the
// wide frame. The player projects' testMatch (/player\.spec\.ts/) picks this
// file up. Focused run:
//
//   npx playwright test e2e/audio-stage-resize-player.spec.ts --project=player-desktop

const TRACK: SyntheticTrack = {
  id: "media-stage-resize",
  title: "Stage Resize",
  frequency: 262,
  seconds: 20,
};

test.use({ serviceWorkers: "block", launchOptions: { args: ["--mute-audio"] } });

async function layout(page: Page) {
  return page.evaluate(() => {
    const controls = [...document.querySelectorAll<HTMLElement>(".bf-transport button")].filter(
      (button) => button.getClientRects().length > 0,
    );
    return {
      viewport: { width: window.innerWidth, height: window.innerHeight },
      document: {
        width: document.documentElement.scrollWidth,
        height: document.documentElement.scrollHeight,
      },
      controls: controls.length,
      rightmost: Math.max(...controls.map((button) => button.getBoundingClientRect().right)),
    };
  });
}

test("the music stage reflows to a narrower window with a wide visualizer frame held", async ({
  page,
}) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.addInitScript(blockAutoplay);
  await routeSyntheticAlbum(page, [TRACK]);
  await page.goto(`/web/watch/${TRACK.id}`);
  await expect(page.getByRole("heading", { name: TRACK.title, level: 2 })).toBeVisible({
    timeout: 20_000,
  });
  await expect(page.locator(".bf-transport")).toBeVisible();

  // A frame started at 1600 x 900, held through the fade after the shrink.
  await page.locator("[data-visualizer-slot]").evaluate((slot) => {
    const canvas = document.createElement("canvas");
    canvas.className = "bf-audio-visualizer-canvas";
    canvas.style.width = "1600px";
    canvas.style.height = "900px";
    slot.append(canvas);
  });

  for (const size of [
    { width: 1600, height: 900 },
    { width: 1050, height: 800 },
    { width: 700, height: 700 },
  ]) {
    await page.setViewportSize(size);
    await expect.poll(() => layout(page)).toMatchObject({ viewport: size, document: size });
    const now = await layout(page);
    expect(now.controls).toBeGreaterThan(0);
    expect(now.rightmost).toBeLessThanOrEqual(size.width);
  }
});
