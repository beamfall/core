import type { Page } from "@playwright/test";
import { mediaPath } from "../src/areas/viewer/lib/mediaAddress";
import {
  removeAudioLibrary,
  type SeededAudioLibrary,
  seedAudioLibrary,
  TEST_ALBUM,
} from "./lib/audio-library";
import { collectFatalErrors, harnessState } from "./lib/spec";
import { expect, test } from "./lib/test";

// The audio stage cross-fades its title: the outgoing layer stays mounted (data-state="out")
// for a moment after a track change, so match only the layer that is coming in.
const AUDIO_TITLE = '.bf-audio-meta-layer[data-state="in"] .bf-audio-title';

// MUSIC (CORE-1640): real audio playback in the browser. A Music-plugin Library of
// generated, tagged tracks is scanned into the self-booted server, then the viewer
// plays them with no network mocks: the media element runs, the audio stage and
// Media Session describe the track, and the queue advances on its own.

test.describe.configure({ mode: "serial" });

let library: SeededAudioLibrary;

test.beforeAll(async () => {
  test.setTimeout(120_000);
  // Opening the dock and observing the clock can outlast a two-second track
  // on a busy runner. Keep real playback and a natural end within the 15s advance checks.
  library = await seedAudioLibrary(harnessState().baseURL, { ...TEST_ALBUM, seconds: 8 }, 60_000);
});

test.afterAll(async () => {
  if (library) await removeAudioLibrary(harnessState().baseURL, library);
});

interface MediaState {
  paused: boolean;
  currentTime: number;
}

async function mediaState(page: Page): Promise<MediaState | null> {
  return page.evaluate(() => {
    const element = document.querySelector<HTMLMediaElement>("video, audio");
    return element ? { paused: element.paused, currentTime: element.currentTime } : null;
  });
}

async function sessionMetadata(page: Page) {
  return page.evaluate(() => {
    const metadata = navigator.mediaSession?.metadata;
    return metadata
      ? { title: metadata.title, artist: metadata.artist, album: metadata.album }
      : null;
  });
}

/** Asserts the media element is running and its clock moves past `after` seconds. */
async function expectPlaying(page: Page, after = 0): Promise<void> {
  await expect.poll(async () => (await mediaState(page))?.paused, { timeout: 10_000 }).toBe(false);
  await expect
    .poll(async () => (await mediaState(page))?.currentTime ?? 0, { timeout: 10_000 })
    .toBeGreaterThan(after);
}

/**
 * A track's watch address can use a bare ID, a standalone token, or a
 * readable slug ending in the same token (CORE-2329).
 */
function watchAddress(id: string): RegExp {
  const token = id.replace(/^media-sha256-/, "").replace(/^media-sample1-/, "sample1[.]");
  const segment = "[^/?#]+";
  return new RegExp(`/web/watch/(?:${segment}/)?(?:${id}|${token}|${segment}-${token})$`);
}

/**
 * Audio playback from album/detail surfaces starts in the docked mini player
 * without leaving the page; expand it into the full watch view so AudioStage
 * assertions run against the active session.
 */
async function openDockedPlayer(
  page: Page,
  stayingOn: RegExp,
  targetWatchURL: RegExp,
): Promise<void> {
  const mini = page.getByRole("region", { name: "Now playing" });
  await expect(mini).toBeVisible();
  await expect(page).toHaveURL(stayingOn);
  await expect.poll(async () => (await mediaState(page))?.paused, { timeout: 10_000 }).toBe(false);
  await mini.getByRole("button", { name: "Open player" }).click();
  await expect(page).toHaveURL(targetWatchURL);
}

/** Plays Track One from its album page's track list (CORE-1635), which starts docked playback. */
async function playAlbumFromTrackOne(page: Page): Promise<void> {
  await page.goto(`/web/entity/${library.albumEntityID}`);
  await page
    .getByRole("button", { name: /Track One/ })
    .first()
    .click();
  await openDockedPlayer(page, /\/web\/entity\//, watchAddress(library.tracks[0].id));
}

test("plays an album and advances to its next track (CORE-1640)", async ({ page }) => {
  test.setTimeout(60_000);
  const errors = collectFatalErrors(page);
  const [first, second] = library.tracks;
  await playAlbumFromTrackOne(page);

  await Promise.all([
    expect(page.locator(AUDIO_TITLE)).toHaveText(first.title),
    expect
      .poll(() => sessionMetadata(page))
      .toEqual({ title: first.title, artist: TEST_ALBUM.artist, album: TEST_ALBUM.album }),
    expectPlaying(page),
  ]);
  const started = (await mediaState(page))?.currentTime ?? 0;
  await expectPlaying(page, started);

  // The queue moves on without a click.
  expect(`/web${mediaPath("watch", second.id)}`).toMatch(watchAddress(second.id));
  const sampledID = "media-sample1-0123456789abcdef0";
  for (const [readable, expected] of [
    [undefined, "/web/watch/sample1.0123456789abcdef0"],
    [{ library: "music", words: "音楽" }, "/web/watch/music/sample1.0123456789abcdef0"],
    [
      { library: "music", words: "Track Two" },
      "/web/watch/music/track-two-sample1.0123456789abcdef0",
    ],
  ] as const) {
    const address = `/web${mediaPath("watch", sampledID, readable)}`;
    expect(address).toBe(expected);
    expect(address).toMatch(watchAddress(sampledID));
  }
  await expect(page).toHaveURL(watchAddress(second.id), { timeout: 15_000 });
  await expect(page.locator(AUDIO_TITLE)).toHaveText(second.title);
  await expectPlaying(page);
  await expect
    .poll(() => sessionMetadata(page))
    .toEqual({ title: second.title, artist: TEST_ALBUM.artist, album: TEST_ALBUM.album });
  expect(errors).toEqual([]);
});

test("direct audio links keep the open playlist steady across an advance", async ({ page }) => {
  const [first, second] = library.tracks;
  await page.goto(`/web${mediaPath("watch", first.id)}`);
  const toggle = page.getByRole("button", { name: "Playlist", exact: true });
  await toggle.click();
  const drawer = page.getByRole("complementary", { name: "Playlist" });
  await expect(drawer).toHaveCSS("animation-name", "none");
  const original = await drawer.elementHandle();
  await expect(drawer.locator('[aria-current="true"]')).toHaveText(new RegExp(first.title));
  await expect(page.locator(".bf-audio-upnext")).toHaveCount(0);
  await expect(drawer.locator('[aria-current="true"]')).toHaveText(new RegExp(second.title), {
    timeout: 15000,
  });
  expect(await original.evaluate((node) => node.isConnected)).toBe(true);
  await expect(drawer).toHaveCSS("opacity", "1");
  await expect(toggle).toHaveAttribute("aria-pressed", "true");
});

test("elapsed clock advances (CORE-1491)", async ({ page }) => {
  test.setTimeout(60_000);
  await playAlbumFromTrackOne(page);
  await expect(page.locator(AUDIO_TITLE)).toHaveText(library.tracks[0].title);
  await expectPlaying(page);
  await expect(page.locator(".bf-time.is-start")).not.toHaveText("0:00", { timeout: 10_000 });
});

// CORE-1490: Recently Added mixes audio with the seed's video. Playing a track
// from that list must queue only the audio items, so the audio stage counts the
// audio alone. Rows carry their mediaClass (CORE-1492), so the player narrows the
// queue by class; before that it counted the video too. Home and its See all
// page fold an album's new tracks into one card (CORE-2524, CORE-2823), so the
// spec seeds two one-track albums: a track alone in its container stays a track.
// A queue of one shows no position, hence two.
const SINGLES = ["Lone Track", "Other Track"].map((track, index) => ({
  artist: "Single Artist",
  album: `Single ${index + 1}`,
  tracks: [track],
  seconds: 2,
}));

test("a track from a mixed shelf queues only audio items (CORE-1490)", async ({ page }) => {
  test.setTimeout(120_000);
  const singles = await Promise.all(
    SINGLES.map((spec) => seedAudioLibrary(harnessState().baseURL, spec, 60_000)),
  );
  try {
    await page.goto("/web/");
    // Recently Added by name: earlier specs also fill "Your Most-Played" with the
    // video and a track, and that shelf queues a single audio item.
    await page
      .locator("section")
      .filter({ has: page.getByRole("heading", { name: "Recently Added" }) })
      .getByRole("button", { name: "See all" })
      .click();
    await expect(page).toHaveURL(/\/seeall\//);
    // The URL changes before the See all route replaces Home, so wait for the
    // page's own h1 (Home's shelf titles are h2); otherwise "Sample Media" can
    // match a Home card too.
    await expect(
      page.getByRole("heading", {
        name: "Recently Added",
        level: 1,
        exact: true,
      }),
    ).toBeVisible();
    await expect(page.getByRole("link", { name: /Sample Media/ })).toBeVisible();
    await page
      .getByRole("link", { name: /Lone Track/ })
      .first()
      .click();
    await page.locator(".bf-detail-play").click();
    await openDockedPlayer(page, /\/web\/media\//, /\/web\/watch\//);
    await expect(page.locator(AUDIO_TITLE)).toHaveText("Lone Track");
    await expectPlaying(page);
    await expect(page.locator(".bf-audio-position")).toHaveText(/ of 2$/, {
      timeout: 5_000,
    });
  } finally {
    await Promise.all(singles.map((single) => removeAudioLibrary(harnessState().baseURL, single)));
  }
});
