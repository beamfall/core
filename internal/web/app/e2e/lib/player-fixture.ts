// The routed demo clip and the player opener shared by player.spec.ts and catalog.spec.ts.

import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, type Locator, type Page } from "./test";

const mediaPath = join(
  import.meta.dirname,
  "..",
  "..",
  "..",
  "..",
  "store",
  "seedmedia",
  "acceptance-review-demo.mp4",
);
const mediaURL = "/api/e2e/acceptance-review-demo.mp4";
const media = readFileSync(mediaPath);

export async function openPlayer(page: Page): Promise<{ stage: Locator; video: Locator }> {
  await page.addInitScript(() => {
    type AudioTrack = { enabled: boolean; label: string; language: string };
    const audioTracks = new WeakMap<HTMLMediaElement, AudioTrack[]>();
    Object.defineProperty(HTMLMediaElement.prototype, "audioTracks", {
      configurable: true,
      get() {
        let tracks = audioTracks.get(this);
        if (!tracks) {
          tracks = [
            { enabled: true, label: "English", language: "en" },
            { enabled: false, label: "Spanish", language: "es" },
          ];
          audioTracks.set(this, tracks);
        }
        return tracks;
      },
    });

    const installSubtitleTracks = (video: HTMLVideoElement) => {
      if (video.dataset.visualTracksInstalled) return;
      video.dataset.visualTracksInstalled = "true";
      const english = video.addTextTrack("subtitles", "English", "en");
      english.mode = "showing";
      video.addTextTrack("subtitles", "Spanish", "es").mode = "disabled";
    };
    new MutationObserver((records) => {
      for (const record of records) {
        for (const node of record.addedNodes) {
          if (!(node instanceof Element)) continue;
          if (node instanceof HTMLVideoElement) installSubtitleTracks(node);
          for (const video of node.querySelectorAll("video")) installSubtitleTracks(video);
        }
      }
    }).observe(document, { childList: true, subtree: true });
  });

  // The now-playing read names the item's container Entity, which is what the
  // per-collection skip-interval row is keyed to and labelled with (CORE-1143).
  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as { query?: string } | null;
    if (!body?.query?.startsWith("query Media(")) return route.fallback();
    await route.fulfill({
      json: {
        data: {
          media: {
            id: "media-alpha",
            title: "Acceptance review demo",
            artworkSlots: {},
            credits: [
              {
                entityID: "entity-demo-show",
                title: "Demo Show",
                kind: "series",
                archetype: "container",
                relation: "part-of",
              },
            ],
          },
        },
      },
    });
  });
  await page.route("**/api/playback-info", async (route) => {
    expect(route.request().method()).toBe("POST");
    await route.fulfill({
      json: {
        decision: "direct-play",
        streams: [{ kind: "direct-play", url: mediaURL }],
      },
    });
  });
  await page.route(`**${mediaURL}`, (route) => {
    const range = route.request().headers().range;
    if (!range) {
      return route.fulfill({ body: media, contentType: "video/mp4" });
    }
    const [startText, endText] = range.replace("bytes=", "").split("-");
    const start = Number(startText);
    const end = endText ? Math.min(Number(endText), media.length - 1) : media.length - 1;
    return route.fulfill({
      status: 206,
      body: media.subarray(start, end + 1),
      headers: {
        "Accept-Ranges": "bytes",
        "Content-Range": `bytes ${start}-${end}/${media.length}`,
        "Content-Type": "video/mp4",
      },
    });
  });

  await page.goto("/web/watch/media-alpha");
  const video = page.locator("video");
  const scrubber = page.getByRole("slider", { name: "Playback position" });
  await expect(video).toBeVisible();
  await expect(
    page.getByRole("heading", { name: "Acceptance review demo", level: 2 }),
  ).toBeVisible();
  await expect(scrubber).toBeVisible();
  await expect.poll(() => video.evaluate((element) => element.duration)).toBe(2);
  // Wait for the one-shot canplay listener to start playback. Media readiness
  // can advance before the queued listener runs and overrides a pause.
  await expect.poll(() => video.evaluate((element) => !element.paused || element.ended)).toBe(true);
  await video.evaluate((element) => {
    element.pause();
    element.currentTime = 1;
  });
  await expect
    .poll(() =>
      video.evaluate((element) => element.paused && !element.seeking && element.currentTime === 1),
    )
    .toBe(true);
  await expect(scrubber).toHaveAttribute("aria-valuenow", "1");
  return { stage: video.locator(".."), video };
}
