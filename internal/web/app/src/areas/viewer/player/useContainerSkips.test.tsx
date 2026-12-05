import { renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useContainerSkips } from "./useListening";

// A <video> whose playhead reaching the duration fires the one native `ended`,
// as a browser does; the hook must not add a second ending of its own.
function fakeVideo(duration: number, start: number) {
  const video = document.createElement("video");
  let time = start;
  Object.defineProperty(video, "duration", { get: () => duration });
  Object.defineProperty(video, "paused", { get: () => false });
  Object.defineProperty(video, "currentTime", {
    get: () => time,
    set: (value: number) => {
      time = value;
      if (value >= duration) setTimeout(() => video.dispatchEvent(new Event("ended")));
    },
  });
  return video;
}

describe("useContainerSkips", () => {
  it("ends the item once: cutoff then native ended reaches listeners a single time", async () => {
    const video = fakeVideo(600, 0);
    const ended = vi.fn();
    video.addEventListener("ended", ended);
    renderHook(() => useContainerSkips({ current: video }, "m1", { first: 0, last: 30 }, true));
    video.dispatchEvent(new Event("playing"));
    for (const t of [560, 571]) {
      video.currentTime = t;
      video.dispatchEvent(new Event("timeupdate"));
    }
    // The browser's own final timeupdate and ended follow.
    video.dispatchEvent(new Event("timeupdate"));
    await new Promise((resolve) => setTimeout(resolve, 5));
    expect(ended).toHaveBeenCalledTimes(1);
    expect(video.currentTime).toBe(600);
  });

  it("jumps a start inside the skipped range, but not a resume past it", () => {
    const early = fakeVideo(600, 5);
    renderHook(() => useContainerSkips({ current: early }, "m1", { first: 30, last: 0 }, true));
    early.dispatchEvent(new Event("playing"));
    expect(early.currentTime).toBe(30);
    const resumed = fakeVideo(600, 200);
    renderHook(() => useContainerSkips({ current: resumed }, "m2", { first: 30, last: 0 }, true));
    resumed.dispatchEvent(new Event("playing"));
    expect(resumed.currentTime).toBe(200);
  });

  it("ignores offsets longer than the item", () => {
    const video = fakeVideo(40, 0);
    renderHook(() => useContainerSkips({ current: video }, "m3", { first: 30, last: 20 }, true));
    video.dispatchEvent(new Event("playing"));
    expect(video.currentTime).toBe(0);
  });

  it("leaves the active Part alone while container skips are disabled", () => {
    const video = fakeVideo(60, 10);
    const videoRef = { current: video };
    const multipart = {
      videoRef,
      durationSeconds: 120,
      isFinalPart: () => false,
      position: vi.fn(() => video.currentTime),
      seek: vi.fn(),
      finish: vi.fn(),
    };
    renderHook(() => useContainerSkips(videoRef, "m4", { first: 30, last: 70 }, false, multipart));
    video.dispatchEvent(new Event("playing"));
    video.currentTime = 50;
    video.dispatchEvent(new Event("timeupdate"));
    expect(video.currentTime).toBe(50);
    expect(multipart.seek).not.toHaveBeenCalled();
    expect(multipart.finish).not.toHaveBeenCalled();
  });
});
