import { openPlayer } from "./lib/player-fixture";
import { type CDPSession, expect, type Locator, type Page, test } from "./lib/test";
import { expectVisualParity, settleFrames } from "./lib/visual-parity";

function transportTrigger(page: Page, name: string): Locator {
  return page
    .getByRole("combobox", { name, exact: true })
    .or(page.getByRole("button", { name, exact: true }))
    .first();
}

async function openTransportState(
  page: Page,
  menuName: string,
  selectedName: string,
): Promise<void> {
  const trigger = transportTrigger(page, menuName);
  await trigger.focus();
  await expect(trigger).toBeFocused();
  await page.keyboard.press("Enter");
  const listbox = page.getByRole("listbox", { name: menuName });
  await expect(listbox).toBeVisible();
  const option = listbox.getByRole("option", { name: selectedName, exact: true });
  await expect(option).toHaveAttribute("aria-selected", "true");
  await page.keyboard.press("ArrowDown");
  await expect(listbox.locator("[data-highlighted]")).toHaveCount(1);
  await page.keyboard.type(selectedName);
  await expect(option).toHaveAttribute("data-highlighted", "");
}

async function selectTransportState(
  page: Page,
  menuName: string,
  selectedName: string,
): Promise<void> {
  const trigger = transportTrigger(page, menuName);
  await trigger.focus();
  await page.keyboard.press("Enter");
  const listbox = page.getByRole("listbox", { name: menuName });
  await expect(listbox).toBeVisible();
  const option = listbox.getByRole("option", { name: selectedName, exact: true });
  await page.keyboard.type(selectedName);
  await expect(option).toHaveAttribute("data-highlighted", "");
  // Settle before each navigation key, and assert the highlight actually left
  // the option in between. This site targets the last option, so a dropped
  // ArrowUp is otherwise masked by ArrowDown clamping back onto it — the round
  // trip would pass while proving nothing.
  await settleFrames(page);
  await page.keyboard.press("ArrowUp");
  await expect(option).not.toHaveAttribute("data-highlighted", "");
  await settleFrames(page);
  await page.keyboard.press("ArrowDown");
  await expect(option).toHaveAttribute("data-highlighted", "");
  await page.keyboard.press("Enter");
  await expect(listbox).toBeHidden();
  await openTransportState(page, menuName, selectedName);
}

async function openSharedSelectState(
  page: Page,
  trigger: Locator,
  selectedName: string,
): Promise<void> {
  const native = (await trigger.evaluate((element) => element.tagName)) === "SELECT";
  if (native) {
    // The open popup is browser/OS chrome and is excluded from Playwright page
    // screenshots. Prove that state through :open, selection, and DOM focus.
    await trigger.selectOption({ label: selectedName });
    await trigger.focus();
    await trigger.click();
    await expect.poll(() => trigger.evaluate((element) => element.matches(":open"))).toBe(true);
    const option = trigger.getByRole("option", { name: selectedName, exact: true });
    await expect
      .poll(() => option.evaluate((element) => (element as HTMLOptionElement).selected))
      .toBe(true);
    await expect(trigger).toBeFocused();
    await settleFrames(page);
    return;
  }

  await trigger.focus();
  await expect(trigger).toBeFocused();
  await page.keyboard.press("Enter");
  const listbox = page.getByRole("listbox");
  await expect(listbox).toBeVisible();
  const option = page.getByRole("option", { name: selectedName, exact: true });
  await page.keyboard.press("ArrowDown");
  await expect(listbox.locator("[data-highlighted]")).toHaveCount(1);
  await page.keyboard.type(selectedName);
  await expect(option).toHaveAttribute("data-highlighted", "");
}

// CORE-1141: secondary playback options live in the transport's settings sheet.
async function setSettingsOpen(page: Page, open: boolean): Promise<void> {
  const button = page.getByRole("button", { name: "Settings", exact: true });
  if ((await button.getAttribute("aria-expanded")) !== String(open)) {
    // On phones the open sheet covers the gear, so close it the way a viewer
    // would from inside it: Escape.
    if (open) await button.click();
    else await page.keyboard.press("Escape");
  }
  await expect(button).toHaveAttribute("aria-expanded", String(open));
  if (open) {
    // Let the sheet and the controls behind its backdrop finish naturally.
    // The gear keeps rotating after the sheet has finished opening.
    await expect(page.locator(".bf-settings")).toBeVisible();
    await page
      .locator(".bf-transport")
      .evaluate((transport) =>
        Promise.all(
          transport.getAnimations({ subtree: true }).map((animation) => animation.finished),
        ),
      );
    await settleFrames(page);
  }
}

async function closeSharedSelectPopup(page: Page): Promise<void> {
  const listbox = page.getByRole("listbox");
  if ((await listbox.count()) > 0 && (await listbox.first().isVisible())) {
    await page.keyboard.press("Escape");
  }
}

async function point(locator: Locator, x: number, y: number) {
  const box = await locator.boundingBox();
  expect(box).not.toBeNull();
  return { x: box!.x + box!.width * x, y: box!.y + box!.height * y };
}

async function swipe(cdp: CDPSession, start: { x: number; y: number }, dy: number) {
  const touch = (y: number) => [{ x: start.x, y, id: 0, radiusX: 1, radiusY: 1, force: 1 }];
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchStart",
    touchPoints: touch(start.y),
  });
  await cdp.send("Input.dispatchTouchEvent", {
    type: "touchMove",
    touchPoints: touch(start.y + dy),
  });
  await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
}

test("visual parity covers every migrated player widget state", async ({
  page,
  isMobile,
}, testInfo) => {
  await openPlayer(page);
  // PlaybackInfoOverlay auto-hides after INFO_OVERLAY_MS (3s); wait for it to
  // settle so visual parity snapshots do not race its fade-out timer.
  await expect(page.locator(".bf-playback-info-overlay")).toBeHidden({ timeout: 5000 });

  // The entire routed clip fits in one response, but transport progress is
  // mirrored from asynchronous media events even while the player is paused.
  await expect(page.locator(".bf-slider-buffered")).toHaveAttribute("style", "width: 100%;");
  await setSettingsOpen(page, true);
  const skipInterval = page.getByRole("combobox", { name: "Skip buttons for Demo Show" });
  try {
    await openSharedSelectState(page, skipInterval, "30s");
    await expectVisualParity(page, testInfo, "player-skip-interval-select-open-focused-selected");
    await page.keyboard.press("Escape");
  } finally {
    // The 30s choice is a stored per-collection preference: restore the default
    // even when the parity check above fails, so a red here cannot make the
    // mobile gesture test seek 60s (CORE-1377).
    await setSettingsOpen(page, true);
    await skipInterval.selectOption({ label: "Skip buttons" });
    await setSettingsOpen(page, false);
  }

  const scrubber = page.getByRole("slider", { name: "Playback position" });
  await scrubber.focus();
  await page.keyboard.press("ArrowRight");
  await expect(scrubber).toHaveAttribute("aria-valuenow", "2");
  await expectVisualParity(page, testInfo, "player-playback-slider-focused-selected");

  const volume = page.getByRole("slider", { name: "Volume" });
  await volume.focus();
  await page.keyboard.press("Home");
  for (let step = 0; step < 8; step++) await page.keyboard.press("ArrowRight");
  await expect
    .poll(() =>
      volume.evaluate(
        (element) => element.getAttribute("aria-valuenow") ?? (element as HTMLInputElement).value,
      ),
    )
    .toBe("0.4");
  await expect(volume).toHaveAttribute("aria-valuetext", /40%/);
  await expectVisualParity(page, testInfo, "player-volume-slider-focused-selected");

  await setSettingsOpen(page, true);
  await selectTransportState(page, "Audio", "Spanish");
  const audioListbox = page.getByRole("listbox", { name: "Audio" });
  await expect(audioListbox.getByRole("option", { name: "Spanish", exact: true })).toHaveAttribute(
    "data-highlighted",
    "",
  );
  await expectVisualParity(page, testInfo, "player-audio-listbox-open-focused-selected");
  const englishAudio = audioListbox.getByRole("option", { name: "English", exact: true });
  await englishAudio.hover();
  await expect(englishAudio).toHaveAttribute("data-highlighted", "");
  await page.keyboard.press("Escape");

  await selectTransportState(page, "Subtitles", "Spanish");
  await expectVisualParity(page, testInfo, "player-subtitles-listbox-open-focused-selected");
  await page.keyboard.press("Escape");

  await openTransportState(page, "Quality", "Original");
  await expectVisualParity(page, testInfo, "player-quality-listbox-open-focused-selected");
  await page.keyboard.press("Escape");

  const speed = page.getByRole("combobox", { name: "Playback speed" });
  await openSharedSelectState(page, speed, "1.25×");
  await expectVisualParity(page, testInfo, "player-speed-select-open-focused-selected");
  await page.keyboard.press("Escape");

  await setSettingsOpen(page, true);
  const subtitleStyling = page.getByRole("button", { name: "Subtitle styling" });
  await expect(subtitleStyling).toBeVisible();
  await subtitleStyling.click();
  const subtitleDialog = page.getByRole("dialog", { name: "Subtitle styling" });
  await expect(subtitleDialog).toBeVisible();
  const reset = subtitleDialog.getByRole("button", { name: "Reset", exact: true });
  await reset.focus();
  await expect(reset).toBeFocused();
  // Subtitle choices persist in the server-side Profile (CORE-1681), so a run that already
  // chose Large/Solid below (the other project, or a repeat) leaves them set. Reset from the
  // keyboard, so no hover state, to capture the defaults every time (CORE-1814).
  await page.keyboard.press("Enter");
  const size = subtitleDialog.getByRole("combobox", { name: "Size" });
  const background = subtitleDialog.getByRole("combobox", { name: "Background" });
  await expect(size).toHaveValue("1");
  await expect(background).toHaveValue("dark");
  await expect(reset).toBeFocused();
  await expectVisualParity(page, testInfo, "player-subtitle-dialog-open-focused");

  await openSharedSelectState(page, size, "Large");
  await expectVisualParity(page, testInfo, "player-subtitle-size-open-focused-selected");
  await closeSharedSelectPopup(page);

  await openSharedSelectState(page, background, "Solid");
  await expectVisualParity(page, testInfo, "player-subtitle-background-open-focused-selected");
  await closeSharedSelectPopup(page);
  await page.keyboard.press("Escape");

  // The details dialog reads the calling Profile's item state. The mocked media
  // does not exist on the shared E2E server, so pin the state the golden shows.
  await page.route("**/api/graphql", async (route) => {
    const body = route.request().postDataJSON() as { query?: string } | null;
    if (!body?.query?.startsWith("query ItemState(")) return route.fallback();
    await route.fulfill({
      json: {
        data: {
          itemState: {
            id: "media-alpha",
            kind: "media",
            watched: true,
            watchlisted: false,
            rating: 0,
          },
        },
      },
    });
  });
  await setSettingsOpen(page, true);
  await page.getByRole("button", { name: "Playback details" }).click();
  const detailsDialog = page.getByRole("dialog", { name: "Acceptance review demo" });
  await expect(detailsDialog).toBeVisible();
  await detailsDialog.focus();
  await expect(detailsDialog).toBeFocused();
  // The watched control reads "Mark watched", disabled, until the item state loads.
  await expect(detailsDialog.getByRole("button", { name: /^Mark (un)?watched$/ })).toBeEnabled();
  await expectVisualParity(page, testInfo, "player-details-dialog-open-focused");
  await page.keyboard.press("Escape");

  if (!isMobile) {
    await page.goto("/web/");
    const restrictions = page.getByRole("button", { name: "Restrictions", exact: true });
    await expect(restrictions).toBeVisible();
    await restrictions.click();
    const sharedDialog = page.getByRole("dialog", { name: "Restrictions" });
    await expect(sharedDialog).toBeVisible();
    const pin = sharedDialog.getByLabel("PIN", { exact: true });
    await expect(pin).toBeFocused();
    await expectVisualParity(page, testInfo, "shared-dialog-open-focused");
  }
});

test("mobile transport buttons meet the 44px touch target floor (CORE-0045)", async ({
  page,
  isMobile,
}) => {
  test.skip(!isMobile, "touch target floors are measured in the mobile Chromium project");
  await openPlayer(page);

  const buttons = page.locator(".bf-transport button:visible");
  await expect.poll(() => buttons.count()).toBeGreaterThanOrEqual(10);
  const boxes = await buttons.evaluateAll((elements) =>
    elements.map((element) => {
      const { width, height } = element.getBoundingClientRect();
      return {
        name: element.getAttribute("aria-label") ?? element.textContent?.trim() ?? "",
        width,
        height,
      };
    }),
  );
  for (const box of boxes) {
    expect(box.width, `${box.name} width`).toBeGreaterThanOrEqual(44);
    expect(box.height, `${box.name} height`).toBeGreaterThanOrEqual(44);
  }
});

test("mobile touch gestures seek, clamp volume, and exclude transport controls", async ({
  page,
  isMobile,
}) => {
  test.skip(!isMobile, "touch gestures run in the mobile Chromium project");
  const { stage, video } = await openPlayer(page);
  const feedback = page.locator(".bf-gesture-feedback");
  const right = await point(stage, 0.75, 0.2);
  const left = await point(stage, 0.25, 0.2);

  await video.evaluate((element) => {
    element.currentTime = 0;
  });
  for (let tap = 0; tap < 3; tap++) await page.touchscreen.tap(right.x, right.y);
  await expect(feedback).toHaveText("Forward 20 seconds");
  await expect.poll(() => video.evaluate((element) => element.currentTime)).toBeCloseTo(2, 1);

  for (let tap = 0; tap < 3; tap++) await page.touchscreen.tap(left.x, left.y);
  await expect(feedback).toHaveText("Back 20 seconds");
  await expect.poll(() => video.evaluate((element) => element.currentTime)).toBeCloseTo(0, 1);

  const cdp = await page.context().newCDPSession(page);
  await video.evaluate((element) => {
    element.volume = 0.95;
  });
  await swipe(cdp, right, -50);
  await expect(feedback).toHaveText("Volume 100%");
  await expect.poll(() => video.evaluate((element) => element.volume)).toBe(1);

  await video.evaluate((element) => {
    element.volume = 0.05;
  });
  await swipe(cdp, right, 50);
  await expect(feedback).toHaveText("Volume 0%");
  await expect.poll(() => video.evaluate((element) => element.volume)).toBe(0);
  await cdp.detach();

  await expect(feedback).toHaveCount(0, { timeout: 1_500 });
  await video.evaluate((element) => {
    element.pause();
    element.currentTime = 1;
  });
  const mute = page.getByRole("button", { name: /^(Mute|Unmute)$/ });
  await mute.tap();
  await mute.tap();
  // The role=slider element is the 16px thumb anchored at the current value;
  // a finger lands on the full-width control surface, so tap that instead.
  await expect(page.getByRole("slider", { name: "Playback position" })).toBeVisible();
  const scrubber = page.locator(".bf-scrubber .bf-slider-control");
  await scrubber.tap({ position: { x: 1, y: 22 } });
  await scrubber.tap({ position: { x: 1, y: 22 } });
  await expect(feedback).toHaveCount(0);
  await expect.poll(() => video.evaluate((element) => element.currentTime)).toBeLessThan(0.25);
});
